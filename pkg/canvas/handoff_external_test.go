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

	"github.com/hyperized/uScope/pkg/canvas"
)

// handoffShaper hands the recorder's page off where a frame's call would
// be. Drawn without a recorder, as checkRecorded draws the picture it
// compares with, the call finds nothing recorded and does nothing.
func handoffShaper(rec *canvas.Recorder) shaper {
	return func(*rand.Rand, image.Rectangle) call {
		return func(*canvas.Canvas) { rec.Handoff() }
	}
}

// TestHandoffMatchesSerial draws frames that hold every primitive with a
// Handoff after every fifth call, and wants the serial bytes at every
// worker and band count. The turns are arranged so a frame also holds a
// barrier straight after a Handoff, two Handoffs with nothing recorded
// between them, a Handoff as its first call, and one as its last, which
// leaves End a page still being painted and nothing of its own.
func TestHandoffMatchesSerial(t *testing.T) {
	t.Parallel()

	names := slices.Sorted(maps.Keys(bandShapers))

	for _, workers := range recorderWorkers {
		for _, bands := range recorderBands {
			t.Run(fmt.Sprintf("workers%d/bands%d", workers, bands), func(t *testing.T) {
				t.Parallel()

				rec := canvas.NewRecorder(canvas.WithWorkers(workers), canvas.WithBands(bands))
				defer rec.Close()

				for seed := range uint64(2) {
					turn := -1
					calls := aimCalls(seed, func(*rand.Rand) shaper {
						turn++

						switch {
						case turn%5 == 0, turn == recordCalls-1:
							return handoffShaper(rec)
						case turn%15 == 1:
							return barrierShaper
						case turn%15 == 6:
							return handoffShaper(rec)
						default:
							return bandShapers[names[turn%len(names)]]
						}
					})
					checkRecorded(t, rec, calls, seed, "handed off")
				}
			})
		}
	}
}

// TestHandoffAfterEveryCall hands off after each call of a frame, so every
// Handoff but the first finds the page before it still out.
func TestHandoffAfterEveryCall(t *testing.T) {
	t.Parallel()

	names := slices.Sorted(maps.Keys(bandShapers))

	for _, workers := range []int{2, 4} {
		rec := canvas.NewRecorder(canvas.WithWorkers(workers), canvas.WithBands(13))

		turn := -1
		calls := aimCalls(7, func(*rand.Rand) shaper {
			turn++
			if turn%2 == 1 {
				return handoffShaper(rec)
			}

			return bandShapers[names[turn/2%len(names)]]
		})
		checkRecorded(t, rec, calls, 7, "a handoff after every call")

		if got := rec.Stats().Handoffs; got < recordCalls/4 {
			t.Errorf("%d workers: %d handoffs in a frame of %d calls, want one for most calls that painted",
				workers, got, recordCalls/2)
		}

		rec.Close()
	}
}

// TestHandoffThenBarrier holds Image, called straight after a Handoff, to
// showing everything recorded before it: the barrier has to wait for the
// page that is out.
func TestHandoffThenBarrier(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(4), canvas.WithBands(13))
	defer rec.Close()

	calls := aimCalls(11, func(*rand.Rand) shaper { return bandShapers["FillPolygon"] })

	want := noise(t, recordSize, 11)
	drawAimed(targetsOf(t, want), calls)

	got := noise(t, recordSize, 11)
	targets := targetsOf(t, got)

	rec.Begin(got)
	drawAimed(targets, calls)
	rec.Handoff()

	if !bytes.Equal(want.Image().Pix, got.Image().Pix) {
		t.Error("Image after a Handoff returned before the handed-off page was painted")
	}

	rec.End()

	if stats := rec.Stats(); stats.Handoffs != 1 || stats.Flushes != 1 {
		t.Errorf("Stats() = %+v, want one replay, the Handoff's", stats)
	}
}

// TestHandoffCounts holds the counters to a frame whose numbers are known:
// a Handoff with nothing recorded is not one, and End counts a replay only
// when something was recorded after the last Handoff.
func TestHandoffCounts(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(2), canvas.WithBands(4))
	defer rec.Close()

	canv := noise(t, recordSize, 0)

	rec.Handoff() // before Begin: nothing to hand off.
	rec.Begin(canv)
	rec.Handoff() // nothing recorded yet.
	canv.Set(3, 3, canvas.Red)
	rec.Handoff()
	rec.Handoff() // nothing since the last one.
	canv.Set(4, 4, canvas.Red)
	canv.Set(5, 5, canvas.Red)
	rec.Handoff()
	canv.Set(6, 6, canvas.Red)
	rec.End()

	stats := rec.Stats()
	if stats.Commands != 4 || stats.Handoffs != 2 || stats.Flushes != 3 {
		t.Errorf("Stats() = %+v, want 4 commands in 3 replays, 2 of them handed off", stats)
	}

	// A Set is a header and a word.
	if want := 4 * 2 * 8; stats.CommandBytes != want {
		t.Errorf("CommandBytes = %d, want %d", stats.CommandBytes, want)
	}

	rec.Begin(canv)
	canv.Set(3, 3, canvas.Blue)
	rec.Handoff()
	rec.End()

	if stats = rec.Stats(); stats.Commands != 1 || stats.Handoffs != 1 || stats.Flushes != 1 {
		t.Errorf("Stats() = %+v, want 1 command in the one replay Handoff started", stats)
	}
}

