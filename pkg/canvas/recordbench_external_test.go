package canvas_test

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/hyperized/uScope/pkg/canvas"
)

// The synthetic frame's size and mix. It is shaped like a heavy perspective
// frame: thousands of short translucent quads and thin steep lines, a few
// full-width bands blended over the picture, one large polygon fill with
// zones, and a few thousand single-pixel marks and tiny blocks.
const (
	benchWidth  = 2560
	benchHeight = 1440

	benchQuads  = 3000
	benchLines  = 2000
	benchWashes = 6
	benchMarks  = 3000
	benchBlocks = 2000
	benchRing   = 2000
)

// benchFrame is the synthetic frame's arguments, drawn once so every
// iteration draws the same picture.
type benchFrame struct {
	quads    [][4]image.Point
	quadCols []color.RGBA
	lines    [][4]float64
	washes   []image.Rectangle
	marks    []image.Point
	blocks   []image.Rectangle
	ground   []canvas.ZonedLayer
	zones    [][]image.Point
}

func newBenchFrame() *benchFrame {
	rng := rand.New(rand.NewPCG(42, 42)) //nolint:gosec // reproducible benchmark input.
	frame := &benchFrame{}

	for range benchQuads {
		corner := image.Pt(rng.IntN(benchWidth), rng.IntN(benchHeight))
		wide, tall := 4+rng.IntN(36), 4+rng.IntN(36)
		frame.quads = append(frame.quads, [4]image.Point{
			corner, corner.Add(image.Pt(wide, rng.IntN(5))),
			corner.Add(image.Pt(wide+rng.IntN(5), tall)), corner.Add(image.Pt(rng.IntN(5), tall)),
		})
		frame.quadCols = append(frame.quadCols, someColour(rng))
	}

	for range benchLines {
		x, y := rng.Float64()*benchWidth, rng.Float64()*benchHeight
		frame.lines = append(frame.lines, [4]float64{x, y, x + rng.Float64()*20 - 10, y + 50 + rng.Float64()*150})
	}

	for index := range benchWashes {
		top := index * benchHeight / benchWashes
		frame.washes = append(frame.washes, image.Rect(0, top, benchWidth, top+40))
	}

	for range benchMarks {
		frame.marks = append(frame.marks, image.Pt(rng.IntN(benchWidth), rng.IntN(benchHeight)))
	}

	for range benchBlocks {
		corner := image.Pt(rng.IntN(benchWidth), rng.IntN(benchHeight))
		frame.blocks = append(frame.blocks, image.Rectangle{Min: corner, Max: corner.Add(image.Pt(2, 2))})
	}

	centre := image.Pt(benchWidth/2, benchHeight*2/3)
	frame.ground = []canvas.ZonedLayer{{
		Rings: [][]image.Point{ringAround(centre, benchRing, func(index int) float64 {
			return 900 + 120*math.Sin(float64(index)*0.37) + 40*math.Sin(float64(index)*2.9)
		})},
		Inks: []color.RGBA{
			{R: 20, G: 40, B: 30, A: 0xFF}, {R: 30, G: 60, B: 40, A: 0xFF}, {R: 40, G: 80, B: 50, A: 0xFF},
		},
	}}

	for _, radius := range []float64{300, 600} {
		frame.zones = append(frame.zones, ringAround(centre, 128, func(int) float64 { return radius }))
	}

	return frame
}

// ringAround is count points around centre, each at the distance radius
// gives for its index.
func ringAround(centre image.Point, count int, radius func(int) float64) []image.Point {
	ring := make([]image.Point, count)

	for index := range ring {
		angle := 2 * math.Pi * float64(index) / float64(count)
		ring[index] = centre.Add(image.Pt(int(radius(index)*math.Cos(angle)), int(radius(index)*math.Sin(angle)*0.5)))
	}

	return ring
}

