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
// grew only to what it had replayed itself would grow on them.
func heavyRows(t *testing.T, rec *Recorder, check func(place int, frame func())) {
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

	heavyRows(t, rec, func(place int, frame func()) {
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

	heavyRows(t, rec, func(place int, frame func()) {
		before := rec.capacities()

		frame()

		if after := rec.capacities(); !slices.Equal(before, after) {
			t.Fatalf("the fill at place %d grew the recorder after the warm-up", place)
		}
	})
}

// capacities lists every capacity the recorder grows, in a fixed order.
func (r *Recorder) capacities() []int {
	const perBand = 18

	caps := make([]int, 0, 9+len(r.lists)+perBand*len(r.scratch))
	caps = append(caps,
		cap(r.words), cap(r.windows), cap(r.points), cap(r.ints), cap(r.inks), cap(r.flags), cap(r.painters),
		len(r.lists), len(r.scratch))

	for _, list := range r.lists {
		caps = append(caps, cap(list))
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
