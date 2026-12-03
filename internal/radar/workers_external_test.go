package radar_test

import (
	"crypto/sha256"
	"fmt"
	"image"
	"runtime"
	"testing"
	"time"

	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/internal/radar"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/internal/theme"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/runways"
	"github.com/hyperized/uScope/pkg/shore"
)

// workerSizes are the pictures the scene is held to: the stream's size, and
// an odd one no band count divides evenly.
//
//nolint:gochecknoglobals // a test table.
var workerSizes = []image.Point{{X: 2560, Y: 1440}, {X: 641, Y: 479}}

// workerViews are every view the scene has.
//
//nolint:gochecknoglobals // a test table.
var workerViews = []radar.View{radar.ViewScope, radar.View3D, radar.ViewMinimal, radar.ViewMinimal3D}

// workerScene is the demo fleet with its airways history over the real
// coast and runways, in view under pal, with the demo's clock pinned so the
// fleet holds still and only the camera moves between frames.
func workerScene(tb testing.TB, view radar.View, pal theme.Palette, opts ...radar.Option) *radar.Scene {
	tb.Helper()

	set, err := shore.Load()
	if err != nil {
		tb.Fatalf("shore.Load: %v", err)
	}

	strips, err := runways.Load()
	if err != nil {
		tb.Fatalf("runways.Load: %v", err)
	}

	pinned := time.Date(2026, time.December, 1, 19, 0, 0, 0, time.UTC)

	demo, err := source.NewDemo(
		source.WithDemoLocation(schipholLat, schipholLon),
		source.WithDemoClock(func() time.Time { return pinned }),
		source.WithDemoAirways(),
	)
	if err != nil {
		tb.Fatalf("source.NewDemo: %v", err)
	}

	scene := radar.New(testFaces(tb), demo, scope.New(),
		append([]radar.Option{radar.WithShore(set), radar.WithRunways(strips)}, opts...)...)
	scene.Apply(radar.Settings{
		View: view, Tilt: 25, RangeNm: 60, Runways: true, Airways: true,
		MinimalShore: true, MinimalAirports: true,
	})
	scene.SetPalette(pal)

	return scene
}

// orbitHashes draws a number of frames of scene, spread evenly round one
// orbit, on a fresh canvas of size, and hashes each.
func orbitHashes(tb testing.TB, scene *radar.Scene, size image.Point, frames int) [][sha256.Size]byte {
	tb.Helper()

	canv, err := canvas.New(size.X, size.Y)
	if err != nil {
		tb.Fatalf("canvas.New: %v", err)
	}

	hashes := make([][sha256.Size]byte, frames)
	elapsed := time.Duration(0)

	for index := range hashes {
		elapsed += orbitPeriod / time.Duration(frames)
		scene.Draw(canv, elapsed)
		hashes[index] = sha256.Sum256(canv.Image().Pix)
	}

	return hashes
}

// TestDrawWorkersMatchSerial holds every view, by night and by day, at both
// sizes, to the serial picture byte for byte, with the camera going once
// round the orbit.
//
// The odd size takes thirty frames and every pairing of two, three and four
// workers with seven, thirteen and thirty-two bands. The stream's size takes
// six frames and three pairings, which still put every worker count and
// every band count on it. A race build takes fewer at the odd size; see
// workers_race_external_test.go. The cases run one after another, each scene closed
// before the next is made, so only one crew is alive at a time: on a runner
// with two cores, sixteen of them side by side under the race detector with
// coverage on took the package past go test's ten minutes.
//
//nolint:paralleltest,tparallel // the subtests run in turn on purpose; see above.
func TestDrawWorkersMatchSerial(t *testing.T) {
	t.Parallel()

	for _, view := range workerViews {
		for _, light := range []struct {
			name string
			pal  theme.Palette
		}{{name: "night", pal: theme.Night}, {name: "day", pal: theme.Day}} {
			for _, size := range workerSizes {
				t.Run(fmt.Sprintf("%s/%s/%dx%d", view, light.name, size.X, size.Y), func(t *testing.T) {
					checkWorkers(t, view, light.pal, size)
				})
			}
		}
	}
}

