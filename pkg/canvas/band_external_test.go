package canvas_test

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/hyperized/uScope/pkg/canvas"
)

// call is one primitive with its arguments already drawn, so the same call
// can be made on the whole canvas and again on every band of it.
type call func(*canvas.Canvas)

// shaper draws the arguments for one call on target from rng.
type shaper func(rng *rand.Rand, target image.Rectangle) call

// bandShapers is every primitive that paints, by name. The fills are the ones
// the band restart exists for; the rest are here because Band promises every
// primitive, and a later change to any of them should have to keep that.
//
//nolint:gochecknoglobals // a test table.
var bandShapers = map[string]shaper{
	"Set": func(rng *rand.Rand, target image.Rectangle) call {
		at, col := somePoint(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.Set(at.X, at.Y, col) }
	},
	"Blend": func(rng *rand.Rand, target image.Rectangle) call {
		at, col, alpha := somePoint(rng, target), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.Blend(at.X, at.Y, col, alpha) }
	},
	"Clear": func(rng *rand.Rand, _ image.Rectangle) call {
		col := someColour(rng)

		return func(c *canvas.Canvas) { c.Clear(col) }
	},
	"FillRect": func(rng *rand.Rand, target image.Rectangle) call {
		rect, col := someRect(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.FillRect(rect, col) }
	},
	"BlendRect": func(rng *rand.Rand, target image.Rectangle) call {
		rect, col, alpha := someRect(rng, target), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendRect(rect, col, alpha) }
	},
	"Rect": func(rng *rand.Rand, target image.Rectangle) call {
		rect, col := someRect(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.Rect(rect, col) }
	},
	"StrokeRect": func(rng *rand.Rand, target image.Rectangle) call {
		rect, width, col := someRect(rng, target), rng.IntN(6), someColour(rng)

		return func(c *canvas.Canvas) { c.StrokeRect(rect, width, col) }
	},
	"Line": func(rng *rand.Rand, target image.Rectangle) call {
		from, to, col := somePoint(rng, target), somePoint(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.Line(from.X, from.Y, to.X, to.Y, col) }
	},
	"StrokeLine": func(rng *rand.Rand, target image.Rectangle) call {
		from, to, width, col := somePoint(rng, target), somePoint(rng, target), rng.IntN(5), someColour(rng)

		return func(c *canvas.Canvas) { c.StrokeLine(from.X, from.Y, to.X, to.Y, width, col) }
	},
	"LineAA": func(rng *rand.Rand, target image.Rectangle) call {
		line, col := someLine(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.LineAA(line.x0, line.y0, line.x1, line.y1, col) }
	},
	"StrokeLineAA": func(rng *rand.Rand, target image.Rectangle) call {
		line, width, col := someLine(rng, target), rng.IntN(6), someColour(rng)

		return func(c *canvas.Canvas) { c.StrokeLineAA(line.x0, line.y0, line.x1, line.y1, width, col) }
	},
	"BlendLineAA": func(rng *rand.Rand, target image.Rectangle) call {
		line, width, col, alpha := someLine(rng, target), rng.IntN(6), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendLineAA(line.x0, line.y0, line.x1, line.y1, width, col, alpha) }
	},
	"Circle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, col := somePoint(rng, target), rng.IntN(40), someColour(rng)

		return func(c *canvas.Canvas) { c.Circle(at.X, at.Y, radius, col) }
	},
	"FillCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, col := somePoint(rng, target), rng.IntN(40), someColour(rng)

		return func(c *canvas.Canvas) { c.FillCircle(at.X, at.Y, radius, col) }
	},
	"BlendCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, col, alpha := somePoint(rng, target), rng.IntN(40), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendCircle(at.X, at.Y, radius, col, alpha) }
	},
	"StrokeCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, width, col := somePoint(rng, target), rng.IntN(40), rng.IntN(6), someColour(rng)

		return func(c *canvas.Canvas) { c.StrokeCircle(at.X, at.Y, radius, width, col) }
	},
	"BlendStrokeCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, width := somePoint(rng, target), rng.IntN(40), rng.IntN(6)
		col, alpha := someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendStrokeCircle(at.X, at.Y, radius, width, col, alpha) }
	},
	"DashedCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, dash, gap, col := somePoint(rng, target), rng.IntN(40), rng.IntN(6), rng.IntN(6), someColour(rng)

		return func(c *canvas.Canvas) { c.DashedCircle(at.X, at.Y, radius, dash, gap, col) }
	},
	"StrokeDashedCircle": func(rng *rand.Rand, target image.Rectangle) call {
		at, radius, dash, gap := somePoint(rng, target), rng.IntN(40), rng.IntN(6), rng.IntN(6)
		width, col := rng.IntN(5), someColour(rng)

		return func(c *canvas.Canvas) { c.StrokeDashedCircle(at.X, at.Y, radius, dash, gap, width, col) }
	},
	"FillTriangle": func(rng *rand.Rand, target image.Rectangle) call {
		// FillTriangle tests every pixel of its box against three edges, so
		// a triangle the size of the picture costs the picture's area on
		// every band. Triangles within a 60-pixel box around a random point
		// still cross band edges and the picture's edges.
		near := image.Rectangle{Min: somePoint(rng, target)}
		near.Max = near.Min.Add(image.Pt(60, 60))
		a, b, d, col := somePoint(rng, near), somePoint(rng, near), somePoint(rng, near), someColour(rng)

		return func(c *canvas.Canvas) { c.FillTriangle(a.X, a.Y, b.X, b.Y, d.X, d.Y, col) }
	},
	"FillPolygon": func(rng *rand.Rand, target image.Rectangle) call {
		rings, clip, col := someRings(rng, target), someClip(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.FillPolygon(rings, clip, col) }
	},
	"BlendPolygon": func(rng *rand.Rand, target image.Rectangle) call {
		rings, clip, col, alpha := someRings(rng, target), someClip(rng, target), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendPolygon(rings, clip, col, alpha) }
	},
	"BlendQuad": func(rng *rand.Rand, target image.Rectangle) call {
		quad := [4]image.Point{
			somePoint(rng, target), somePoint(rng, target), somePoint(rng, target), somePoint(rng, target),
		}
		clip, col, alpha := someClip(rng, target), someColour(rng), someAlpha(rng)

		return func(c *canvas.Canvas) { c.BlendQuad(quad, clip, col, alpha) }
	},
	"FillPolygonZoned": func(rng *rand.Rand, target image.Rectangle) call {
		rings, zones, clip, inks := someRings(rng, target), someRings(rng, target), someClip(rng, target), someInks(rng)

		return func(c *canvas.Canvas) { c.FillPolygonZoned(rings, zones, clip, inks) }
	},
	"FillLayersZoned": func(rng *rand.Rand, target image.Rectangle) call {
		layers := make([]canvas.ZonedLayer, 1+rng.IntN(3))
		for index := range layers {
			layers[index] = canvas.ZonedLayer{Rings: someRings(rng, target), Inks: someInks(rng)}
		}

		zones, clip := someRings(rng, target), someClip(rng, target)

		return func(c *canvas.Canvas) { c.FillLayersZoned(layers, zones, clip) }
	},
	"ClearRows": func(rng *rand.Rand, target image.Rectangle) call {
		rows, rest := someRows(rng, target), someColour(rng)

		return func(c *canvas.Canvas) { c.ClearRows(rows, rest) }
	},
	"PaintRows": func(rng *rand.Rand, target image.Rectangle) call {
		painter := &rowMixer{key: someByte(rng)}
		top := target.Min.Y - reach + rng.IntN(target.Dy()+2*reach)
		bottom := top + rng.IntN(target.Dy())

		return func(c *canvas.Canvas) { c.PaintRows(painter, top, bottom) }
	},
	"ClearRowsExcept": func(rng *rand.Rand, target image.Rectangle) call {
		rows, rest := someRows(rng, target), someColour(rng)

		skip := make([]bool, rng.IntN(target.Dy()+5))
		for index := range skip {
			skip[index] = rng.IntN(3) == 0
		}

		return func(c *canvas.Canvas) { c.ClearRowsExcept(rows, rest, skip) }
	},
}

