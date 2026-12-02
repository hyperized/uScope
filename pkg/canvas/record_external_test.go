package canvas_test

import (
	"bytes"
	"fmt"
	"image"
	"maps"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/hyperized/uScope/pkg/canvas"
)

// recorderShapes are the worker and band counts every identity test runs
// at. None of the band counts divides the test picture's 157 rows, and 500
// is more bands than rows.
//
//nolint:gochecknoglobals // a test table.
var (
	recorderWorkers = []int{1, 2, 3, 4}
	recorderBands   = []int{2, 7, 13, 32, 500}
)

// recordSize is the picture the recorder tests draw on: odd in both
// directions.
//
//nolint:gochecknoglobals // a test constant that is a struct.
var recordSize = image.Pt(211, 157)

// TestRecorderMatchesSerial draws each primitive on its own with random
// arguments without a recorder, and again recorded and replayed on four
// workers, and wants the same bytes. The calls go through the picture, its
// two windows and a band of it, so recorded commands carry windows and
// frames of every kind. Seven bands leave the rows unevenly split, and 500
// is more bands than rows. The other worker and band counts are covered by
// TestRecorderMixedWithBarriers, whose frames hold every primitive.
func TestRecorderMatchesSerial(t *testing.T) {
	t.Parallel()

	for _, name := range slices.Sorted(maps.Keys(bandShapers)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			for _, bands := range []int{7, 500} {
				rec := canvas.NewRecorder(canvas.WithWorkers(4), canvas.WithBands(bands))

				for seed := range uint64(3) {
					calls := aimCalls(seed, func(*rand.Rand) shaper { return bandShapers[name] })
					checkRecorded(t, rec, calls, seed, fmt.Sprintf("%s at %d bands", name, bands))
				}

				rec.Close()
			}
		})
	}
}

// TestRecorderMixedWithBarriers draws frames that hold every primitive, in
// turn, with a barrier that writes through Image after every eleventh call,
// which is what a caller painting pixels itself does, and wants the serial
// bytes at every worker and band count.
func TestRecorderMixedWithBarriers(t *testing.T) {
	t.Parallel()

	names := slices.Sorted(maps.Keys(bandShapers))

	for _, workers := range recorderWorkers {
		for _, bands := range recorderBands {
			t.Run(fmt.Sprintf("workers%d/bands%d", workers, bands), func(t *testing.T) {
				t.Parallel()

				rec := canvas.NewRecorder(canvas.WithWorkers(workers), canvas.WithBands(bands))
				defer rec.Close()

				for seed := range uint64(4) {
					turn := 0
					calls := aimCalls(seed, func(*rand.Rand) shaper {
						turn++
						if turn%12 == 0 {
							return barrierShaper
						}

						return bandShapers[names[turn%len(names)]]
					})
					checkRecorded(t, rec, calls, seed, "mixed")
				}
			})
		}
	}
}

// barrierShaper reads the picture through Image and writes a small block of
// it directly, as code that paints pixels itself does between primitives.
func barrierShaper(rng *rand.Rand, target image.Rectangle) call {
	corner, col := somePoint(rng, target), someColour(rng)

	return func(c *canvas.Canvas) {
		img := c.Image()

		for y := corner.Y; y < corner.Y+3; y++ {
			for x := corner.X; x < corner.X+5; x++ {
				if image.Pt(x, y).In(c.Bounds()) {
					pix := img.Pix[img.PixOffset(x, y):][:4]
					pix[0], pix[1], pix[2] = col.R^pix[2], col.G, col.B^pix[0]
				}
			}
		}
	}
}

// recordTargets is how many targets aimCalls aims at: the picture, its two
// windows from targetBoxes, and a band of the picture.
const recordTargets = 4

// recordCalls is how many calls a recorded test frame makes.
const recordCalls = 120

// aimCalls draws a frame's worth of calls from seed, each aimed at one of
// the recordTargets, its shape picked by pick.
func aimCalls(seed uint64, pick func(*rand.Rand) shaper) []aimed {
	rng := rand.New(rand.NewPCG(seed, 9)) //nolint:gosec // reproducible test input.
	bounds := targetBounds()
	calls := make([]aimed, recordCalls)

	for index := range calls {
		target := rng.IntN(recordTargets)
		calls[index] = aimed{target: target, draw: pick(rng)(rng, bounds[target])}
	}

	return calls
}

// targetBounds is the bounds of each target on a recordSize picture.
func targetBounds() []image.Rectangle {
	full := image.Rectangle{Max: recordSize}
	bounds := make([]image.Rectangle, 0, recordTargets)

	for _, box := range targetBoxes(recordSize) {
		if box.Empty() {
			box = full
		}

		bounds = append(bounds, box.Intersect(full))
	}

	return append(bounds, image.Rect(0, 40, recordSize.X, 97))
}