// TestHandoffWithOneWorkerRecordsOn holds a recorder with no helpers to
// ignoring Handoff: there is nobody to hand a page to, so the frame is one
// replay at End, as it was before Handoff existed.
func TestHandoffWithOneWorkerRecordsOn(t *testing.T) {
	t.Parallel()

	rec := canvas.NewRecorder(canvas.WithWorkers(1))
	defer rec.Close()

	canv := noise(t, recordSize, 0)

	rec.Begin(canv)
	canv.Set(3, 3, canvas.Red)
	rec.Handoff()
	canv.Set(4, 4, canvas.Red)
	rec.End()

	if stats := rec.Stats(); stats.Commands != 2 || stats.Handoffs != 0 || stats.Flushes != 1 {
		t.Errorf("Stats() = %+v, want 2 commands in 1 replay and no handoff", stats)
	}
}

// handoffFrame is a frame of every primitive in three parts, handed off
// between them, with a barrier in the last.
func handoffFrame(t *testing.T, rec *canvas.Recorder, seed uint64) func() {
	t.Helper()

	canv := noise(t, recordSize, seed)
	targets := targetsOf(t, canv)
	names := slices.Sorted(maps.Keys(bandShapers))
	calls := aimCalls(seed, func(rng *rand.Rand) shaper { return bandShapers[names[rng.IntN(len(names))]] })

	return func() {
		rec.Begin(canv)
		drawAimed(targets, calls)
		rec.Handoff()
		drawAimed(targets, calls[:len(calls)/2])
		rec.Handoff()
		drawAimed(targets, calls[len(calls)/2:])
		canv.Image()
		drawAimed(targets, calls[:len(calls)/3])
		rec.End()
	}
}

// TestHandoffAllocatesNothing records and replays the same frame with two
// Handoffs again and again and wants no allocation once both pages have
// grown. The count is averaged, for the reason TestRecorderAllocatesNothing
// gives. The exact count at one worker is
// TestHandoffAllocatesNothingWithOneWorker, and the capacities, which no
// thread the runtime starts can move, are held still by
// TestHandoffGrowsNothing.
//
//nolint:paralleltest // AllocsPerRun refuses to run inside a parallel test.
func TestHandoffAllocatesNothing(t *testing.T) {
	for _, workers := range recorderWorkers {
		rec := canvas.NewRecorder(canvas.WithWorkers(workers))
		frame := handoffFrame(t, rec, 3)

		frame()
		frame()
		frame()

		if got := testing.AllocsPerRun(20, frame); got != 0 {
			t.Errorf("a frame with handoffs at %d workers allocated %.1f times, want 0", workers, got)
		}

		rec.Close()
	}
}

// TestCloseWithAPageOut closes a recorder between a Handoff and the End
// that would have waited for it. Close has to wait for the page itself, so
// no helper is left painting, and the frame still ends with the serial
// picture, the rest replayed on the caller.
//
//nolint:paralleltest // counts the process's goroutines.
func TestCloseWithAPageOut(t *testing.T) {
	before := runtime.NumGoroutine()
	calls := aimCalls(4, func(*rand.Rand) shaper { return bandShapers["FillPolygon"] })

	for range 8 {
		want := noise(t, recordSize, 4)
		drawAimed(targetsOf(t, want), calls)
		drawAimed(targetsOf(t, want), calls[:10])

		got := noise(t, recordSize, 4)
		targets := targetsOf(t, got)
		rec := canvas.NewRecorder(canvas.WithWorkers(4))

		rec.Begin(got)
		drawAimed(targets, calls)
		rec.Handoff()
		rec.Close()

		if at := goroutinesAfter(before); at > before {
			t.Fatalf("%d goroutines after Close with a page out, %d before", at, before)
		}

		drawAimed(targets, calls[:10])
		rec.Handoff()
		rec.End()

		if !bytes.Equal(want.Image().Pix, got.Image().Pix) {
			t.Fatal("a frame closed with a page out did not end with the serial picture")
		}
	}
}

// TestBeginWaitsForAFrameLeftWithoutEnd begins a second frame on another
// picture while the first, never ended, still has a page out. The first
// picture has to be whole before the recorder turns to the second.
func TestBeginWaitsForAFrameLeftWithoutEnd(t *testing.T) {
	t.Parallel()

	calls := aimCalls(8, func(*rand.Rand) shaper { return bandShapers["BlendPolygon"] })

	want := noise(t, recordSize, 8)
	drawAimed(targetsOf(t, want), calls)

	rec := canvas.NewRecorder(canvas.WithWorkers(4))
	defer rec.Close()

	for range 5 {
		left, next := noise(t, recordSize, 8), noise(t, recordSize, 8)
		leftTargets, nextTargets := targetsOf(t, left), targetsOf(t, next)

		rec.Begin(left)
		drawAimed(leftTargets, calls)
		rec.Handoff()

		rec.Begin(next)
		drawAimed(nextTargets, calls)
		rec.End()

		if !bytes.Equal(want.Image().Pix, next.Image().Pix) {
			t.Fatal("the frame begun after an unfinished one is not the serial picture")
		}

		if !bytes.Equal(want.Image().Pix, left.Image().Pix) {
			t.Fatal("the frame left without End was not finished before the next began")
		}
	}
}
