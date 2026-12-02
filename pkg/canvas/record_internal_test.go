package canvas

import (
	"bytes"
	"image"
	"image/color"
	"math"
	"runtime"
	"testing"
	"time"

	"github.com/hyperized/uScope/internal/crew"
)

// TestBandOfMatchesBandStart holds bandOf's closed form to the definition it
// replaces: the last band whose first row is at or above the row, for every
// row of pictures whose heights the band counts do and do not divide.
func TestBandOfMatchesBandStart(t *testing.T) {
	t.Parallel()

	for _, height := range []int{1, 2, 7, 157, 1440} {
		for _, count := range []int{1, 2, 7, 13, 32, height} {
			if count > height {
				continue
			}

			rec := &Recorder{root: image.NewRGBA(image.Rect(0, -3, 4, height-3)), count: count}

			for row := -3; row < height-3; row++ {
				if got, want := rec.bandOf(row), lastBandAbove(rec, row); got != want {
					t.Fatalf("height %d, %d bands: bandOf(%d) = %d, want %d", height, count, row, got, want)
				}
			}
		}
	}
}

// lastBandAbove is bandOf by its definition, one band at a time.
func lastBandAbove(rec *Recorder, row int) int {
	last := 0

	for band := range rec.count {
		if rec.bandStart(band) <= row {
			last = band
		}
	}

	return last
}

// TestRecorderOptionsKeepDefaults holds each option to leaving the default
// alone when handed a value it cannot use.
func TestRecorderOptionsKeepDefaults(t *testing.T) {
	t.Parallel()

	rec := NewRecorder(WithWorkers(0), WithBands(-1), WithSpin(-time.Second))
	defer rec.Close()

	if rec.bands != DefaultBands || rec.spin != crew.DefaultSpin || rec.workers < 1 || rec.workers > defaultWorkers {
		t.Errorf("bands %d, spin %v, workers %d: want the defaults", rec.bands, rec.spin, rec.workers)
	}

	set := NewRecorder(WithWorkers(3), WithBands(9), WithSpin(time.Millisecond))
	defer set.Close()

	if want := min(3, runtime.GOMAXPROCS(0)); set.bands != 9 || set.spin != time.Millisecond || set.workers != want {
		t.Errorf("bands %d, spin %v, workers %d: want 9, 1ms and %d", set.bands, set.spin, set.workers, want)
	}

	many := NewRecorder(WithWorkers(runtime.GOMAXPROCS(0) + 5))
	defer many.Close()

	if procs := runtime.GOMAXPROCS(0); many.Workers() != procs {
		t.Errorf("WithWorkers(GOMAXPROCS+5) started %d workers, want GOMAXPROCS, %d", many.Workers(), procs)
	}
}

// TestRecorderReplaysWhenWindowsRunOut draws through more distinct windows
// than one replay can name, which has to replay part way and carry on, and
// wants the serial bytes.
func TestRecorderReplaysWhenWindowsRunOut(t *testing.T) {
	t.Parallel()

	draw := func(canv *Canvas) {
		for index := range maxWindows + 5 {
			x, y := index%97, index/97%61
			window, _ := canv.Sub(image.Rect(x, y, x+3, y+2))
			window.Blend(x+1, y, Red, 0.25)
		}
	}

	want, _ := New(100, 64)
	draw(want)

	got, _ := New(100, 64)
	rec := NewRecorder(WithWorkers(2))

	defer rec.Close()

	rec.Begin(got)
	draw(got)
	rec.End()

	if !bytes.Equal(want.img.Pix, got.img.Pix) {
		t.Error("replaying part way when the windows ran out changed the picture")
	}

	if rec.Stats().Flushes != 2 {
		t.Errorf("Flushes = %d, want 2: one when the windows ran out and End's", rec.Stats().Flushes)
	}
}

// TestRecorderFarCoordinates records quads too far off the picture for the
// packed form, and lines whose coordinates are not numbers, and wants the
// serial bytes: the wide quad form, and nothing at all for the lines.
func TestRecorderFarCoordinates(t *testing.T) {
	t.Parallel()

	const far = 1 << 40

	draw := func(canv *Canvas) {
		canv.BlendQuad([4]image.Point{{-far, 3}, {far, 10}, {50, far}, {2, 40}}, canv.Bounds(), Green, 0.5)
		canv.BlendQuad([4]image.Point{{5, 5}, {far, 6}, {30, 50}, {4, 45}}, canv.Bounds(), Blue, 1)
		canv.LineAA(math.NaN(), 3, 40, 5, Red)
		canv.BlendLineAA(3, math.Inf(1), 40, 5, 2, Red, 0.5)
	}

	want, _ := New(61, 53)
	draw(want)

	got, _ := New(61, 53)
	rec := NewRecorder(WithWorkers(3), WithBands(5))

	defer rec.Close()

	rec.Begin(got)
	draw(got)
	rec.End()

	if !bytes.Equal(want.img.Pix, got.img.Pix) {
		t.Error("far and invalid coordinates drew differently through the recorder")
	}

	if commands := rec.Stats().Commands; commands != 2 {
		t.Errorf("Commands = %d, want 2: the two quads, not the lines with no number", commands)
	}
}

// TestRecorderDropsWhatPaintsNothing holds the fills to recording nothing,
// and keeping nothing in the arenas, when their rings miss the canvas's rows.
func TestRecorderDropsWhatPaintsNothing(t *testing.T) {
	t.Parallel()

	canv, _ := New(40, 30)
	rec := NewRecorder(WithWorkers(1))

	defer rec.Close()

	above := [][]image.Point{{{0, -20}, {30, -20}, {10, -5}}}

	rec.Begin(canv)
	canv.FillPolygon(above, canv.Bounds(), Red)
	canv.FillLayersZoned([]ZonedLayer{{Rings: above, Inks: []color.RGBA{Red}}}, above, canv.Bounds())
	canv.FillPolygon(above, image.Rect(100, 100, 120, 120), Red)
	canv.FillLayersZoned(nil, nil, image.Rect(-9, -9, -1, -1))
	canv.BlendQuad([4]image.Point{{0, 0}, {5, 0}, {5, 5}, {0, 5}}, image.Rect(50, 50, 60, 60), Red, 1)

	if len(rec.words) != 0 || len(rec.points) != 0 || len(rec.ints) != 0 || len(rec.inks) != 0 {
		t.Errorf("words %d, points %d, ints %d, inks %d: want everything empty",
			len(rec.words), len(rec.points), len(rec.ints), len(rec.inks))
	}

	rec.End()
}