// targetsOf is the recordTargets on canv.
func targetsOf(t *testing.T, canv *canvas.Canvas) []*canvas.Canvas {
	t.Helper()

	band, ok := canv.Band(40, 97)
	if !ok {
		t.Fatal("Band(40, 97): no rows")
	}

	return append(windowsOf(t, canv), band)
}

// checkRecorded draws calls without a recorder and with rec, and fails on
// any byte that differs. The targets are cut before Begin, which is how a
// caller that keeps its windows between frames uses the recorder.
func checkRecorded(t *testing.T, rec *canvas.Recorder, calls []aimed, seed uint64, name string) {
	t.Helper()

	want := noise(t, recordSize, seed)
	drawAimed(targetsOf(t, want), calls)

	got := noise(t, recordSize, seed)
	targets := targetsOf(t, got)

	rec.Begin(got)
	drawAimed(targets, calls)
	rec.End()

	if !bytes.Equal(want.Image().Pix, got.Image().Pix) {
		t.Fatalf("%s, seed %d: recorded and replayed, %d bytes differ from the serial draw",
			name, seed, countDiffering(want.Image().Pix, got.Image().Pix))
	}
}

// TestRecorderBeginOnAWindow attaches the recorder through a window of the
// picture and draws on the picture itself: Begin takes the whole picture, so
// nothing drawn outside the window may be lost.
func TestRecorderBeginOnAWindow(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(3), canvas.WithBands(7))
	defer rec.Close()

	whole := image.Rectangle{Max: recordSize}

	want := noise(t, recordSize, 1)
	want.FillRect(whole, canvas.Magenta)

	got := noise(t, recordSize, 1)
	window, _ := got.Sub(image.Rect(50, 50, 60, 60))

	rec.Begin(window)
	got.FillRect(whole, canvas.Magenta)
	rec.End()

	if !bytes.Equal(want.Image().Pix, got.Image().Pix) {
		t.Error("a fill on the picture was lost while the recorder was attached through a window")
	}
}

// TestRowPainterKeepsToItsRows holds the replay to RowPainter's promise: the
// painter is only ever handed rows inside the image it is given.
func TestRowPainterKeepsToItsRows(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(4), canvas.WithBands(13))
	defer rec.Close()

	canv := noise(t, recordSize, 2)
	painters := make([]*rowMixer, 0, 40)

	rec.Begin(canv)

	for index := range cap(painters) {
		painter := &rowMixer{key: uint8(index)} //nolint:gosec // index is under 256.
		painters = append(painters, painter)
		canv.PaintRows(painter, index*7-30, index*9)
	}

	rec.End()

	for index, painter := range painters {
		if painter.broken.Load() {
			t.Errorf("painter %d was handed rows outside its image", index)
		}
	}
}

// TestRecorderStats holds the counters to a frame whose numbers are known.
func TestRecorderStats(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(2), canvas.WithBands(4))
	defer rec.Close()

	canv := noise(t, recordSize, 0)
	ring := [][]image.Point{{{0, 0}, {100, 0}, {0, 100}}}

	rec.Begin(canv)
	canv.Set(3, 3, canvas.Red)
	canv.Set(-3, 3, canvas.Red) // off the picture: nothing to record.
	canv.Image()
	canv.FillPolygon(ring, canv.Bounds(), canvas.Blue)
	rec.End()

	stats := rec.Stats()
	if stats.Commands != 2 || stats.Flushes != 2 {
		t.Errorf("Stats() = %+v, want 2 commands in 2 flushes", stats)
	}

	// A Set is a header and a word; the fill a header, its clip in two words
	// and three for its rings.
	if want := (2 + 6) * 8; stats.CommandBytes != want {
		t.Errorf("CommandBytes = %d, want %d", stats.CommandBytes, want)
	}

	// The fill's three points and its one ring length.
	if want := 3*16 + 8; stats.ArenaBytes != want {
		t.Errorf("ArenaBytes = %d, want %d", stats.ArenaBytes, want)
	}

	if stats.IndexBytes == 0 {
		t.Error("IndexBytes = 0 for a frame with two commands")
	}

	if want := min(2, runtime.GOMAXPROCS(0)); rec.Workers() != want {
		t.Errorf("Workers() = %d, want %d", rec.Workers(), want)
	}
}

// TestRecorderAllocatesNothing records and replays the same frame again and
// again and wants no allocation once everything has grown: the list, the
// arenas and each band's fill scratch, all grown by the first frame. Two
// frames are drawn before measuring.
//
//nolint:paralleltest // AllocsPerRun refuses to run inside a parallel test.
func TestRecorderAllocatesNothing(t *testing.T) {
	for _, workers := range recorderWorkers {
		rec := canvas.NewRecorder(canvas.WithWorkers(workers))
		canv := noise(t, recordSize, 3)
		targets := targetsOf(t, canv)
		names := slices.Sorted(maps.Keys(bandShapers))
		calls := aimCalls(3, func(rng *rand.Rand) shaper { return bandShapers[names[rng.IntN(len(names))]] })

		frame := func() {
			rec.Begin(canv)
			drawAimed(targets, calls)
			canv.Image()
			drawAimed(targets, calls)
			rec.End()
		}

		frame()
		frame()

		if got := testing.AllocsPerRun(20, frame); got != 0 {
			t.Errorf("a recorded frame at %d workers allocated %.1f times, want 0", workers, got)
		}

		rec.Close()
	}
}

