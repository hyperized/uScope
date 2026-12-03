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
// Handoff gives what is recorded so far to the helpers and returns at once,
// so they paint it while the caller records what comes next. The picture is
// the same with or without it; see Handoff for what it asks of the caller.
//
// Arguments the caller may reuse once a call returns, such as rings, inks and
// row tables, are copied when recorded. A RowPainter is kept by reference
// until the replay that runs it has finished.
//
// The commands are kept in two pages, one recorded into while the other is
// out. A frame with an even number of Handoffs puts the same parts in the
// same page every time, and each page grows to the largest part it holds.
// When the number is odd, or changes from frame to frame, the parts swap
// pages, and both grow to the largest part of the frame: at worst twice
// what that part needs, never more.
//
// A Recorder is driven from one goroutine: Begin, the drawing, Handoff, End,
// Close, and Stats after. Close belongs to that goroutine too, because it
// waits for a page that is out and puts its storage back; called from
// another goroutine while a frame is being drawn it races with the
// drawing. A recorder dropped without Close has its crew stopped by the
// garbage collector, unless it was dropped between a Handoff and the End
// after it, which leaves the crew holding the recorder.
type Recorder struct {
	// The commands live in two pages so one can be replayed while the other
	// is written. The embedded page is the one being recorded into, and only
	// the recording goroutine touches it.
	//
	// While aloft is set the helpers read playing and everything it points
	// at, and the recording goroutine reads and writes none of it: not that
	// page, not the bands' scratch, not the pixels. Whatever needs any of
	// them calls join first. Every field of the Recorder the helpers read
	// is written before the page is offered to the crew and not again
	// until it is joined.
	*page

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

	// spare is the page not being recorded into. playing is the page a
	// replay reads, which is spare while a handed-off page is aloft and
	// the embedded page during a flush.
	spare   *page
	playing *page
	aloft   bool
	pages   [pageCount]*page

	frame Stats
	done  Stats
}

// page is a run of recorded commands and everything they point into.
type page struct {
	// words is the command list: a header word per command and its body
	// after it. lists holds, per band, the offset in words of every command
	// that may paint a row of that band, in record order.
	words    []uint64
	lists    [][]uint32
	busy     int
	windows  []window
	last     int
	commands int

	// The arenas the bodies point into. They are typed rather than packed
	// into words so a band can hand a fill its rings as slices of the arena
	// itself, with nothing decoded.
	points   []image.Point
	ints     []int
	inks     []color.RGBA
	flags    []bool
	painters []RowPainter
}

// pageCount is two: one page to record into while the other is replayed.
const pageCount = 2

// window is the rectangle a command paints in and the one it lays its shape
// out against: a canvas's img.Rect and frame.
type window struct {
	rect, frame image.Rectangle
}

// Stats is what one frame between Begin and End recorded.
type Stats struct {
	// Commands is how many calls were recorded.
	Commands int

	// Flushes is how many replays ran: one for every Handoff, barrier and
	// End that found something to replay.
	Flushes int

	// Handoffs is how many of those replays Handoff started, to run while
	// the caller went on recording.
	Handoffs int

	// CommandBytes is the size of the command list over the frame, and
	// IndexBytes the size of the per-band lists that point into it.
	CommandBytes int
	IndexBytes   int

	// ArenaBytes is how many bytes of arguments were copied: points, ring
	// lengths, inks and row tables.
	ArenaBytes int

	// Replay is the wall time the caller spent on replays: replaying its
	// share of a flush, handing a page off, and waiting at a barrier or at
	// End for a handed-off page to finish. The rest of the frame is the
	// caller's own work and the recording. What the helpers replayed in
	// that time after a Handoff is in neither.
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
		pages:   [pageCount]*page{{last: -1}, {last: -1}},
	}

	rec.page, rec.spare = rec.pages[0], rec.pages[1]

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