func checkWorkers(t *testing.T, view radar.View, pal theme.Palette, size image.Point) {
	t.Helper()

	frames := smallFrames
	if size == workerSizes[0] {
		frames = largeFrames
	}

	want := orbitHashes(t, workerScene(t, view, pal), size, frames)

	for _, pair := range pairingsFor(size) {
		scene := workerScene(t, view, pal, radar.WithDrawWorkers(pair.workers), radar.WithDrawBands(pair.bands))
		got := orbitHashes(t, scene, size, frames)
		scene.Close()

		for index := range want {
			if got[index] != want[index] {
				t.Fatalf("%d workers, %d bands: frame %d differs from the serial draw", pair.workers, pair.bands, index)
			}
		}
	}
}

// pairing is a worker count and a band count.
type pairing struct{ workers, bands int }

// pairingsFor is every pairing for the odd size, and three that between
// them hold every count for the stream's size. Without everyPairing the
// odd size gets three as well, crossed the other way, so between the two
// sizes each worker count still meets two band counts.
func pairingsFor(size image.Point) []pairing {
	if size == workerSizes[0] {
		return []pairing{{workers: 2, bands: 7}, {workers: 3, bands: 13}, {workers: 4, bands: 32}}
	}

	if !everyPairing {
		return []pairing{{workers: 2, bands: 13}, {workers: 3, bands: 32}, {workers: 4, bands: 7}}
	}

	all := make([]pairing, 0, 9)

	for _, workers := range []int{2, 3, 4} {
		for _, bands := range []int{7, 13, 32} {
			all = append(all, pairing{workers: workers, bands: bands})
		}
	}

	return all
}

// TestDrawWorkersAllocateNothing holds a recorded frame at four workers to
// zero allocations in every view, once the camera has been round once. It
// draws at the odd size: what it guards does not depend on the size, and
// the stream's size cost minutes under the race detector.
//
// The warm-up is a whole orbit because what grows depends on the angle: the
// largest fill a band meets, and so its scratch, changes as the camera
// turns, the same as the serial scene's scratch does. The frames step two
// seconds at a time, which divides the orbit, so the measured frames stand
// at angles the warm-up has already drawn.
//
//nolint:paralleltest // AllocsPerRun refuses to run inside a parallel test.
func TestDrawWorkersAllocateNothing(t *testing.T) {
	for _, view := range workerViews {
		scene := workerScene(t, view, theme.Night, radar.WithDrawWorkers(4))

		canv, err := canvas.New(allocSize.X, allocSize.Y)
		if err != nil {
			t.Fatalf("canvas.New: %v", err)
		}

		elapsed := time.Duration(0)
		frame := func() {
			elapsed += orbitStep
			scene.Draw(canv, elapsed)
		}

		for range orbitFrames {
			frame()
		}

		// AllocsPerRun reads a process-wide count. A helper waking can make
		// the runtime start an OS thread, six allocations of its own, which
		// over allocRuns frames could pass for one a frame. Over a hundred
		// they cannot, and an allocation on every frame still counts.
		if got := testing.AllocsPerRun(workerAllocRuns, frame); got != 0 {
			t.Errorf("%s: a frame at four workers allocated %.1f times, want 0", view, got)
		}

		t.Logf("%s: %d commands, %d replays, %d command bytes a frame",
			view, scene.BandStats().Commands, scene.BandStats().Flushes, scene.BandStats().CommandBytes)
		scene.Close()
	}
}

// workerAllocRuns is how many frames the four-worker allocation test
// averages over.
const workerAllocRuns = 100

// orbitStep and orbitFrames walk the camera once round its two-minute orbit
// in sixty frames.
const (
	orbitStep   = 2 * time.Second
	orbitFrames = 60
)