// TestRecorderCloseStopsCrew holds Close, and the cleanup of a recorder
// dropped without it, to leaving no goroutine behind.
//
//nolint:paralleltest // counts the process's goroutines.
func TestRecorderCloseStopsCrew(t *testing.T) {
	before := runtime.NumGoroutine()

	closed := canvas.NewRecorder(canvas.WithWorkers(4))
	checkRecorded(t, closed, aimCalls(0, func(*rand.Rand) shaper { return bandShapers["FillPolygon"] }), 0, "close")
	closed.Close()
	closed.Close()

	if got := goroutinesAfter(before); got > before {
		t.Errorf("%d goroutines after Close, %d before", got, before)
	}

	func() {
		dropped := canvas.NewRecorder(canvas.WithWorkers(4))
		checkRecorded(t, dropped, aimCalls(0, func(*rand.Rand) shaper { return bandShapers["Line"] }), 0, "drop")
	}()

	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		runtime.GC() //nolint:revive // the cleanup under test only runs after a collection.
		time.Sleep(10 * time.Millisecond)
	}

	if got := runtime.NumGoroutine(); got > before {
		t.Errorf("%d goroutines after a recorder was dropped, %d before", got, before)
	}
}

// goroutinesAfter waits up to a second for the process to be back to at
// most want goroutines and returns how many it has. Close returns once each
// helper has run its last line, which can be a moment before the runtime
// stops counting it.
func goroutinesAfter(want int) int {
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	return runtime.NumGoroutine()
}

// TestRecorderAfterCloseStillReplays holds a closed recorder to the serial
// bytes, replayed on the caller alone.
func TestRecorderAfterCloseStillReplays(t *testing.T) {
	t.Parallel()

	names := slices.Sorted(maps.Keys(bandShapers))
	rec := canvas.NewRecorder(canvas.WithWorkers(4))
	rec.Close()

	checkRecorded(t, rec, aimCalls(5, func(rng *rand.Rand) shaper {
		return bandShapers[names[rng.IntN(len(names))]]
	}), 5, "closed")
}

// TestRecorderAllocatesNothingAsTheHeavyRowsMove moves a fill of many edges
// down the picture, as a turning camera moves its heaviest rows from band
// to band. The warm-up keeps it in the top half, so the bands of the bottom
// half never replay it before the measured frames take it there. A band
// that grew only to what it had replayed itself would allocate on those,
// which is what a busy orbiting frame did on the board at four workers.
// GOMAXPROCS is four for the test, as on the board.
//
// The crew parks at once here. With a spin of tens of microseconds the Go
// scheduler now and then starts another thread for a processor a helper has
// just left, and a new thread costs the runtime a small allocation of its
// own, which this count would see; it is not the recorder's, and it stops
// once the process has threads enough.
//
//nolint:paralleltest // AllocsPerRun, and it sets GOMAXPROCS.
func TestRecorderAllocatesNothingAsTheHeavyRowsMove(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))

	const places = 60

	rec := canvas.NewRecorder(canvas.WithWorkers(4), canvas.WithBands(32), canvas.WithSpin(0))
	defer rec.Close()

	canv := noise(t, recordSize, 4)
	// The ring is about fifteen rows tall and starts wholly on the picture,
	// so it has the same edges at every place and the largest size any band
	// needs is met in the warm-up.
	heavy := ringAround(image.Pt(recordSize.X/2, 10), 400, func(index int) float64 { return 8 + float64(index%7) })
	small := [][]image.Point{{{3, 3}, {9, 3}, {6, 9}}}
	rings := [][]image.Point{make([]image.Point, len(heavy))}

	frame := func(place int) {
		shift := image.Pt(0, place*(recordSize.Y-30)/places)
		for index, point := range heavy {
			rings[0][index] = point.Add(shift)
		}

		rec.Begin(canv)
		canv.FillPolygon(small, canv.Bounds(), canvas.Red)
		canv.FillPolygon(rings, canv.Bounds(), canvas.Blue)
		rec.End()
	}

	for place := range places / 2 {
		frame(place)
	}

	for place := places / 2; place < places; place++ {
		if got := mallocs(func() { frame(place) }); got != 0 {
			t.Fatalf("the fill at place %d allocated %d times after the warm-up, want 0", place, got)
		}
	}
}

// mallocs is how many allocations one call of f makes. AllocsPerRun is no
// use here: it calls f once before it counts, and that first call is the
// one that would have grown.
func mallocs(f func()) uint64 {
	var before, after runtime.MemStats

	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)

	return after.Mallocs - before.Mallocs
}
