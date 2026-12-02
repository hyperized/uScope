package canvas

import (
	"encoding/binary"
	"image"
	"image/color"
	"math"
	"runtime"
	"time"

	"github.com/hyperized/uScope/internal/crew"
)

// link is the cell a canvas shares with every Sub and Band cut from it, so a
// recorder attached to a picture is seen by windows made before it was
// attached. It also remembers the picture's own image, which is what bands
// are counted over.
type link struct {
	rec  *Recorder
	root *image.RGBA
}

// Recorder turns a frame's drawing into a list of commands and replays the
// list over horizontal bands on a crew of goroutines.
//
// Between Begin and End every primitive called on the picture, or on any Sub
// or Band of it, records a command instead of painting. Image is the only
// barrier: it replays what is recorded so far and returns the pixels as they
// now are. End replays the rest. Each band replays its commands in the order
// they were recorded, on a Band of its own, so by Band's promise the picture
// comes out byte for byte the one drawn without a recorder.
//
// Arguments the caller may reuse once a call returns, such as rings, inks and
// row tables, are copied when recorded. A RowPainter is kept by reference
// until the replay that runs it.
//
// A Recorder is driven from one goroutine: Begin, the drawing, End, and
// Stats after. Close stops its crew; a recorder dropped without Close has its
// crew stopped by the garbage collector.
type Recorder struct {
	team    *crew.Crew
	bands   int
	workers int
	spin    time.Duration

	// scratch is one band worker per band. A band, not a crew worker, owns
	// its fill scratch: a band always replays the same kind of commands, so
	// its scratch stops growing after the first frame, where scratch per
	// worker would keep growing for as long as the race for bands kept
	// handing a worker a larger band than it had met. replay is the method
	// value given to the crew, made once so a flush allocates nothing.
	scratch []*bandWorker
	replay  func(worker, band int)
	table   [opCount]replayer

	link  *link
	root  *image.RGBA
	count int

	// words is the command list: a header word per command and its body
	// after it. lists holds, per band, the offset in words of every command
	// that may paint a row of that band, in record order.
	words   []uint64
	lists   [][]uint32
	busy    int
	windows []window
	last    int

	// The arenas the bodies point into. They are typed rather than packed
	// into words so a band can hand a fill its rings as slices of the arena
	// itself, with nothing decoded.
	points   []image.Point
	ints     []int
	inks     []color.RGBA
	flags    []bool
	painters []RowPainter

	frame Stats
	done  Stats
}

// window is the rectangle a command paints in and the one it lays its shape
// out against: a canvas's img.Rect and frame.
type window struct {
	rect, frame image.Rectangle
}

// Stats is what one frame between Begin and End recorded.
type Stats struct {
	// Commands is how many calls were recorded.
	Commands int

	// Flushes is how many replays ran, End's included: one more than the
	// barriers that found something to replay.
	Flushes int

	// CommandBytes is the size of the command list over the frame, and
	// IndexBytes the size of the per-band lists that point into it.
	CommandBytes int
	IndexBytes   int

	// ArenaBytes is how many bytes of arguments were copied: points, ring
	// lengths, inks and row tables.
	ArenaBytes int

	// Replay is the wall time spent replaying, which is the part of the
	// frame spread over the crew. The rest of the frame, the caller's own
	// work and the recording, ran on the caller alone.
	Replay time.Duration
}

// RecorderOption configures a Recorder.
type RecorderOption func(*Recorder)

// DefaultBands is how many bands a frame is cut into unless WithBands says
// otherwise. Enough that a band whose rows are expensive does not hold the
// others up for long, few enough that a command spanning the frame is not
// walked too many times.
const DefaultBands = 32

// defaultWorkers caps the default crew. On the four-core board this was
// measured on, a fourth worker beside a video encoder bought almost nothing.
const defaultWorkers = 4

// WithWorkers sets how many goroutines replay a frame, the caller's
// included. A count under one leaves the default, which is the smaller of
// four and GOMAXPROCS. Whatever is asked, NewRecorder starts no more than
// GOMAXPROCS: a worker without a processor of its own adds nothing to the
// replay and takes turns from the ones that have one.
func WithWorkers(n int) RecorderOption {
	return func(r *Recorder) {
		if n >= 1 {
			r.workers = n
		}
	}
}

// WithBands sets how many bands a frame is cut into. A count under one leaves
// the default. A picture with fewer rows than bands gets a band per row.
func WithBands(n int) RecorderOption {
	return func(r *Recorder) {
		if n >= 1 {
			r.bands = n
		}
	}
}

