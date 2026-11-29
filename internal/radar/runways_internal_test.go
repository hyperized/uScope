package radar

import (
	"bytes"
	"image/color"
	"math"
	"testing"

	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/runways"
)

// stripSet packs runways into a Set the way the embedded file is packed.
func stripSet(tb testing.TB, strips ...runways.Runway) *runways.Set {
	tb.Helper()

	var packed bytes.Buffer
	if err := runways.Encode(&packed, strips); err != nil {
		tb.Fatalf("runways.Encode: %v", err)
	}

	set, err := runways.Decode(&packed)
	if err != nil {
		tb.Fatalf("runways.Decode: %v", err)
	}

	return set
}

// strip is a north-south runway lengthNm long, centred eastNm east and
// northNm north of the layer tests' receiver.
func strip(eastNm, northNm, lengthNm float64) runways.Runway {
	lat := layerBaseLat + northNm/nmPerDegree
	lon := layerBaseLon + eastNm/nmPerDegree/math.Cos(layerBaseLat*math.Pi/halfCircle)
	half := lengthNm / 2 / nmPerDegree

	return runways.Runway{
		Airport: "XRWY", LowIdent: "18", HighIdent: "36",
		Low:     runways.Point{Lat: lat + half, Lon: lon},
		High:    runways.Point{Lat: lat - half, Lon: lon},
		WidthFt: 148,
	}
}

// TestRunwayWeight pins the width rule: to scale where that is wider than the
// floor, the floor otherwise, and the floor for a runway with no width.
func TestRunwayWeight(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		widthFt int
		pxPerNm float64
		floor   int
		want    int
	}{
		{name: "the stream's range is under the floor", widthFt: 148, pxPerNm: 6, floor: 2, want: 2},
		{name: "close in it is drawn to scale", widthFt: 200, pxPerNm: 300, floor: 2, want: 10},
		{name: "no width in the data gets the floor", widthFt: 0, pxPerNm: 300, floor: 4, want: 4},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := runwayWeight(testCase.widthFt, testCase.pxPerNm, testCase.floor); got != testCase.want {
				t.Errorf("runwayWeight = %d, want %d", got, testCase.want)
			}
		})
	}
}

