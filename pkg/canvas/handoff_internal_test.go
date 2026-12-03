package canvas

import (
	"bytes"
	"image"
	"runtime"
	"testing"
)

// spread records two points in different bands of a 40-row picture cut in
// four, so the page is one Handoff will take.
func spread(canv *Canvas, x int) {
	canv.Set(x, 1, Red)
	canv.Set(x, 38, Red)
}

// TestHandoffSwapsThePages holds Handoff to its mechanism: the page that
// was recorded into goes out, the other takes the recording, and End leaves
// both empty.
func TestHandoffSwapsThePages(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithWorkers(2), WithBands(4))
	defer rec.Close()

	if rec.Workers() == 1 {
		t.Skip("one processor: the recorder has no helper to hand a page to")
	}

	canv, _ := New(40, 40)
	first := rec.page

	rec.Begin(canv)
	spread(canv, 1)
	rec.Handoff()

	if rec.page == first || rec.spare != first || rec.playing != first || !rec.aloft {
		t.Fatal("Handoff did not send the recorded page out and take the other")
	}

	if len(rec.words) != 0 {
		t.Errorf("the page taken over holds %d words, want none", len(rec.words))
	}

	spread(canv, 2)
	rec.End()

	for index, each := range rec.pages {
		if len(each.words) != 0 || each.commands != 0 || each.busy != 0 || each.last != -1 {
			t.Errorf("page %d is not empty after End", index)
		}
	}

	if rec.aloft {
		t.Error("a page is still out after End")
	}
}

// TestHandoffKeepsAPageOfOneBand holds Handoff to leaving a page alone
// while all its work sits in one band, as flush keeps such a page off the
// crew: waking the helpers for one band costs more than the band.
func TestHandoffKeepsAPageOfOneBand(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithWorkers(2), WithBands(4))
	defer rec.Close()

	canv, _ := New(40, 40)

	rec.Begin(canv)
	canv.Set(1, 1, Red)
	canv.Set(2, 2, Red)
	rec.Handoff()

	if rec.aloft || rec.commands != 2 {
		t.Errorf("a page of one band went out: aloft %v, %d commands still recorded", rec.aloft, rec.commands)
	}

	rec.End()

	if stats := rec.Stats(); stats.Handoffs != 0 || stats.Flushes != 1 || stats.Commands != 2 {
		t.Errorf("Stats() = %+v, want 2 commands in End's one replay", stats)
	}
}

// TestCloseWaitsForThePageOut holds Close, called between a Handoff and the
// End after it, to finishing the page itself: when it returns nothing is
// out and the handed-off commands are on the picture. The pixels are read
// straight from the image, since Image would wait for the page too.
func TestCloseWaitsForThePageOut(t *testing.T) {
	t.Parallel()

	ring := [][]image.Point{{{5, 5}, {200, 20}, {100, 150}, {10, 90}}}

	want, _ := New(211, 157)
	want.FillPolygon(ring, want.Bounds(), Blue)

	for range 20 {
		rec := NewRecorder(WithWorkers(4))
		if rec.Workers() == 1 {
			t.Skip("one processor: the recorder has no helper to hand a page to")
		}

		got, _ := New(211, 157)

		rec.Begin(got)
		got.FillPolygon(ring, got.Bounds(), Blue)
		rec.Handoff()

		if !rec.aloft {
			t.Fatal("the fill was not handed off")
		}

		rec.Close()

		if rec.aloft {
			t.Fatal("a page is still out after Close")
		}

		if !bytes.Equal(want.img.Pix, got.img.Pix) {
			t.Fatal("Close returned before the page that was out had been painted")
		}

		rec.End()
	}
}

// TestHandoffAllocatesNothingWithOneWorker holds a recorder with no helpers
// to no allocation at all in a frame that calls Handoff, counted exactly:
// with one worker nothing but the recorder runs inside the count, and
// Handoff has to leave that path as it was. The frames with helpers are in
// TestHandoffAllocatesNothing and TestHandoffGrowsNothing.
//
//nolint:paralleltest // counts the process's allocations.
func TestHandoffAllocatesNothingWithOneWorker(t *testing.T) {
	rec := NewRecorder(WithWorkers(1), WithBands(32))
	defer rec.Close()

	canv, _ := New(211, 157)
	ring := [][]image.Point{{{10, 10}, {200, 30}, {90, 150}, {20, 80}}}

	frame := func() {
		rec.Begin(canv)
		canv.FillPolygon(ring, canv.Bounds(), Blue)
		rec.Handoff()
		canv.BlendPolygon(ring, canv.Bounds(), Red, 0.5)
		rec.Handoff()
		canv.StrokeCircle(100, 80, 40, 3, White)
		rec.End()
	}

	frame()
	frame()

	for range 20 {
		var before, after runtime.MemStats

		runtime.ReadMemStats(&before)
		frame()
		runtime.ReadMemStats(&after)

		if got := after.Mallocs - before.Mallocs; got != 0 {
			t.Fatalf("a frame with handoffs at one worker allocated %d times, want 0", got)
		}
	}
}

// TestHandoffWhenWindowsRunOut runs out of windows with a page out, which
// makes open replay part way: that replay has to wait for the page first.
func TestHandoffWhenWindowsRunOut(t *testing.T) {
	t.Parallel()

	draw := func(canv *Canvas, rec *Recorder) {
		for index := range maxWindows + 2000 {
			x, y := index%97, index/97%61
			window, _ := canv.Sub(image.Rect(x, y, x+3, y+2))
			window.Blend(x+1, y, Red, 0.25)

			if index == 1000 {
				rec.Handoff()
			}
		}
	}

	rec := NewRecorder(WithWorkers(2))
	defer rec.Close()

	want, _ := New(100, 64)
	draw(want, rec)

	got, _ := New(100, 64)

	rec.Begin(got)
	draw(got, rec)
	rec.End()

	if !bytes.Equal(want.img.Pix, got.img.Pix) {
		t.Error("running out of windows with a page out changed the picture")
	}

	// With no helper there is no Handoff, and the windows last the frame
	// out but for the once.
	handoffs := min(rec.Workers()-1, 1)

	if stats := rec.Stats(); stats.Flushes != 2+handoffs || stats.Handoffs != handoffs {
		t.Errorf("Stats() = %+v, want %d replays: the Handoff, the windows running out, End", stats, 2+handoffs)
	}
}
