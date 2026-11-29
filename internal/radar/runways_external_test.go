package radar_test

import (
	"bytes"
	"image"
	"math"
	"testing"

	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/internal/radar"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/internal/theme"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/runways"
)

// The runway fixture: one strip two nautical miles long running north and
// south, three miles east of the receiver, so nothing else the bare view
// draws lands on it.
const (
	runwayLat      = 52.31
	runwayLon      = 4.77
	runwayEastNm   = 3.0
	runwayHalfNm   = 1.0
	runwayRangeNm  = 20.0
	runwayNmPerDeg = 60.0
)

// runwayFixture is the strip as runways.Runway values, encoded and decoded
// back so the scene reads it the way it reads the embedded file.
func runwayFixture(tb testing.TB) *runways.Set {
	tb.Helper()

	east := runwayLon + runwayEastNm/runwayNmPerDeg/math.Cos(runwayLat*math.Pi/180)

	var packed bytes.Buffer

	err := runways.Encode(&packed, []runways.Runway{{
		Airport:   "XRWY",
		LowIdent:  "18",
		HighIdent: "36",
		Low:       runways.Point{Lat: runwayLat + runwayHalfNm/runwayNmPerDeg, Lon: east},
		High:      runways.Point{Lat: runwayLat - runwayHalfNm/runwayNmPerDeg, Lon: east},
		WidthFt:   148,
	}})
	if err != nil {
		tb.Fatalf("runways.Encode: %v", err)
	}

	set, err := runways.Decode(&packed)
	if err != nil {
		tb.Fatalf("runways.Decode: %v", err)
	}

	return set
}

// runwayScene is a bare scene at the runway fixture's receiver, with the
// strip handed over and the lights off so two frames can be compared.
func runwayScene(tb testing.TB, view radar.View, drawn bool) (*radar.Scene, *canvas.Canvas) {
	tb.Helper()

	canv, err := canvas.New(panelWidth, panelHeight)
	if err != nil {
		tb.Fatalf("canvas.New: %v", err)
	}

	frame := source.Frame{
		Receiver: source.Receiver{Latitude: runwayLat, Longitude: runwayLon, HasFix: true, Mode: source.FixManual},
	}

	scene := radar.New(testFaces(tb), &fakeSource{frame: frame}, scope.New(scope.WithCurrent(runwayRangeNm)),
		radar.WithRunways(runwayFixture(tb)))
	scene.Apply(radar.Settings{
		View: view, RangeNm: runwayRangeNm, Runways: drawn, Lights: radar.LightsOff,
		Orbit: radar.ToggleOff, Stars: radar.ToggleOff,
	})

	return scene, canv
}

// changedBox draws the scene with the runways off and then on, and returns
// the box around every pixel that differs along with how many there are.
func changedBox(tb testing.TB, view radar.View) (image.Rectangle, int) {
	tb.Helper()

	offScene, without := runwayScene(tb, view, false)
	onScene, with := runwayScene(tb, view, true)

	offScene.Draw(without, 0)
	onScene.Draw(with, 0)

	var box image.Rectangle

	count := 0
	bounds := with.Bounds()

	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if with.Image().RGBAAt(x, y) != without.Image().RGBAAt(x, y) {
				box = box.Union(image.Rect(x, y, x+1, y+1))
				count++
			}
		}
	}

	return box, count
}

// TestRunwaysDrawToScaleInTheFlatView checks where the strip lands on the
// bare flat view: centred on the canvas, a range is half the short edge, so
// the runway is a vertical stroke three miles right of the middle and two
// miles long, at the projection's own scale.
func TestRunwaysDrawToScaleInTheFlatView(t *testing.T) {
	t.Parallel()

	box, count := changedBox(t, radar.ViewMinimal)
	if count == 0 {
		t.Fatal("turning the runways on changed no pixel")
	}

	pxPerNm := float64(panelHeight) / 2 / runwayRangeNm
	wantX := float64(panelWidth)/2 + runwayEastNm*pxPerNm
	wantLength := 2 * runwayHalfNm * pxPerNm

	if centre := float64(box.Min.X+box.Max.X) / 2; math.Abs(centre-wantX) > 2 {
		t.Errorf("runway centred on x = %.1f, want %.1f", centre, wantX)
	}

	if got := float64(box.Dy()); math.Abs(got-wantLength) > 3 {
		t.Errorf("runway %.0f px long, want %.0f", got, wantLength)
	}

	if box.Dx() > 4 {
		t.Errorf("runway %d px wide, want the two-pixel floor plus its antialiasing", box.Dx())
	}
}

