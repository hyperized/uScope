package canvas

import (
	"image"
	"math"
	"runtime"
	"slices"
	"testing"
)

// heavyRows moves a fill of many edges down the picture, as a turning camera
// moves its heaviest rows from band to band. The warm-up keeps it in the top
// half, so the bands of the bottom half never replay it before the measured
// frames take it there; check is called around each of those. A band that
// grew only to what it had replayed itself would grow on them. last is
// called once the frame is recorded, before End.
func heavyRows(t *testing.T, rec *Recorder, last func(), check func(place int, frame func())) {
	t.Helper()

	const (
		width, height = 211, 157
		places        = 60
	)

	canv, err := New(width, height)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// About fifteen rows tall and wholly on the picture at every place, so
	// the largest size any band needs is met in the warm-up.
	heavy := make([]image.Point, 400)
	for index := range heavy {
		angle := 2 * math.Pi * float64(index) / float64(len(heavy))
		radius := 8 + float64(index%7)
		heavy[index] = image.Pt(width/2+int(radius*math.Cos(angle)), 10+int(radius*math.Sin(angle)*0.5))
	}

	small := [][]image.Point{{{3, 3}, {9, 3}, {6, 9}}}
	rings := [][]image.Point{make([]image.Point, len(heavy))}

	frame := func(place int) {
		shift := image.Pt(0, place*(height-30)/places)
		for index, point := range heavy {
			rings[0][index] = point.Add(shift)
		}

		rec.Begin(canv)
		canv.FillPolygon(small, canv.Bounds(), Red)
		canv.FillPolygon(rings, canv.Bounds(), Blue)
		last()
		rec.End()
	}

	for place := range places / 2 {
		frame(place)
	}

	for place := places / 2; place < places; place++ {
		check(place, func() { frame(place) })
	}
}

// TestRecorderAllocatesNothingAsTheHeavyRowsMove holds a single-worker
// recorder to no allocation at all as the heavy rows reach bands that never
// replayed them, which is the board's finding about bands catching up one
// at a time. One worker means no crew, so nothing but the recorder and the
// fills runs inside the count. With helpers the count is not ours to make
// exact: a helper waking can make the runtime start an OS thread, six
// allocations in the runtime's own bookkeeping that a process-wide count
// sees and blames on the frame. TestRecorderGrowsNothingAsTheHeavyRowsMove
// covers the crew.
//
//nolint:paralleltest // counts the process's allocations.
func TestRecorderAllocatesNothingAsTheHeavyRowsMove(t *testing.T) {
	rec := NewRecorder(WithWorkers(1), WithBands(32))
	defer rec.Close()

	heavyRows(t, rec, func() {}, func(place int, frame func()) {
		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)
		frame()
		runtime.ReadMemStats(&after)

		if got := after.Mallocs - before.Mallocs; got != 0 {
			t.Fatalf("the fill at place %d allocated %d times after the warm-up, want 0", place, got)
		}
	})
}

// TestRecorderGrowsNothingAsTheHeavyRowsMove is the same frames on four
// workers at GOMAXPROCS 4, as on the board. It reads every capacity the
// recorder grows, the command list, its arenas, the band lists and each
// band's fill scratch, before and after each frame, and wants them
// unchanged. That is the property the evening exists for, and unlike a
// process-wide allocation count it cannot be moved by the runtime starting a
// thread for a helper.
//
//nolint:paralleltest // sets GOMAXPROCS.
func TestRecorderGrowsNothingAsTheHeavyRowsMove(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))

	rec := NewRecorder(WithWorkers(4), WithBands(32))
	defer rec.Close()

	heavyRows(t, rec, func() {}, func(place int, frame func()) {
		before := rec.capacities()

		frame()

		if after := rec.capacities(); !slices.Equal(before, after) {
			t.Fatalf("the fill at place %d grew the recorder after the warm-up", place)
		}
	})
}

// TestHandoffEvensTheBands is TestRecorderGrowsNothingAsTheHeavyRowsMove
// with the whole frame handed off, so End finds nothing left to replay and
// the bands' scratch is evened only where a handed-off page is taken back.
// Left out there, the bands the heavy rows reach late grow one at a time.
//
//nolint:paralleltest // sets GOMAXPROCS.
func TestHandoffEvensTheBands(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))

	rec := NewRecorder(WithWorkers(4), WithBands(32))
	defer rec.Close()

	heavyRows(t, rec, rec.Handoff, func(place int, frame func()) {
		before := rec.capacities()

		frame()

		if rec.Stats().Handoffs != 1 || rec.Stats().Flushes != 1 {
			t.Fatalf("Stats() = %+v, want the frame handed off whole", rec.Stats())
		}

		if after := rec.capacities(); !slices.Equal(before, after) {
			t.Fatalf("the fill at place %d grew the recorder after the warm-up", place)
		}
	})
}