// rowMixer is the test RowPainter: it mixes every pixel of its rows with
// what is already there and with the pixel's own coordinates, so a row
// painted twice, or out of order, or by the wrong band, comes out wrong.
// It notes any call that breaks RowPainter's promise about its rows.
type rowMixer struct {
	key    uint8
	broken atomic.Bool
}

func (m *rowMixer) PaintRows(dst *image.RGBA, top, bottom int) {
	if top < dst.Rect.Min.Y || bottom > dst.Rect.Max.Y || top >= bottom {
		m.broken.Store(true)

		return
	}

	for y := top; y < bottom; y++ {
		for x := dst.Rect.Min.X; x < dst.Rect.Max.X; x++ {
			pix := dst.Pix[dst.PixOffset(x, y):][:4]
			pix[0] = pix[0]*3 + m.key + uint8(x) //nolint:gosec // wraps on purpose.
			pix[1] ^= m.key + uint8(y)           //nolint:gosec // wraps on purpose.
			pix[2] = pix[2]/2 + pix[0]/2
		}
	}
}

// reach is how far past its target a random coordinate may fall, so that
// every shape gets clipped on some draws.
const reach = 20

func somePoint(rng *rand.Rand, target image.Rectangle) image.Point {
	return image.Pt(target.Min.X-reach+rng.IntN(target.Dx()+2*reach), target.Min.Y-reach+rng.IntN(target.Dy()+2*reach))
}