// Close stops the crew, after waiting for a handed-off page to finish. The
// recorder still works afterwards, replaying on the caller's goroutine
// alone. Calling it again does nothing. Call it from the goroutine that
// draws, between frames or within one, never from another while a frame
// is being drawn.
func (r *Recorder) Close() {
	r.join()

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
// A frame begun earlier and left without End is finished first, on its own
// picture, which is then free of the recorder.
func (r *Recorder) Begin(canv *Canvas) {
	// A frame left without End is finished here, on the picture it was
	// drawn on, and that picture is let go. Without this its last commands
	// would be replayed onto canv, and a page still out would be painting
	// one picture while the bands were cut for another.
	if r.link != nil {
		r.flush()
		r.link.rec = nil
	}

	r.link, r.root, r.frame = canv.link, canv.link.root, Stats{}
	r.count = max(min(r.bands, r.root.Rect.Dy(), crew.MaxCount), 1)

	for len(r.scratch) < r.count {
		for _, each := range r.pages {
			each.lists = append(each.lists, nil)
		}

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

// Handoff gives everything recorded so far to the helpers and returns
// without waiting for them, so the caller records the next part of the
// frame while they paint this one. The next barrier, and End, wait for the
// page to finish before they replay what was recorded after it, so every
// band still paints its commands in the order they were recorded and the
// picture is the one drawn without Handoff.
//
// Until that barrier or End, the helpers are painting: the caller must not
// touch the pixels except through Image, and must leave alone whatever a
// RowPainter it has recorded reads.
//
// Only one page is out at a time. A Handoff that finds the page before it
// still being painted helps to finish it first, so until that is done it
// costs what a barrier would. The other choice, skipping the Handoff and
// recording on, was measured on a busy 2560x1440 3D frame: finishing first
// was 6% faster at two workers and within 2% at three and four. A frame
// that takes next to no time to record has nothing for the caller to do
// meanwhile, and there a Handoff costs what a barrier in its place does. So
// hand off where the painting is heavy and a good deal is still to be
// recorded, not often.
//
// With one worker it does nothing, and nothing either while everything
// recorded since the last replay paints inside a single band: that stays
// where it is and goes out with what is recorded next.
func (r *Recorder) Handoff() {
	// A page whose work all sits in one band is not worth waking the crew
	// for, as in flush; it stays and goes out with what is recorded next.
	if r.team == nil || r.busy <= 1 {
		return
	}

	start := time.Now()

	r.join()
	r.account()
	r.frame.Handoffs++

	r.page, r.spare = r.spare, r.page
	r.playing, r.aloft = r.spare, true
	r.team.Start(r.count, r.replay)

	r.frame.Replay += time.Since(start)
}

// join waits for a handed-off page, helping to replay it, and makes its
// storage ready to be recorded into again.
func (r *Recorder) join() {
	if !r.aloft {
		return
	}

	r.team.Finish()
	r.aloft = false
	r.spare.reset()
	r.evenScratch(r.spare)
}

// barrier is Image's: replay what is recorded so the caller sees it.
func (r *Recorder) barrier() { r.flush() }

// flush replays everything recorded so far over the bands, after any page
// handed off before it, and returns when every band is done.
func (r *Recorder) flush() {
	if !r.aloft && len(r.words) == 0 {
		return
	}

	start := time.Now()

	r.join()

	if len(r.words) != 0 {
		r.account()
		r.playing = r.page

		// A replay whose work all sits in one band gains nothing from the
		// crew.
		if r.team == nil || r.busy <= 1 {
			for band := range r.count {
				r.replayBand(0, band)
			}
		} else {
			r.team.Run(r.count, r.replay)
		}

		r.reset()
		r.evenScratch(r.page)
	}

	r.frame.Replay += time.Since(start)
}

// account adds the page being recorded to the frame's counters, as one
// replay.
func (r *Recorder) account() {
	r.frame.Flushes++
	r.frame.Commands += r.commands
	r.frame.CommandBytes += len(r.words) * wordBytes
	r.frame.ArenaBytes += len(r.points)*pointBytes + len(r.ints)*wordBytes + len(r.inks)*colourBytes + len(r.flags)

	for _, list := range r.lists {
		r.frame.IndexBytes += len(list) * indexBytes
	}
}

// reset empties the list and the arenas, keeping their storage.
func (p *page) reset() {
	p.words = p.words[:0]
	p.windows = p.windows[:0]
	p.last = -1
	p.busy, p.commands = 0, 0
	p.points, p.ints, p.inks, p.flags = p.points[:0], p.ints[:0], p.inks[:0], p.flags[:0]

	// Cleared rather than only cut, so a painter is not kept alive past the
	// replay that ran it.
	clear(p.painters)
	p.painters = p.painters[:0]

	for index := range p.lists {
		p.lists[index] = p.lists[index][:0]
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
	r.commands++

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