// TestRunwaysDrawn checks both halves are needed: the switch and the data.
func TestRunwaysDrawn(t *testing.T) {
	t.Parallel()

	set := stripSet(t, strip(3, 0, 2))

	for _, testCase := range []struct {
		name string
		on   bool
		set  *runways.Set
		want bool
	}{
		{name: "on with data", on: true, set: set, want: true},
		{name: "on without data", on: true, want: false},
		{name: "off with data", set: set, want: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scene := &Scene{runways: testCase.on, runwaySet: testCase.set}
			if got := scene.runwaysDrawn(); got != testCase.want {
				t.Errorf("runwaysDrawn = %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestRunwaysRebuildTheLayer checks the switch is in the layer key: turning
// the runways on over a still scope has to redraw the background.
func TestRunwaysRebuildTheLayer(t *testing.T) {
	t.Parallel()

	scene, canv, _ := layerScene(t)
	WithRunways(stripSet(t, strip(3, 0, 2)))(scene)

	scene.Apply(Settings{RangeNm: layerRangeNm})
	scene.Draw(canv, 0)

	scene.Apply(Settings{RangeNm: layerRangeNm, Runways: true})
	scene.Draw(canv, 0)

	if scene.layerRuns != 2 {
		t.Errorf("layerRuns after turning the runways on = %d, want 2", scene.layerRuns)
	}
}

// TestMinimalRunwaysKeepALayer checks that the bare flat view with nothing
// but the runways on still draws them from a cached layer rather than
// dropping into the layerless path, where they would never be drawn at all.
func TestMinimalRunwaysKeepALayer(t *testing.T) {
	t.Parallel()

	scene, _, _ := layerScene(t)
	WithRunways(stripSet(t, strip(3, 0, 2)))(scene)
	scene.Apply(Settings{View: ViewMinimal, Runways: true})

	if scene.layerless() {
		t.Error("minimal with only the runways on is layerless, want a layer for them")
	}

	scene.Apply(Settings{View: ViewMinimal})

	if !scene.layerless() {
		t.Error("minimal with everything off has a layer, want none")
	}
}

// inkCount is how many pixels of the canvas are exactly col.
func inkCount(canv *canvas.Canvas, scene *Scene) int {
	ink := scene.runwayInk()
	count := 0

	for index := 0; index+3 < len(canv.Image().Pix); index += 4 {
		pix := canv.Image().Pix[index : index+4 : index+4]
		if pix[0] == ink.R && pix[1] == ink.G && pix[2] == ink.B {
			count++
		}
	}

	return count
}

// TestFlatRunwaysAreCulled checks the three things that keep a runway off
// the flat view: too short on screen to say anything, outside the edge of the
// picture, and fine when it is neither.
func TestFlatRunwaysAreCulled(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		rangeNm float64
		strip   runways.Runway
		drawn   bool
	}{
		{name: "two miles at twenty miles is drawn", rangeNm: 20, strip: strip(3, 0, 2), drawn: true},
		{name: "two miles at four hundred miles is a dot", rangeNm: 400, strip: strip(3, 0, 2)},
		{name: "a runway past the edge is clipped away", rangeNm: 20, strip: strip(0, 30, 2)},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			canv, err := canvas.New(layerCanvasWidth, layerCanvasHeight)
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}

			// The receiver's marker is drawn in the runways' ink, so the
			// test compares against the same frame drawn with them off.
			off, err := canvas.New(layerCanvasWidth, layerCanvasHeight)
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}

			src := &stubSource{frame: layerFrame(layerBaseLat)}
			scene := New(layerTestFaces(t), src, scope.New(scope.WithCurrent(testCase.rangeNm)),
				WithRunways(stripSet(t, testCase.strip)))
			scene.Apply(Settings{View: ViewMinimal, RangeNm: testCase.rangeNm})
			scene.Draw(off, 0)
			scene.Apply(Settings{View: ViewMinimal, RangeNm: testCase.rangeNm, Runways: true})
			scene.Draw(canv, 0)

			if got := !bytes.Equal(canv.Image().Pix, off.Image().Pix); got != testCase.drawn {
				t.Errorf("runway drawn = %v, want %v", got, testCase.drawn)
			}
		})
	}
}

// TestTiltedRunwaysAreCulled is the same for the tilted views, where the
// culls are the reach and the runway's scale at its depth. The reach is widened by hand for the
// case behind the camera, which no real reach gets to: it is the guard for a
// camera that one day does.
func TestTiltedRunwaysAreCulled(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		rangeNm float64
		reachNm float64
		strip   runways.Runway
		drawn   bool
	}{
		{name: "inside the reach is drawn", rangeNm: 20, strip: strip(3, 0, 2), drawn: true},
		{name: "outside the reach is not", rangeNm: 20, strip: strip(0, 60, 2)},
		{name: "behind the camera is not", rangeNm: 20, reachNm: 1000, strip: strip(0, -400, 2)},
		{name: "a dot at a long range is not", rangeNm: 400, strip: strip(3, 0, 0.5)},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			canv, err := canvas.New(layerCanvasWidth, layerCanvasHeight)
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}

			frame := layerFrame(layerBaseLat)
			scene := New(layerTestFaces(t), &stubSource{frame: frame}, scope.New(scope.WithCurrent(testCase.rangeNm)),
				WithRunways(stripSet(t, testCase.strip)))
			scene.Apply(Settings{View: ViewMinimal3D, RangeNm: testCase.rangeNm, Runways: true, Orbit: ToggleOff})
			scene.pal.Muted = scene.pal.Warn

			lay := stalkLayout(scene, canv)

			view, drawable := scene.measure3D(lay, frame, 0)
			if !drawable {
				t.Fatal("measure3D found no room")
			}

			if testCase.reachNm > 0 {
				view.reachNm = testCase.reachNm
			}

			canv.Clear(scene.pal.Field)
			scene.drawRunways3(canv, view, 1)

			if got := inkCount(canv, scene) > 0; got != testCase.drawn {
				t.Errorf("runway drawn = %v, want %v", got, testCase.drawn)
			}
		})
	}
}