// TestDrawWorkersCloseStopsCrew holds Close to leaving no goroutine of the
// scene's behind, and the scene to drawing on afterwards.
//
//nolint:paralleltest // counts the process's goroutines.
func TestDrawWorkersCloseStopsCrew(t *testing.T) {
	before := runtime.NumGoroutine()

	scene := workerScene(t, radar.View3D, theme.Night, radar.WithDrawWorkers(4))
	orbitHashes(t, scene, workerSizes[1], 2)
	scene.Close()
	scene.Close()

	if got := goroutinesAfter(before); got > before {
		t.Errorf("%d goroutines after Close, %d before the scene", got, before)
	}

	orbitHashes(t, scene, workerSizes[1], 1)
}

// goroutinesAfter waits up to a second for the process to be back to at
// most want goroutines and returns how many it has. Close returns once each
// helper has run its last line, which can be a moment before the runtime
// stops counting it.
func goroutinesAfter(want int) int {
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	return runtime.NumGoroutine()
}

// TestDrawWorkersOneIsSerial holds one worker, and a count the option
// cannot use, to the serial path: nothing recorded.
func TestDrawWorkersOneIsSerial(t *testing.T) {
	t.Parallel()

	for _, workers := range []int{1, 0, -2, radar.MaxDrawWorkers + 1} {
		scene := workerScene(t, radar.View3D, theme.Night, radar.WithDrawWorkers(workers), radar.WithDrawBands(-1))
		orbitHashes(t, scene, workerSizes[1], 1)

		if stats := scene.BandStats(); stats != (canvas.Stats{}) {
			t.Errorf("WithDrawWorkers(%d) recorded %+v, want nothing", workers, stats)
		}

		scene.Close()
	}
}

// TestDrawWorkersHandOffThe3DFrame holds the perspective views to handing
// their frame to the workers in parts, and the flat ones, which record
// little besides the traffic, to one replay at the end. The bytes are
// TestDrawWorkersMatchSerial's to check; this is that the handoffs it means
// to cover are there.
func TestDrawWorkersHandOffThe3DFrame(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		view radar.View
		want int
	}{
		{view: radar.View3D, want: 4},
		{view: radar.ViewMinimal3D, want: 4},
		{view: radar.ViewScope, want: 0},
		{view: radar.ViewMinimal, want: 0},
	} {
		scene := workerScene(t, testCase.view, theme.Night, radar.WithDrawWorkers(3))
		orbitHashes(t, scene, allocSize, 2)

		// On one processor the scene's recorder has no helper, whatever
		// WithDrawWorkers asked for, and hands nothing off.
		want := testCase.want
		if runtime.GOMAXPROCS(0) == 1 {
			want = 0
		}

		if got := scene.BandStats().Handoffs; got != want {
			t.Errorf("%s: %d handoffs in a frame, want %d", testCase.view, got, want)
		}

		scene.Close()
	}
}

// BenchmarkDrawWorkers draws BenchmarkDraw's flat, 3D and bare 3D cases and
// a busy 3D frame at the stream's size, at one to four workers. ns/op is a
// frame's wall time and cpu-ns/op the CPU every thread spent on it. serial-% is the
// share of the wall time the drawing goroutine spent on its own work rather
// than in a replay; with handoffs the helpers paint during part of it. The
// busy frames orbit, so every frame is drawn from scratch; the panel-sized
// cases hold the camera still, as BenchmarkDraw does.
func BenchmarkDrawWorkers(b *testing.B) {
	for _, testCase := range []struct {
		name string
		set  radar.Settings
		busy bool
	}{
		{name: "altitude/night", set: radar.Settings{Colour: radar.ColourAltitude}},
		{name: "3d", set: radar.Settings{Colour: radar.ColourAltitude, View: radar.View3D}},
		{name: "minimal3d", set: radar.Settings{Colour: radar.ColourAltitude, View: radar.ViewMinimal3D}},
		{name: "busy-3d-2560x1440", busy: true},
	} {
		for workers := 1; workers <= 4; workers++ {
			b.Run(fmt.Sprintf("%s/workers%d", testCase.name, workers), func(b *testing.B) {
				option := radar.WithDrawWorkers(workers)

				var (
					scene *radar.Scene
					canv  *canvas.Canvas
					step  time.Duration
				)

				if testCase.busy {
					scene, step = workerScene(b, radar.View3D, theme.Night, option), time.Second/30
					canv, _ = canvas.New(workerSizes[0].X, workerSizes[0].Y)
				} else {
					scene, canv = benchScene(b, option)
					scene.Apply(testCase.set)
					scene.SetPalette(theme.Night)
				}

				defer scene.Close()

				benchDrawWorkers(b, scene, canv, step)
			})
		}
	}
}