func someRect(rng *rand.Rand, target image.Rectangle) image.Rectangle {
	return image.Rectangle{Min: somePoint(rng, target), Max: somePoint(rng, target)}.Canon()
}

// someClip is usually the target or most of it, and sometimes any rectangle
// at all, which is how the scenes call the fills.
func someClip(rng *rand.Rand, target image.Rectangle) image.Rectangle {
	if rng.IntN(3) == 0 {
		return someRect(rng, target)
	}

	return target.Inset(rng.IntN(9))
}

// segment is a line's two ends in float coordinates.
type segment struct{ x0, y0, x1, y1 float64 }

func someLine(rng *rand.Rand, target image.Rectangle) segment {
	coordinate := func(low, size int) float64 {
		return float64(low-reach) + rng.Float64()*float64(size+2*reach)
	}

	return segment{
		x0: coordinate(target.Min.X, target.Dx()), y0: coordinate(target.Min.Y, target.Dy()),
		x1: coordinate(target.Min.X, target.Dx()), y1: coordinate(target.Min.Y, target.Dy()),
	}
}

func someColour(rng *rand.Rand) color.RGBA {
	return color.RGBA{R: someByte(rng), G: someByte(rng), B: someByte(rng), A: 0xFF}
}

func someByte(rng *rand.Rand) uint8 {
	return uint8(rng.UintN(256)) //nolint:gosec // UintN(256) is below 256.
}

// someAlpha runs a little past one, so the opaque path of each blend gets
// drawn too.
func someAlpha(rng *rand.Rand) float64 { return rng.Float64() * 1.2 }

func someRings(rng *rand.Rand, target image.Rectangle) [][]image.Point {
	rings := make([][]image.Point, 1+rng.IntN(3))
	for index := range rings {
		ring := make([]image.Point, 3+rng.IntN(10))
		for at := range ring {
			ring[at] = somePoint(rng, target)
		}

		rings[index] = ring
	}

	return rings
}

func someInks(rng *rand.Rand) []color.RGBA {
	inks := make([]color.RGBA, rng.IntN(4))
	for index := range inks {
		inks[index] = someColour(rng)
	}

	return inks
}

func someRows(rng *rand.Rand, target image.Rectangle) []color.RGBA {
	rows := make([]color.RGBA, rng.IntN(target.Dy()+5))
	for index := range rows {
		rows[index] = someColour(rng)
	}

	return rows
}