// TestRunwaysDrawInTheTiltedView checks the bare 3D view draws the strip as
// something taller than it is wide: the camera looks north from the south,
// so a north-south runway runs up the picture.
func TestRunwaysDrawInTheTiltedView(t *testing.T) {
	t.Parallel()

	box, count := changedBox(t, radar.ViewMinimal3D)
	if count == 0 {
		t.Fatal("turning the runways on changed no pixel in the tilted view")
	}

	if box.Dy() <= box.Dx() {
		t.Errorf("runway drawn %dx%d, want it to run up the picture", box.Dx(), box.Dy())
	}

	if box.Min.X < panelWidth/2 {
		t.Errorf("runway starts at x = %d, want it right of the middle where east is", box.Min.X)
	}
}

// TestRunwaysOffDrawNothing checks the switch is the switch: a scene with the
// data and Runways off draws the same frame as one never handed the data.
func TestRunwaysOffDrawNothing(t *testing.T) {
	t.Parallel()

	for _, view := range []radar.View{radar.ViewScope, radar.ViewMinimal, radar.View3D, radar.ViewMinimal3D} {
		t.Run(string(view), func(t *testing.T) {
			t.Parallel()

			withData, canv := runwayScene(t, view, false)
			withData.Draw(canv, 0)

			bare, other := benchSceneAt(t, view)
			bare.Draw(other, 0)

			if !bytes.Equal(canv.Image().Pix, other.Image().Pix) {
				t.Error("a scene with runway data and the switch off drew a different frame")
			}
		})
	}
}

// benchSceneAt is runwayScene without the runway data at all.
func benchSceneAt(tb testing.TB, view radar.View) (*radar.Scene, *canvas.Canvas) {
	tb.Helper()

	canv, err := canvas.New(panelWidth, panelHeight)
	if err != nil {
		tb.Fatalf("canvas.New: %v", err)
	}

	frame := source.Frame{
		Receiver: source.Receiver{Latitude: runwayLat, Longitude: runwayLon, HasFix: true, Mode: source.FixManual},
	}

	scene := radar.New(testFaces(tb), &fakeSource{frame: frame}, scope.New(scope.WithCurrent(runwayRangeNm)))
	scene.Apply(radar.Settings{
		View: view, RangeNm: runwayRangeNm, Lights: radar.LightsOff,
		Orbit: radar.ToggleOff, Stars: radar.ToggleOff,
	})

	return scene, canv
}

// TestRunwayDrawAllocations checks the runways keep Draw at zero allocations
// in every view, the tilted ones included, where they are queried and
// projected on every frame. The real embedded set is used so the scratch has
// a realistic number of runways to grow to.
//
//nolint:paralleltest // AllocsPerRun refuses to run inside a parallel test.
func TestRunwayDrawAllocations(t *testing.T) {
	set, err := runways.Load()
	if err != nil {
		t.Fatalf("runways.Load: %v", err)
	}

	for _, view := range []radar.View{radar.ViewScope, radar.ViewMinimal, radar.View3D, radar.ViewMinimal3D} {
		t.Run(string(view), func(t *testing.T) {
			canv, err := canvas.New(panelWidth, panelHeight)
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}

			frame := benchFrame()
			scene := radar.New(testFaces(t), &fakeSource{frame: frame}, scope.New(scope.WithCurrent(80)),
				radar.WithRunways(set))
			scene.Apply(radar.Settings{View: view, RangeNm: 80, Runways: true})
			scene.SetPalette(theme.VectorNight)
			scene.Draw(canv, 0)

			if got := testing.AllocsPerRun(allocRuns, func() { scene.Draw(canv, 0) }); got != 0 {
				t.Errorf("Draw allocated %.1f times per frame with the runways on, want 0", got)
			}
		})
	}
}

// BenchmarkRunwayFrame prices a whole frame at the stream's size and range,
// with the runways off and on, in the bare views the stream draws. The flat
// one should cost the same either way, since the runways live on its layer;
// the tilted one queries and projects them on every frame.
func BenchmarkRunwayFrame(b *testing.B) {
	set, err := runways.Load()
	if err != nil {
		b.Fatalf("runways.Load: %v", err)
	}

	for _, view := range []radar.View{radar.ViewMinimal, radar.ViewMinimal3D} {
		for _, drawn := range []bool{false, true} {
			name := string(view) + "-off"
			if drawn {
				name = string(view) + "-on"
			}

			b.Run(name, func(b *testing.B) {
				canv, err := canvas.New(streamWidth, streamHeight)
				if err != nil {
					b.Fatalf("canvas.New: %v", err)
				}

				scene := radar.New(testFaces(b), &fakeSource{frame: benchFrame()},
					scope.New(scope.WithCurrent(streamRangeNm)), radar.WithRunways(set))
				scene.Apply(radar.Settings{View: view, RangeNm: streamRangeNm, Runways: drawn, MinimalShore: true})
				scene.SetPalette(theme.VectorDay)
				scene.Draw(canv, 0)

				b.ReportAllocs()
				b.ResetTimer()

				for b.Loop() {
					scene.Draw(canv, 0)
				}
			})
		}
	}
}

// The stream's own canvas and range.
const (
	streamWidth   = 1920
	streamHeight  = 1080
	streamRangeNm = 80
)