// WithSpin sets how long an idle crew goroutine keeps looking for the next
// replay before it parks; see internal/crew. A longer spin starts a replay
// sooner and burns more CPU between replays. A negative duration leaves the
// default.
func WithSpin(spin time.Duration) RecorderOption {
	return func(r *Recorder) {
		if spin >= 0 {
			r.spin = spin
		}
	}
}

// NewRecorder builds a recorder and starts its crew.
func NewRecorder(opts ...RecorderOption) *Recorder {
	rec := &Recorder{
		bands:   DefaultBands,
		workers: min(runtime.GOMAXPROCS(0), defaultWorkers),
		spin:    crew.DefaultSpin,
		last:    -1,
	}

	for _, opt := range opts {
		opt(rec)
	}

	rec.workers = min(rec.workers, runtime.GOMAXPROCS(0))

	if rec.workers > 1 {
		rec.team = crew.New(rec.workers-1, crew.WithSpin(rec.spin))
	}

	rec.replay = rec.replayBand
	rec.table = replayTable()

	return rec
}

// Close stops the crew. The recorder still works afterwards, replaying on
// the caller's goroutine alone. Calling it again does nothing.
func (r *Recorder) Close() {
	if r.team != nil {
		r.team.Close()
	}
}

// Workers is how many goroutines replay a frame, the caller's included: what
// WithWorkers asked for, held to GOMAXPROCS when the recorder was made.
func (r *Recorder) Workers() int { return r.workers }

// Stats is what the last frame between Begin and End recorded.
func (r *Recorder) Stats() Stats { return r.done }

// Begin attaches the recorder to the picture canv belongs to: canv, the canvas it
// was cut from, and every Sub and Band of either. A picture has one recorder
// at a time, and Begin must be followed by End before the picture is drawn
// without one or handed to anything that reads it other than through Image.
func (r *Recorder) Begin(canv *Canvas) {
	r.link, r.root, r.frame = canv.link, canv.link.root, Stats{}
	r.count = max(min(r.bands, r.root.Rect.Dy(), crew.MaxCount), 1)

	for len(r.lists) < r.count {
		r.lists = append(r.lists, nil)
		r.scratch = append(r.scratch, newBandWorker())
	}

	canv.link.rec = r
}

// End replays what is left and detaches the recorder. The picture is then
// complete.
func (r *Recorder) End() {
	r.flush()
	r.link.rec = nil
	r.done = r.frame
	r.link, r.root = nil, nil
}

// barrier is Image's: replay what is recorded so the caller sees it.
func (r *Recorder) barrier() { r.flush() }

// flush replays everything recorded so far over the bands, and returns when
// every band is done.
func (r *Recorder) flush() {
	if len(r.words) == 0 {
		return
	}

	start := time.Now()
	r.frame.Flushes++
	r.frame.CommandBytes += len(r.words) * wordBytes
	r.frame.ArenaBytes += len(r.points)*pointBytes + len(r.ints)*wordBytes + len(r.inks)*colourBytes + len(r.flags)

	for index := range r.count {
		r.frame.IndexBytes += len(r.lists[index]) * indexBytes
	}

	// A replay whose work all sits in one band gains nothing from the crew.
	if r.team == nil || r.busy <= 1 {
		for band := range r.count {
			r.replayBand(0, band)
		}
	} else {
		r.team.Run(r.count, r.replay)
	}

	r.reset()
	r.evenScratch()
	r.frame.Replay += time.Since(start)
}

// reset empties the list and the arenas, keeping their storage.
func (r *Recorder) reset() {
	r.words = r.words[:0]
	r.windows = r.windows[:0]
	r.last = -1
	r.busy = 0
	r.points, r.ints, r.inks, r.flags = r.points[:0], r.ints[:0], r.inks[:0], r.flags[:0]

	// Cleared rather than only cut, so a painter is not kept alive past the
	// replay that ran it.
	clear(r.painters)
	r.painters = r.painters[:0]

	for index := range r.count {
		r.lists[index] = r.lists[index][:0]
	}
}

// The sizes Stats counts in.
const (
	wordBytes   = 8
	indexBytes  = 4
	pointBytes  = 16
	colourBytes = 4
)

// bandStart is the first row of band index.
func (r *Recorder) bandStart(index int) int {
	rect := r.root.Rect

	return rect.Min.Y + index*rect.Dy()/r.count
}