// noise is a canvas of size filled from seed, so every blend has something
// to blend over.
func noise(t *testing.T, size image.Point, seed uint64) *canvas.Canvas {
	t.Helper()

	canv, err := canvas.New(size.X, size.Y)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Made once for each size and seed and copied after: under the race
	// detector, filling a picture a byte at a time was a large part of the
	// tests that make hundreds of these.
	key := noiseKey{size: size, seed: seed}

	pix, ok := noises.Load(key)
	if !ok {
		fresh := make([]byte, len(canv.Image().Pix))
		rng := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // test noise, not a secret.

		for index := range fresh {
			fresh[index] = someByte(rng)
		}

		pix, _ = noises.LoadOrStore(key, fresh)
	}

	copy(canv.Image().Pix, pix.([]byte)) //nolint:forcetypeassert // only []byte is stored.

	return canv
}

// noiseKey picks one noise picture.
type noiseKey struct {
	size image.Point
	seed uint64
}

// noises holds noise's bytes by size and seed.
//
//nolint:gochecknoglobals // a cache shared by parallel tests.
var noises sync.Map

// targetBoxes are what the calls are drawn through: the canvas itself, a
// window inside it, and a window hanging off its top left. A zero box means
// the canvas itself.
func targetBoxes(size image.Point) []image.Rectangle {
	return []image.Rectangle{
		{},
		image.Rect(5, 7, size.X-3, size.Y-2),
		image.Rect(-4, -6, size.X/2+1, size.Y/2+3),
	}
}

// through is the canvas a call aimed at box is drawn on.
func through(t *testing.T, canv *canvas.Canvas, box image.Rectangle) *canvas.Canvas {
	t.Helper()

	if box.Empty() {
		return canv
	}

	sub, ok := canv.Sub(box)
	if !ok {
		t.Fatalf("Sub(%v) on %v: no room", box, canv.Bounds())
	}

	return sub
}

// TestBandDrawsTheSameBytes draws each primitive with random arguments on
// the whole canvas, and again on a copy of it band by band, and wants the two
// byte for byte equal. The calls go through the canvas and through two
// windows of it, on odd sizes, with bands from one row to one short of the
// whole height.
func TestBandDrawsTheSameBytes(t *testing.T) {
	t.Parallel()

	for _, name := range slices.Sorted(maps.Keys(bandShapers)) {
		for _, size := range []image.Point{{37, 53}, {101, 67}, {255, 143}} {
			for _, height := range bandHeights(size) {
				t.Run(fmt.Sprintf("%s/%dx%d/band%d", name, size.X, size.Y, height), func(t *testing.T) {
					t.Parallel()

					for seed := range uint64(bandSeeds) {
						checkBands(t, bandShapers[name], size, height, seed)
					}
				})
			}
		}
	}
}

// bandHeights is the band heights a picture of size is cut into: one, three,
// seven, 45 and one short of the whole.
//
// A line or a ring walks its whole length on every band, whatever part of
// it the band holds, so a picture cut into bands of one row costs its
// height in passes over every call. Under the race detector with coverage
// on that was most of the package's time. So only the smallest picture is
// cut into single rows, the middle one starts at three, and the widest at
// seven; every height is still drawn, and each picture keeps the long bands
// it is there for.
func bandHeights(size image.Point) []int {
	switch {
	case size.X > wideBand:
		return []int{7, 45, size.Y - 1}
	case size.X > narrowBand:
		return []int{3, 7, 45, size.Y - 1}
	default:
		return []int{1, 3, 7, 45, size.Y - 1}
	}
}

// The widths at which bandHeights stops cutting single rows, and rows of
// three.
const (
	narrowBand = 50
	wideBand   = 200
)

// bandSeeds is how many seeds of random calls each case draws.
const bandSeeds = 2

// bandCalls is how many calls each target gets per seed.
const bandCalls = 40