// TestTiltedRunwayAcrossTheLens checks a runway whose middle is just in front
// of the camera and whose far end is behind it is dropped rather than drawn
// to the mirrored ghost a point behind the lens projects to.
func TestTiltedRunwayAcrossTheLens(t *testing.T) {
	t.Parallel()

	canv, err := canvas.New(layerCanvasWidth, layerCanvasHeight)
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}

	frame := layerFrame(layerBaseLat)
	scene := New(layerTestFaces(t), &stubSource{frame: frame}, scope.New(scope.WithCurrent(layerRangeNm)))
	scene.Apply(Settings{View: ViewMinimal3D, RangeNm: layerRangeNm, Runways: true, Orbit: ToggleOff})
	scene.pal.Muted = color.RGBA{R: 0xFF, A: 0xFF}

	view, drawable := scene.measure3D(stalkLayout(scene, canv), frame, 0)
	if !drawable {
		t.Fatal("measure3D found no room")
	}

	// The camera stands due south looking north, so walking north along the
	// ground finds the row a mile in front of the lens.
	northNm := -1000.0
	for view.cam.depth(point3{north: northNm}) < 1 {
		northNm += 0.25
	}

	WithRunways(stripSet(t, strip(0, northNm, 5)))(scene)

	view.reachNm = 2000

	canv.Clear(scene.pal.Field)
	scene.drawRunways3(canv, view, 1)

	if inkCount(canv, scene) != 0 {
		t.Error("a runway across the lens was drawn")
	}
}

// TestTiltedRunwaysNeedAPosition checks a view with nothing to project from
// draws no runway rather than one around (0, 0).
func TestTiltedRunwaysNeedAPosition(t *testing.T) {
	t.Parallel()

	canv, err := canvas.New(layerCanvasWidth, layerCanvasHeight)
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}

	scene := &Scene{runways: true, runwaySet: stripSet(t, strip(3, 0, 2))}
	scene.pal.Muted = color.RGBA{R: 0xFF, A: 0xFF}
	scene.drawRunways3(canv, scene3{}, 1)

	if inkCount(canv, scene) != 0 {
		t.Error("a view with no position drew a runway")
	}
}

// TestAtFAgreesWithAt checks the unrounded projection lands within half a
// pixel of the rounded one and refuses what at refuses.
func TestAtFAgreesWithAt(t *testing.T) {
	t.Parallel()

	scene, canv, _ := layerScene(t)
	scene.Apply(Settings{View: View3D, Orbit: ToggleOff})
	lay := stalkLayout(scene, canv)

	view, drawable := scene.measure3D(lay, layerFrame(layerBaseLat), 0)
	if !drawable {
		t.Fatal("measure3D found no room")
	}

	for _, testCase := range []struct {
		name  string
		point point3
		seen  bool
	}{
		{name: "the origin", point: point3{}, seen: true},
		{name: "a point east", point: point3{east: 7.3, north: 2.1}, seen: true},
		{name: "behind the camera", point: point3{north: -1000}},
		{name: "far off to the side", point: point3{east: 1e6}},
		{name: "a NaN", point: point3{east: math.NaN()}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			exactX, exactY, fine := view.cam.atF(testCase.point)
			pixelX, pixelY, rounded := view.cam.at(testCase.point)

			if fine != testCase.seen || rounded != testCase.seen {
				t.Fatalf("atF seen = %v, at seen = %v, want %v", fine, rounded, testCase.seen)
			}

			if fine && (math.Abs(exactX-float64(pixelX)) > 0.5 || math.Abs(exactY-float64(pixelY)) > 0.5) {
				t.Errorf("atF = (%.2f, %.2f), at = (%d, %d)", exactX, exactY, pixelX, pixelY)
			}
		})
	}
}