// benchDrawWorkers times scene's frames, each step further on. When the
// camera moves, a whole orbit in two-second steps comes first: the bands'
// scratch grows to the largest fill the orbit shows, and a benchmark that
// started on a cold scene would count that growth as allocations a frame.
func benchDrawWorkers(b *testing.B, scene *radar.Scene, canv *canvas.Canvas, step time.Duration) {
	b.Helper()

	warm := time.Duration(0)
	if step > 0 {
		warm = orbitStep
	}

	elapsed := time.Duration(0)
	for range orbitFrames {
		elapsed += warm
		scene.Draw(canv, elapsed)
	}

	b.ReportAllocs()
	b.ResetTimer()

	start, began := processCPU(), time.Now()

	var replay time.Duration

	for b.Loop() {
		elapsed += step
		scene.Draw(canv, elapsed)
		replay += scene.BandStats().Replay
	}

	wall := time.Since(began)

	b.ReportMetric(float64(processCPU()-start)/float64(b.N), "cpu-ns/op")
	b.ReportMetric(100*float64(wall-replay)/float64(wall), "serial-%")
	b.ReportMetric(float64(scene.BandStats().Commands), "commands")
	b.ReportMetric(float64(scene.BandStats().Flushes), "replays")
	b.ReportMetric(float64(scene.BandStats().Handoffs), "handoffs")
}

// TestDrawWorkersAllocateNothingOverALongOrbit is the guard for what a
// four-worker run on a four-core board showed: one allocation a frame on
// average for the first minutes of a run, each a band growing its fill
// scratch to a size another band had already needed. The bands now grow
// together, to a power of two, and the growth dies out.
//
// The camera goes round three times at three steps of about two seconds to
// warm up, then a fourth time at a step of its own, so every frame of that
// orbit stands at an angle never drawn before. Measured on this scene, the
// three warm-up orbits allocated about 3,400, 6 and 64 times, the last being
// the bands growing together past a power of two, and the fourth none. Averaged over the orbit, as the board's
// benchmark averages, that has to come to less than one allocation a frame,
// which is zero in AllocsPerRun's count. A single allocation in a whole
// orbit can still happen and is allowed: now and then the Go scheduler
// starts a thread for a processor a parked helper has just left, and a new
// thread costs the runtime a small allocation of its own. GOMAXPROCS is
// four, as on the board, and the odd size keeps it quick.
//
//nolint:paralleltest // AllocsPerRun, and it sets GOMAXPROCS.
func TestDrawWorkersAllocateNothingOverALongOrbit(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(4))

	scene := workerScene(t, radar.View3D, theme.Night, radar.WithDrawWorkers(4))
	defer scene.Close()

	canv, err := canvas.New(allocSize.X, allocSize.Y)
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}

	elapsed := time.Duration(0)
	step := orbitStep
	frame := func() {
		elapsed += step
		scene.Draw(canv, elapsed)
	}

	for turn := range 3 {
		step = orbitStep + time.Duration(turn)*70*time.Millisecond
		for range orbitPeriod / step {
			frame()
		}
	}

	step = orbitStep + 210*time.Millisecond

	if got := testing.AllocsPerRun(int(orbitPeriod/step), frame); got != 0 {
		t.Errorf("an orbit at new angles allocated %.1f times a frame, want 0", got)
	}
}

// orbitPeriod is the camera's orbit, two minutes.
const orbitPeriod = 2 * time.Minute