// TestHandoffGrowsNothing draws frames of four parts with one, two and
// three Handoffs between them, on four workers at GOMAXPROCS 4, and wants
// every capacity of both pages and of every band unchanged once the warm-up
// is over. It is the zero-allocation rule for a frame with helpers, read
// where the runtime starting a thread cannot move it.
//
// With an odd number of Handoffs the parts change pages from one frame to
// the next, so both pages have to reach the largest part and stop there.
// The warm-up is the same frames twice, an even number each time, so on
// the measured pass every part meets a page that has held it before.
//
// It sits after TestRecorderAllocatesNothingAsTheHeavyRowsMove because it
// changes GOMAXPROCS, and the runtime allocates for a while after that: run
// first, it made that test's exact count fail about one run in two.
//
//nolint:paralleltest // sets GOMAXPROCS.
func TestHandoffGrowsNothing(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))

	const width, height = 211, 157

	canv, _ := New(width, height)
	ring := [][]image.Point{make([]image.Point, 300)}
	parts := []func(){
		func() {
			canv.FillPolygon(ring, canv.Bounds(), Blue)
			canv.BlendRect(canv.Bounds(), Red, 0.5)
		},
		func() { canv.FillPolygon(ring, canv.Bounds(), Green) },
		func() { canv.StrokeCircle(width/2, height/2, 40, 3, White) },
		func() { canv.BlendPolygon(ring[:1], canv.Bounds(), Yellow, 0.3) },
	}

	move := func(index int) {
		for at := range ring[0] {
			ring[0][at] = image.Pt((at*37+index)%width, (at*53+index*3)%height)
		}
	}

	for _, handoffs := range []int{1, 2, 3} {
		checkHandoffGrowth(t, canv, move, parts, handoffs)
	}
}

// checkHandoffGrowth is TestHandoffGrowsNothing for one number of Handoffs
// a frame. move sets the frame's shapes for its index, and parts draw them.
func checkHandoffGrowth(t *testing.T, canv *Canvas, move func(int), parts []func(), handoffs int) {
	t.Helper()

	const frames = 40

	rec := NewRecorder(WithWorkers(4), WithBands(32))
	defer rec.Close()

	frame := func(index int) {
		move(index)
		rec.Begin(canv)

		for part, draw := range parts {
			draw()

			if part < handoffs {
				rec.Handoff()
			}
		}

		rec.End()
	}

	for index := range 2 * frames {
		frame(index % frames)
	}

	for index := range frames {
		before := rec.capacities()

		frame(index)

		if after := rec.capacities(); !slices.Equal(before, after) {
			t.Fatalf("%d handoffs: frame %d grew the recorder after the warm-up", handoffs, index)
		}
	}

	if got := rec.Stats().Handoffs; got != handoffs {
		t.Errorf("%d handoffs in a frame that asked for %d", got, handoffs)
	}
}

// capacities lists every capacity the recorder grows, in a fixed order:
// both pages, whichever is being recorded into, then each band's scratch.
func (r *Recorder) capacities() []int {
	const (
		perPage = 8
		perBand = 18
	)

	caps := make([]int, 0, 1+pageCount*(perPage+len(r.lists))+perBand*len(r.scratch))
	caps = append(caps, len(r.scratch))

	for _, each := range r.pages {
		caps = append(caps,
			cap(each.words), cap(each.windows), cap(each.points), cap(each.ints), cap(each.inks), cap(each.flags),
			cap(each.painters), len(each.lists))

		for _, list := range each.lists {
			caps = append(caps, cap(list))
		}
	}

	for _, worker := range r.scratch {
		size := worker.canv.scratchSize()
		caps = append(caps, size.edges, size.active, size.crossings, size.spare, size.tops,
			size.zoneEdges, size.zoneActive, size.zoneCrossings, size.covered, size.merged,
			size.sweeps, size.sweepEdges, size.sweepActive, size.sweepCrossings, size.sweepSpans,
			cap(worker.rings), cap(worker.layers), cap(worker.refs))
	}

	return caps
}