func checkBands(t *testing.T, shape shaper, size image.Point, height int, seed uint64) {
	t.Helper()

	rng := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // reproducible test input.
	whole := noise(t, size, seed)
	windows := windowsOf(t, whole)
	calls := make([]aimed, 0, len(windows)*bandCalls)

	for index, window := range windows {
		for range bandCalls {
			calls = append(calls, aimed{target: index, draw: shape(rng, window.Bounds())})
		}
	}

	drawAimed(windows, calls)

	banded := noise(t, size, seed)
	parents := windowsOf(t, banded)

	for top := 0; top < size.Y; top += height {
		drawAimed(bandsOf(parents, top, top+height), calls)
	}

	if !bytes.Equal(whole.Image().Pix, banded.Image().Pix) {
		t.Fatalf("seed %d: drawn band by band, %d bytes differ from the whole",
			seed, countDiffering(whole.Image().Pix, banded.Image().Pix))
	}
}

// aimed is a call and which of the windows it is drawn through.
type aimed struct {
	target int
	draw   call
}

// windowsOf is the canvas and its two windows, in targetBoxes' order.
func windowsOf(t *testing.T, canv *canvas.Canvas) []*canvas.Canvas {
	t.Helper()

	boxes := targetBoxes(canv.Bounds().Size())
	windows := make([]*canvas.Canvas, len(boxes))

	for index, box := range boxes {
		windows[index] = through(t, canv, box)
	}

	return windows
}

// bandsOf cuts the rows from top up to bottom out of each window, nil where
// a window has none of them.
func bandsOf(windows []*canvas.Canvas, top, bottom int) []*canvas.Canvas {
	bands := make([]*canvas.Canvas, len(windows))

	for index, window := range windows {
		bands[index], _ = window.Band(top, bottom)
	}

	return bands
}

// drawAimed makes each call, in order, on its target; a nil target is a
// window the band missed.
func drawAimed(targets []*canvas.Canvas, calls []aimed) {
	for _, next := range calls {
		if target := targets[next.target]; target != nil {
			next.draw(target)
		}
	}
}

func countDiffering(a, b []byte) int {
	count := 0

	for index := range a {
		if a[index] != b[index] {
			count++
		}
	}

	return count
}

// TestBandCoveredRowsAgree holds CoveredRows on a band to the whole canvas's
// answer on the band's rows, counted from the parent's first row, with every
// other row unmarked.
func TestBandCoveredRowsAgree(t *testing.T) {
	t.Parallel()

	size := image.Pt(101, 67)
	rng := rand.New(rand.NewPCG(7, 7)) //nolint:gosec // reproducible test input.

	marked := 0

	for range 200 {
		whole := noise(t, size, 0)
		target := through(t, whole, image.Rect(5, 7, size.X-3, size.Y-2))

		// A large ring round most of the target, so some rows are covered.
		rings := [][]image.Point{
			{somePoint(rng, target.Bounds()).Sub(image.Pt(60, 60)), image.Pt(target.Bounds().Max.X+30, -40),
				somePoint(rng, target.Bounds()).Add(image.Pt(60, 60)), image.Pt(-40, target.Bounds().Max.Y+30)},
		}
		clip := someClip(rng, target.Bounds())
		want := target.CoveredRows(rings, clip, nil)
		marked += countTrue(want)

		top := target.Bounds().Min.Y + rng.IntN(target.Bounds().Dy())
		band, _ := target.Band(top, top+1+rng.IntN(20))
		got := band.CoveredRows(rings, clip, nil)

		if len(got) != len(want) {
			t.Fatalf("band marks %d rows, the whole %d", len(got), len(want))
		}

		for row := range want {
			y := row + target.Bounds().Min.Y
			inBand := y >= band.Bounds().Min.Y && y < band.Bounds().Max.Y

			if got[row] != (want[row] && inBand) {
				t.Fatalf("row %d of band %v: marked %v, whole %v", row, band.Bounds(), got[row], want[row])
			}
		}
	}

	if marked == 0 {
		t.Fatal("no draw covered a row, so the test compared nothing but empty marks")
	}
}

func countTrue(marks []bool) int {
	count := 0

	for _, mark := range marks {
		if mark {
			count++
		}
	}

	return count
}