// bandOf is the band a row inside the picture falls in: the last band whose
// bandStart is at or above it. Band i starts at floor(i*height/count), which
// is at or above row exactly when i is below (row+1)*count/height, so the
// answer is that bound rounded up, less one.
func (r *Recorder) bandOf(row int) int {
	rect := r.root.Rect
	height := rect.Dy()

	return ((row-rect.Min.Y+1)*r.count+height-1)/height - 1
}

// open starts a command painting c's rows from top up to bottom: it writes
// the header and indexes the command into the bands it touches. It reports
// false, and records nothing, when no row of c is in the span, since the
// primitive would then paint nothing either.
func (r *Recorder) open(canv *Canvas, kind op, col color.RGBA, top, bottom int) bool {
	rect := canv.img.Rect
	top, bottom = max(top, rect.Min.Y), min(bottom, rect.Max.Y)

	if top >= bottom {
		return false
	}

	if len(r.windows) == maxWindows {
		r.flush()
	}

	if r.last < 0 || r.windows[r.last].rect != rect || r.windows[r.last].frame != canv.frame {
		r.windows = append(r.windows, window{rect: rect, frame: canv.frame})
		r.last = len(r.windows) - 1
	}

	offset := uint32(len(r.words)) //nolint:gosec // a frame's list is far below four billion words.
	r.words = append(r.words, header(kind, r.last, col))
	r.frame.Commands++

	for band := r.bandOf(top); band <= r.bandOf(bottom-1); band++ {
		if len(r.lists[band]) == 0 {
			r.busy++
		}

		r.lists[band] = append(r.lists[band], offset)
	}

	return true
}

// maxWindows is how many distinct windows one replay can name: the header
// has sixteen bits for it. A frame that uses more is replayed in parts.
const maxWindows = 1 << 16

// header packs a command's op, window and colour into its first word.
func header(kind op, win int, col color.RGBA) uint64 {
	packed := binary.LittleEndian.Uint32([]byte{col.R, col.G, col.B, col.A})

	return uint64(kind) | uint64(win)<<opBits | uint64(packed)<<colourShift //nolint:gosec // win is below maxWindows.
}

// Where the pieces of a header sit: the op in the low byte, the window
// above it, the colour in the upper half.
const (
	opBits      = 8
	colourShift = 32
)

// The pieces of a header.
//
//nolint:gosec // the low byte is the op.
func opOf(word uint64) op { return op(word) }

//nolint:gosec // sixteen bits.
func windowOf(word uint64) int { return int(word >> opBits & (maxWindows - 1)) }

func colourOf(word uint64) color.RGBA {
	var raw [colourBytes]byte

	binary.LittleEndian.PutUint32(raw[:], uint32(word>>colourShift))

	return color.RGBA{R: raw[0], G: raw[1], B: raw[2], A: raw[3]}
}

// Body words. An int is stored whole, so a coordinate far off the picture
// survives; two int32s share a word only where the value has been clipped to
// the picture and is known to fit.
func intWord(value int) uint64 { return uint64(int64(value)) } //nolint:gosec // a bit pattern, read back by wordInt.
func wordInt(word uint64) int  { return int(int64(word)) }     //nolint:gosec // the inverse of intWord.

func floatWord(value float64) uint64 { return math.Float64bits(value) }
func wordFloat(word uint64) float64  { return math.Float64frombits(word) }

func pairWord(first, second int) uint64 {
	//nolint:gosec // callers pass values that fit.
	return uint64(uint32(int32(first))) | uint64(uint32(int32(second)))<<colourShift
}

func wordPair(word uint64) (int, int) {
	return int(int32(uint32(word))), int(int32(uint32(word >> colourShift))) //nolint:gosec // the inverse of pairWord.
}

// fits32 reports whether a point can be stored as a pair.
func fits32(point image.Point) bool {
	return point.X == int(int32(point.X)) && point.Y == int(int32(point.Y)) //nolint:gosec // the test itself.
}

// rectWords appends a rectangle known to fit as two pairs.
func (r *Recorder) rectWords(rect image.Rectangle) {
	r.words = append(r.words, pairWord(rect.Min.X, rect.Min.Y), pairWord(rect.Max.X, rect.Max.Y))
}

// wordRect reads a rectangle rectWords wrote.
func wordRect(body []uint64) image.Rectangle {
	minX, minY := wordPair(body[0])
	maxX, maxY := wordPair(body[1])

	return image.Rect(minX, minY, maxX, maxY)
}
