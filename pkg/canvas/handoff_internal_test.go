package canvas

import (
	"bytes"
	"image"
	"runtime"
	"testing"
)

// TestHandoffSwapsThePages holds Handoff to its mechanism: the page that
// was recorded into goes out, the other takes the recording, and End leaves
// both empty.
func TestHandoffSwapsThePages(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithWorkers(2), WithBands(4))
	defer rec.Close()

	canv, _ := New(40, 40)
	first := rec.page

	rec.Begin(canv)
	canv.Set(1, 1, Red)
	rec.Handoff()

	if rec.page == first || rec.spare != first || rec.playing != first || !rec.aloft {
		t.Fatal("Handoff did not send the recorded page out and take the other")
	}

	if len(rec.words) != 0 {
		t.Errorf("the page taken over holds %d words, want none", len(rec.words))
	}

	canv.Set(2, 2, Red)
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
		for index := range maxWindows + 200 {
			x, y := index%97, index/97%61
			window, _ := canv.Sub(image.Rect(x, y, x+3, y+2))
			window.Blend(x+1, y, Red, 0.25)

			if index == 100 {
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

	if stats := rec.Stats(); stats.Flushes != 3 || stats.Handoffs != 1 {
		t.Errorf("Stats() = %+v, want 3 replays: the Handoff, the windows running out, End", stats)
	}
}