// TestBandBounds holds Band to its parent's columns and rows, and to false
// when no row is left.
func TestBandBounds(t *testing.T) {
	t.Parallel()

	canv, err := canvas.New(20, 10)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	sub, _ := canv.Sub(image.Rect(2, 3, 18, 9))

	for _, testCase := range []struct {
		name        string
		parent      *canvas.Canvas
		top, bottom int
		want        image.Rectangle
		ok          bool
	}{
		{name: "inside", parent: canv, top: 2, bottom: 5, want: image.Rect(0, 2, 20, 5), ok: true},
		{name: "trimmed", parent: canv, top: -3, bottom: 40, want: image.Rect(0, 0, 20, 10), ok: true},
		{name: "of a window", parent: sub, top: 0, bottom: 5, want: image.Rect(2, 3, 18, 5), ok: true},
		{name: "below", parent: canv, top: 10, bottom: 12},
		{name: "above a window", parent: sub, top: 0, bottom: 3},
		{name: "backwards", parent: canv, top: 6, bottom: 4},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			band, ok := testCase.parent.Band(testCase.top, testCase.bottom)
			if ok != testCase.ok {
				t.Fatalf("Band(%d, %d) ok = %v, want %v", testCase.top, testCase.bottom, ok, testCase.ok)
			}

			if ok && band.Bounds() != testCase.want {
				t.Errorf("Band(%d, %d) = %v, want %v", testCase.top, testCase.bottom, band.Bounds(), testCase.want)
			}
		})
	}
}

// TestBandOfABandKeepsTheLayout cuts a band out of a band and wants a fill
// on it to match the same rows of the fill drawn whole: the layout belongs
// to the picture, not to the band it was cut from.
func TestBandOfABandKeepsTheLayout(t *testing.T) {
	t.Parallel()

	rng := rand.New(rand.NewPCG(3, 3)) //nolint:gosec // reproducible test input.
	size := image.Pt(101, 67)

	for range 50 {
		rings, col := someRings(rng, image.Rect(0, 0, size.X, size.Y)), someColour(rng)

		whole := noise(t, size, 1)
		whole.FillPolygon(rings, whole.Bounds(), col)

		banded := noise(t, size, 1)
		for top := 0; top < size.Y; top += 9 {
			outer, _ := banded.Band(top, top+9)

			for inner := top; inner < top+9; inner += 2 {
				if band, ok := outer.Band(inner, inner+2); ok {
					band.FillPolygon(rings, whole.Bounds(), col)
				}
			}
		}

		if !bytes.Equal(whole.Image().Pix, banded.Image().Pix) {
			t.Fatalf("bands of bands differ from the whole at %d bytes",
				countDiffering(whole.Image().Pix, banded.Image().Pix))
		}
	}
}

// TestBandsDrawConcurrently draws every primitive band by band with a
// goroutine per band, which is what Band is for, and wants the whole
// canvas's bytes. Under the race detector it is also the proof that no
// primitive reaches outside its band's rows or shares scratch between bands.
func TestBandsDrawConcurrently(t *testing.T) {
	t.Parallel()

	const (
		calls  = 600
		height = 13
	)

	size := image.Pt(211, 157)
	names := slices.Sorted(maps.Keys(bandShapers))

	for seed := range uint64(3) {
		rng := rand.New(rand.NewPCG(seed, 5)) //nolint:gosec // reproducible test input.
		whole := noise(t, size, seed)
		windows := windowsOf(t, whole)
		mixed := make([]aimed, calls)

		for index := range mixed {
			target := rng.IntN(len(windows))
			shape := bandShapers[names[rng.IntN(len(names))]]
			mixed[index] = aimed{target: target, draw: shape(rng, windows[target].Bounds())}
		}

		drawAimed(windows, mixed)

		banded := noise(t, size, seed)
		parents := windowsOf(t, banded)

		var group sync.WaitGroup

		for top := 0; top < size.Y; top += height {
			group.Go(func() { drawAimed(bandsOf(parents, top, top+height), mixed) })
		}

		group.Wait()

		if !bytes.Equal(whole.Image().Pix, banded.Image().Pix) {
			t.Fatalf("seed %d: bands drawn at once differ from the whole at %d bytes",
				seed, countDiffering(whole.Image().Pix, banded.Image().Pix))
		}
	}
}