// draw paints the frame, calling between after each group of calls. A
// between that reads the picture through Image is a frame with a few pieces
// of its own pixel work, and makes six replays a frame instead of one.
func (f *benchFrame) draw(canv *canvas.Canvas, between func()) {
	bounds := canv.Bounds()
	barrier := between

	canv.FillLayersZoned(f.ground, f.zones, bounds)
	barrier()

	for index, quad := range f.quads {
		canv.BlendQuad(quad, bounds, f.quadCols[index], 0.35)
	}

	barrier()

	for index, line := range f.lines {
		canv.BlendLineAA(line[0], line[1], line[2], line[3], 1+index%2, canvas.Cyan, 0.6)
	}

	barrier()

	for _, wash := range f.washes {
		canv.BlendRect(wash, canvas.Black, 0.4)
	}

	barrier()

	for _, mark := range f.marks {
		canv.Set(mark.X, mark.Y, canvas.White)
	}

	barrier()

	for _, block := range f.blocks {
		canv.FillRect(block, canvas.Yellow)
	}
}

// BenchmarkRecordedFrame draws the synthetic frame without a recorder, and
// recorded and replayed at one to four workers, and at four with no spin,
// each in one replay, in six with a barrier between the groups, and in six
// with a Handoff between them. ns/op is the frame's wall time and cpu-ns/op
// the CPU every thread spent on it; command-B is the command list and its
// band index, arena-B the copied arguments.
func BenchmarkRecordedFrame(b *testing.B) {
	frame := newBenchFrame()

	for _, testCase := range []struct {
		name    string
		between func(*canvas.Canvas, *canvas.Recorder) func()
	}{
		{name: "one-replay", between: func(*canvas.Canvas, *canvas.Recorder) func() { return func() {} }},
		{name: "six-replays", between: func(canv *canvas.Canvas, _ *canvas.Recorder) func() {
			return func() { canv.Image() }
		}},
		{name: "five-handoffs", between: func(_ *canvas.Canvas, rec *canvas.Recorder) func() {
			if rec == nil {
				return func() {}
			}

			return rec.Handoff
		}},
	} {
		b.Run(testCase.name, func(b *testing.B) { benchFrameAt(b, frame, testCase.between) })
	}
}

// benchFrameAt is BenchmarkRecordedFrame for one thing done between the
// frame's groups. between makes that thing for a canvas and its recorder,
// which is nil for the serial draw.
func benchFrameAt(b *testing.B, frame *benchFrame, between func(*canvas.Canvas, *canvas.Recorder) func()) {
	b.Helper()

	b.Run("serial", func(b *testing.B) {
		canv, _ := canvas.New(benchWidth, benchHeight)
		pause := between(canv, nil)
		frame.draw(canv, pause)

		runBench(b, func() { frame.draw(canv, pause) }, nil)
	})

	for _, testCase := range []struct {
		workers int
		spin    time.Duration
		name    string
	}{
		{workers: 1}, {workers: 2}, {workers: 3}, {workers: 4},
		{workers: 4, spin: -1, name: "workers4-nospin"},
	} {
		name := testCase.name
		if name == "" {
			name = fmt.Sprintf("workers%d", testCase.workers)
		}

		b.Run(name, func(b *testing.B) {
			opts := []canvas.RecorderOption{canvas.WithWorkers(testCase.workers)}
			if testCase.spin < 0 {
				opts = append(opts, canvas.WithSpin(0))
			}

			rec := canvas.NewRecorder(opts...)
			defer rec.Close()

			canv, _ := canvas.New(benchWidth, benchHeight)
			pause := between(canv, rec)
			step := func() {
				rec.Begin(canv)
				frame.draw(canv, pause)
				rec.End()
			}

			step()
			runBench(b, step, rec)
		})
	}
}

// runBench times step and reports CPU per frame and, with a recorder, its
// memory per frame.
func runBench(b *testing.B, step func(), rec *canvas.Recorder) {
	b.Helper()
	b.ReportAllocs()
	b.ResetTimer()

	start := processCPU()

	for b.Loop() {
		step()
	}

	b.ReportMetric(float64(processCPU()-start)/float64(b.N), "cpu-ns/op")

	if rec != nil {
		stats := rec.Stats()
		b.ReportMetric(float64(stats.CommandBytes+stats.IndexBytes), "command-B")
		b.ReportMetric(float64(stats.ArenaBytes), "arena-B")
		b.ReportMetric(float64(stats.Commands), "commands")
	}
}
