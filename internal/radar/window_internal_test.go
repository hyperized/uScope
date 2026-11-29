package radar

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/hyperized/uAirwaves/pkg/airplane"
	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/internal/theme"
	"github.com/hyperized/uScope/pkg/canvas"
)

// The aircraft the caption tests place east of boardCorridors' field, in
// nautical miles, and how they fly there.
const (
	windowArrivalNm      = 12.0 // inside the arrival reach
	windowNearArrivalNm  = 8.0
	windowFarArrivalNm   = 21.0 // outside it
	windowDepartureNm    = 5.0  // inside the departure reach
	windowFarDepartureNm = 10.0 // outside it

	windowDescentFpm = -800
	windowClimbFpm   = 1500
	windowApproachKt = 140
	windowTaxiKt     = 15
	windowLowFt      = 3000
	windowHighFt     = 7000 // above the approach strip's ceiling
	windowWestDeg    = 270
	windowNorthDeg   = 0
)

// windowNow is the frame clock of every windowFrame, and when windowPlane's
// aircraft were last heard, so they are live unless a test ages them.
func windowNow() time.Time { return time.Date(2026, time.November, 28, 14, 30, 0, 0, time.UTC) }

// windowPlane is an aircraft nmEast of the field, heading west towards it.
// A descent below 10,000 ft inside 30 nm reads as an arrival and a climb as a
// departure, whatever the heading; level flight across the bearing is
// transit.
func windowPlane(icao, callsign string, nmEast, vertRate float64) airplane.Snapshot {
	lon := boardFieldLon + nmEast/(nmPerDegree*math.Cos(boardFieldLat*math.Pi/halfCircle))

	return airplane.Snapshot{
		ICAO:     icao,
		Callsign: callsign,
		Altitude: windowLowFt,
		Heading:  windowWestDeg,
		Velocity: windowApproachKt,
		VertRate: vertRate,
		Latitude: boardFieldLat, Longitude: lon,
		LastUpdate:      windowNow(),
		PositionHistory: []airplane.PositionEntry{{Latitude: boardFieldLat, Longitude: lon, Altitude: windowLowFt}},
	}
}

// windowFrame is a frame over the field carrying these aircraft.
func windowFrame(planes ...airplane.Snapshot) source.Frame {
	return source.Frame{
		Planes: planes,
		Receiver: source.Receiver{
			Latitude: boardFieldLat, Longitude: boardFieldLon, HasFix: true, Mode: source.FixManual,
		},
		Corridors: boardCorridors(),
		Now:       windowNow(),
	}
}

// windowScene is a scene in the bare 3D view with the overlay on, over a
// source whose frame a test can change between draws.
func windowScene(tb testing.TB, frame source.Frame) (*Scene, *stubSource) {
	tb.Helper()

	src := &stubSource{frame: frame}
	scene := New(layerTestFaces(tb), src, scope.New(scope.WithCurrent(waterProbeRangeNm)))
	scene.Apply(Settings{View: ViewMinimal3D, Window: true, Colour: ColourCorridor, RangeNm: waterProbeRangeNm})

	return scene, src
}

func TestApplyCarriesTheWindow(t *testing.T) {
	t.Parallel()

	scene, _ := windowScene(t, windowFrame())
	if !scene.overlay || !scene.windowShown() {
		t.Fatal("Apply(Window: true) did not put the overlay on the bare 3D view")
	}

	scene.Apply(Settings{View: View3D, Window: true})

	if scene.windowShown() {
		t.Error("the overlay is shown in the full 3D view")
	}

	scene.Apply(Settings{View: ViewMinimal3D})

	if scene.overlay {
		t.Error("Apply with Window false left the overlay on")
	}
}

func TestNewWindowLayoutScalesWithTheHeight(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		width, height int
		wantScale     int
		wantShadow    int
	}{
		{width: 400, height: 300, wantScale: 1, wantShadow: 1},
		{width: 1280, height: 720, wantScale: 2, wantShadow: 1},
		{width: 1920, height: 1080, wantScale: 3, wantShadow: 2},
		{width: 2560, height: 1440, wantScale: 4, wantShadow: 2},
		{width: 3840, height: 2160, wantScale: 6, wantShadow: 3},
	} {
		canv, err := canvas.New(testCase.width, testCase.height)
		if err != nil {
			t.Fatalf("canvas.New: %v", err)
		}

		lay := layout{dst: canv, scope: canv.Bounds()}
		win := newWindowLayout(&lay)
		margin := testCase.width / windowMarginDivisor

		if win.scale != testCase.wantScale || win.shadow != testCase.wantShadow {
			t.Errorf("%dx%d: scale %d shadow %d, want %d and %d", testCase.width, testCase.height,
				win.scale, win.shadow, testCase.wantScale, testCase.wantShadow)
		}

		if win.box != canv.Bounds().Inset(margin) {
			t.Errorf("%dx%d: box %v, want the canvas less %d", testCase.width, testCase.height, win.box, margin)
		}
	}
}

// aged is plane, last heard age before windowNow.
func aged(plane airplane.Snapshot, age time.Duration) airplane.Snapshot {
	plane.LastUpdate = windowNow().Add(-age)

	return plane
}

// TestCaptionCandidate covers each branch of the free pick: the nearest
// arrival at handoverNm or beyond, the farthest one nearer in, both first over
// the arrivals on the approach and then over the rest, a departure, and
// nothing, with each eligibility rule ruling a plane out on its own.
func TestCaptionCandidate(t *testing.T) {
	t.Parallel()

	at14 := approachPlane("484AB1", "KLM1452", 14, windowLowFt)
	at11 := approachPlane("484AB2", "TRA6721", 11, windowLowFt)
	at8 := approachPlane("484AB3", "KLM88", 8, windowLowFt)
	at7 := approachPlane("484AB4", "KLM40E", 7, windowLowFt)
	at5 := approachPlane("484AB5", "KLM1782", 5, windowLowFt)
	farArrival := approachPlane("484AB6", "KLM89", windowFarArrivalNm, windowLowFt)
	low := approachPlane("484AB7", "KLM90", 12, arrivalFloorFt-1)
	floor := approachPlane("484AB8", "KLM91", 12, arrivalFloorFt)
	noHeight := approachPlane("484AB9", "KLM92", 12, 0)
	departure := windowPlane("484AC4", "EZY12", windowDepartureNm, windowClimbFpm)
	farDeparture := windowPlane("484AC5", "EZY13", windowFarDepartureNm, windowClimbFpm)
	transit := windowPlane("484AC6", "DLH4", windowDepartureNm, 0)
	transit.Heading = windowNorthDeg
	nowhere := windowPlane("484AC7", "DLH5", windowDepartureNm, windowClimbFpm)
	nowhere.Latitude, nowhere.Longitude = 0, 0

	checkCandidates(t, []candidateCase{
		{name: "nothing near", planes: []airplane.Snapshot{farArrival, farDeparture, transit, nowhere}},
		{
			name:     "the nearest at the hand-over distance or beyond, over nearer ones",
			planes:   []airplane.Snapshot{at14, at5, at8, at11},
			wantICAO: at11.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "the farthest nearer in when none is beyond it",
			planes:   []airplane.Snapshot{at7, at5, at8},
			wantICAO: at8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival beats a nearer departure",
			planes:   []airplane.Snapshot{departure, at7},
			wantICAO: at7.ICAO, wantClass: source.TrackInbound,
		},
		{
			name: "a departure when no arrival is eligible",
			planes: []airplane.Snapshot{
				farArrival, at5, low, aged(at14, captionFreshFor+time.Millisecond), departure,
			},
			wantICAO: departure.ICAO, wantClass: source.TrackOutbound,
		},
		{
			name:     "a stale arrival is passed over",
			planes:   []airplane.Snapshot{aged(at11, captionFreshFor+time.Millisecond), at8},
			wantICAO: at8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival heard just within the freshness limit",
			planes:   []airplane.Snapshot{aged(at11, captionFreshFor), at8},
			wantICAO: at11.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival below the floor is passed over",
			planes:   []airplane.Snapshot{low, at8},
			wantICAO: at8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival on the floor counts",
			planes:   []airplane.Snapshot{floor, at8},
			wantICAO: floor.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an unknown height does not rule an arrival out",
			planes:   []airplane.Snapshot{noHeight},
			wantICAO: noHeight.ICAO, wantClass: source.TrackInbound,
		},
		{name: "a stale departure", planes: []airplane.Snapshot{aged(departure, captionFreshFor+time.Millisecond)}},
	})
}

// candidateCase is one frame for captionCandidate and the pick it should make.
type candidateCase struct {
	name      string
	planes    []airplane.Snapshot
	wantICAO  string
	wantClass source.TrackClass
}

// checkCandidates runs each case through captionCandidate on its own scene.
func checkCandidates(t *testing.T, cases []candidateCase) {
	t.Helper()

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			frame := windowFrame(testCase.planes...)
			scene, _ := windowScene(t, frame)

			pick := scene.captionCandidate(frame)
			if pick.found != (testCase.wantICAO != "") || pick.plane.ICAO != testCase.wantICAO ||
				pick.class != testCase.wantClass {
				t.Errorf("captionCandidate() = %q, %v, %v; want %q, %v", pick.plane.ICAO, pick.class, pick.found,
					testCase.wantICAO, testCase.wantClass)
			}
		})
	}
}

// TestCaptionCandidatePrefersTheApproach covers the free pick's second
// order: arrivals known to be at or under the approach strip's ceiling go
// before the ones higher up or of unknown height, at any distance, and the
// rest are sorted the same way when there is none on the approach.
func TestCaptionCandidatePrefersTheApproach(t *testing.T) {
	t.Parallel()

	at11 := approachPlane("484AB2", "TRA6721", 11, windowLowFt)
	at8 := approachPlane("484AB3", "KLM88", 8, windowLowFt)
	noHeight := approachPlane("484AB9", "KLM92", 12, 0)
	departure := windowPlane("484AC4", "EZY12", windowDepartureNm, windowClimbFpm)
	ceiling := approachPlane("484ABA", "VLG2SM", 12, approachCeilingFt)
	high12 := approachPlane("484ABB", "VLG2SN", 12, windowHighFt)
	high8 := approachPlane("484ABC", "VLG2SP", 8, windowHighFt)
	high7 := approachPlane("484ABD", "VLG2SQ", 7, windowHighFt)
	high14 := approachPlane("484ABE", "VLG2SR", 14, windowHighFt)

	checkCandidates(t, []candidateCase{
		{
			name:     "an arrival on the approach beats a higher one farther out",
			planes:   []airplane.Snapshot{high12, at11},
			wantICAO: at11.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival on the approach nearer in beats a higher one at the hand-over distance",
			planes:   []airplane.Snapshot{high12, at8},
			wantICAO: at8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival of known height beats one of unknown height",
			planes:   []airplane.Snapshot{noHeight, at8},
			wantICAO: at8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "an arrival at the ceiling counts as on the approach",
			planes:   []airplane.Snapshot{high12, ceiling},
			wantICAO: ceiling.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "with none on the approach, the nearest higher one at the hand-over distance",
			planes:   []airplane.Snapshot{high14, high8, high12},
			wantICAO: high12.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "with none on the approach, the farthest higher one nearer in",
			planes:   []airplane.Snapshot{high7, high8},
			wantICAO: high8.ICAO, wantClass: source.TrackInbound,
		},
		{
			name:     "a high arrival beats a departure",
			planes:   []airplane.Snapshot{departure, high7},
			wantICAO: high7.ICAO, wantClass: source.TrackInbound,
		},
	})
}

// TestCaptionFades walks one caption through its life: up whole on the first
// frame, let go at once when its aircraft goes stale, faded out over
// captionFade, then replaced by the next aircraft, which fades in.
func TestCaptionFades(t *testing.T) {
	t.Parallel()

	first := windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)
	second := windowPlane("484AC2", "TRA6721", windowNearArrivalNm, windowDescentFpm)
	scene, src := windowScene(t, windowFrame(first))

	step := func(at time.Duration) {
		scene.followCaption(src.frame, at)
	}

	step(0)
	checkCaption(t, scene, "first frame", first.ICAO, 0, 1)

	src.frame = windowFrame(aged(first, captionFreshFor+time.Second), second)

	step(time.Second)
	checkCaption(t, scene, "stale", first.ICAO, time.Second, 1)

	if !scene.caption.leaving {
		t.Fatal("the caption stayed on an aircraft not heard for longer than captionFreshFor")
	}

	step(time.Second + captionFade/2)
	checkCaption(t, scene, "half faded", first.ICAO, time.Second+captionFade/2, 0.5)

	step(time.Second + captionFade)
	checkCaption(t, scene, "the next one", second.ICAO, time.Second+captionFade, 0)

	step(time.Second + captionFade*3/2)
	checkCaption(t, scene, "the next one half up", second.ICAO, time.Second+captionFade*3/2, 0.5)
}

// TestCaptionLetsGo covers the other ways a caption ends: its aircraft
// leaving the frame, a departure giving way to an arrival or going stale, a
// fade out that starts before the fade in has finished, and a render clock
// that runs backwards.
func TestCaptionLetsGo(t *testing.T) {
	t.Parallel()

	arrival := windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)
	departure := windowPlane("484AC4", "EZY12", windowDepartureNm, windowClimbFpm)

	t.Run("the aircraft leaves the frame", func(t *testing.T) {
		t.Parallel()

		scene, src := windowScene(t, windowFrame(arrival))
		scene.followCaption(src.frame, 0)

		src.frame = windowFrame()
		scene.followCaption(src.frame, time.Second)
		checkCaption(t, scene, "gone", arrival.ICAO, time.Second, 1)

		if !scene.caption.leaving {
			t.Error("the caption is not leaving after its aircraft left the frame")
		}

		scene.followCaption(src.frame, 2*time.Second)

		if scene.caption.icao != "" {
			t.Errorf("caption still on %q after the fade", scene.caption.icao)
		}
	})

	for _, testCase := range []struct {
		name   string
		planes []airplane.Snapshot
		want   bool
	}{
		{name: "a departure gives way to an arrival", planes: []airplane.Snapshot{departure, arrival}, want: true},
		{
			name:   "a departure goes stale",
			planes: []airplane.Snapshot{aged(departure, captionFreshFor+time.Millisecond)}, want: true,
		},
		{name: "a departure still climbing out", planes: []airplane.Snapshot{departure}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scene, src := windowScene(t, windowFrame(departure))
			scene.followCaption(src.frame, 0)

			src.frame = windowFrame(testCase.planes...)
			scene.followCaption(src.frame, time.Second)

			if scene.caption.icao != departure.ICAO || scene.caption.leaving != testCase.want {
				t.Errorf("caption on %q leaving %v, want %q leaving %v", scene.caption.icao, scene.caption.leaving,
					departure.ICAO, testCase.want)
			}
		})
	}

	t.Run("going away during the fade in", func(t *testing.T) {
		t.Parallel()

		scene, src := windowScene(t, windowFrame())
		scene.followCaption(src.frame, 0)

		src.frame = windowFrame(arrival)
		scene.followCaption(src.frame, time.Second)

		src.frame = windowFrame()
		scene.followCaption(src.frame, time.Second+captionFade/4)
		checkCaption(t, scene, "leaving a quarter up", arrival.ICAO, time.Second+captionFade/4, 0.25)
	})

	t.Run("a clock that runs backwards", func(t *testing.T) {
		t.Parallel()

		scene, src := windowScene(t, windowFrame(arrival))
		scene.followCaption(src.frame, time.Minute)
		scene.followCaption(src.frame, time.Second)
		checkCaption(t, scene, "rewound", arrival.ICAO, time.Second, 1)
	})
}

// captionQueue is four arrivals on a three-degree path at 14, 11, 8 and 4 NM,
// listed farthest first so the pick cannot lean on the frame's order.
func captionQueue() []airplane.Snapshot {
	return []airplane.Snapshot{
		approachPlane(captionFarICAO, "KLC42U", 14, 14*glideFtPerNm),
		approachPlane(captionFirstICAO, "KLM88U", 11, 11*glideFtPerNm),
		approachPlane(captionNextICAO, "KLM40E", 8, 8*glideFtPerNm),
		approachPlane("484AE3", "KLM1782", 4, 4*glideFtPerNm),
	}
}

// The addresses in captionQueue the tests follow.
const (
	captionFirstICAO = "484AE1"
	captionNextICAO  = "484AE2"
	captionFarICAO   = "484AE4"
)

// moved is plane placed nm east of the field on the glide path.
func moved(plane airplane.Snapshot, nm float64) airplane.Snapshot {
	there := approachPlane(plane.ICAO, plane.Callsign, nm, nm*glideFtPerNm)
	plane.Longitude, plane.Altitude = there.Longitude, there.Altitude

	return plane
}

// TestCaptionHandsOverEarly checks the caption takes the arrival with a few
// minutes left to fly rather than the one about to land, keeps it while a
// nearer one goes in ahead, and hands over once it is inside arrivalInsideNm.
func TestCaptionHandsOverEarly(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		planes   []airplane.Snapshot
		wantNext string
	}{
		{name: "to the next at the hand-over distance or beyond", planes: captionQueue(), wantNext: captionFarICAO},
		{name: "to the farthest nearer in when none is beyond", planes: captionQueue()[1:], wantNext: captionNextICAO},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			planes := testCase.planes
			scene, src := windowScene(t, windowFrame(planes...))
			scene.followCaption(src.frame, 0)
			checkCaption(t, scene, "first frame", captionFirstICAO, 0, 1)

			held := slices.IndexFunc(planes, func(plane airplane.Snapshot) bool {
				return plane.ICAO == captionFirstICAO
			})
			planes[held] = moved(planes[held], 7)
			src.frame = windowFrame(planes...)
			scene.followCaption(src.frame, time.Minute)
			checkCaption(t, scene, "nearer in", captionFirstICAO, time.Minute, 1)

			planes[held] = moved(planes[held], arrivalInsideNm)
			src.frame = windowFrame(planes...)
			scene.followCaption(src.frame, 2*time.Minute)

			if !scene.caption.leaving {
				t.Fatal("the caption stayed on an arrival inside arrivalInsideNm")
			}

			scene.followCaption(src.frame, 2*time.Minute+captionFade)
			checkCaption(t, scene, "after the fade", testCase.wantNext, 2*time.Minute+captionFade, 0)
		})
	}
}

// TestCaptionKeepsItsArrival checks each reason a held arrival gives up the
// caption, and what does not move it.
func TestCaptionKeepsItsArrival(t *testing.T) {
	t.Parallel()

	held := approachPlane("484AF1", "KLM88U", 11, windowLowFt)
	level := held
	level.VertRate, level.Heading = 0, windowNorthDeg
	goAround := held
	goAround.VertRate = windowClimbFpm
	lost := held
	lost.Latitude, lost.Longitude = 0, 0
	low := held
	low.Altitude = arrivalFloorFt - 1
	noHeight := held
	noHeight.Altitude = 0
	climbing := held
	climbing.Altitude = windowHighFt
	onFloor := held
	onFloor.Altitude = arrivalFloorFt
	inside := approachPlane(held.ICAO, held.Callsign, arrivalInsideNm-0.1, windowLowFt)
	beyond := approachPlane(held.ICAO, held.Callsign, arrivalReachNm+0.1, windowLowFt)

	for _, testCase := range []struct {
		name     string
		planes   []airplane.Snapshot
		wantKept bool
	}{
		{
			name:     "another much nearer",
			planes:   []airplane.Snapshot{held, approachPlane("484AF2", "KLM40E", 7, windowLowFt)},
			wantKept: true,
		},
		{name: "a level leg across the field", planes: []airplane.Snapshot{level}, wantKept: true},
		{name: "its height unknown", planes: []airplane.Snapshot{noHeight}, wantKept: true},
		{name: "above the strip's ceiling", planes: []airplane.Snapshot{climbing}, wantKept: true},
		{name: "on the floor", planes: []airplane.Snapshot{onFloor}, wantKept: true},
		{
			name:     "level at 2,000 ft at 9 NM, before the glide path",
			planes:   []airplane.Snapshot{approachPlane(held.ICAO, held.Callsign, 9, 2000)},
			wantKept: true,
		},
		{name: "heard just within the limit", planes: []airplane.Snapshot{aged(held, captionFreshFor)}, wantKept: true},
		{name: "inside the inner distance", planes: []airplane.Snapshot{inside}},
		{name: "below the floor", planes: []airplane.Snapshot{low}},
		{name: "stale", planes: []airplane.Snapshot{aged(held, captionFreshFor+time.Millisecond)}},
		{name: "gone from the frame"},
		{name: "a go-around", planes: []airplane.Snapshot{goAround}},
		{name: "beyond reach", planes: []airplane.Snapshot{beyond}},
		{name: "its position lost", planes: []airplane.Snapshot{lost}},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scene, src := windowScene(t, windowFrame(held))
			scene.followCaption(src.frame, 0)

			src.frame = windowFrame(testCase.planes...)
			scene.followCaption(src.frame, time.Second)

			if kept := scene.caption.icao == held.ICAO && !scene.caption.leaving; kept != testCase.wantKept {
				t.Errorf("kept %v, want %v", kept, testCase.wantKept)
			}
		})
	}
}

// TestLandedIsNotAnArrival checks that an aircraft rolling slowly at the
// field is not plotted on the strip, and that an unknown ground speed or a
// slow aircraft further out is not taken for one on the ground. The caption
// never looks this close in, since landedReachNm is inside arrivalInsideNm.
func TestLandedIsNotAnArrival(t *testing.T) {
	t.Parallel()

	taxiing := approachPlane("484AF3", "KLM1782", 0.4, 0)
	taxiing.Altitude, taxiing.Velocity = 25, windowTaxiKt
	unknown := taxiing
	unknown.ICAO, unknown.Velocity = "484AF4", -1
	slowFar := approachPlane("484AF5", "PHABC", landedReachNm+1, 1500)
	slowFar.Velocity = windowTaxiKt

	for _, testCase := range []struct {
		name        string
		plane       airplane.Snapshot
		wantPlotted bool
	}{
		{name: "taxiing in", plane: taxiing},
		{name: "no ground speed yet", plane: unknown, wantPlotted: true},
		{name: "slow, outside the field", plane: slowFar, wantPlotted: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			frame := windowFrame(testCase.plane)
			scene := approachScene(t, frame, false)
			lay := approachLay(t, approachTestWidth, approachTestHeight)
			strip, _ := scene.newApproachLayout(&lay)

			_, plotted := scene.approachDotFor(&testCase.plane, frame.Corridors, &strip)
			if plotted != testCase.wantPlotted {
				t.Errorf("plotted %v, want %v", plotted, testCase.wantPlotted)
			}
		})
	}
}

// checkCaption fails unless the caption is on icao at the given alpha.
func checkCaption(t *testing.T, scene *Scene, step, icao string, moment time.Duration, alpha float64) {
	t.Helper()

	const tolerance = 1e-9

	if scene.caption.icao != icao {
		t.Fatalf("%s: caption on %q, want %q", step, scene.caption.icao, icao)
	}

	if got := scene.caption.alpha(moment); math.Abs(got-alpha) > tolerance {
		t.Errorf("%s: alpha %v, want %v", step, got, alpha)
	}
}

func TestCaptionDescribe(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name, icao, callsign string
		altitudeFt           float64
		wantName, wantNumber string
		wantCallsign         string
		wantFeet             float64
	}{
		{
			name: "a known operator", icao: lightICAO, callsign: "KLM1452 ", altitudeFt: 2100,
			wantName: sampleICAO, wantNumber: "1452", wantCallsign: "KLM1452", wantFeet: 2100,
		},
		{
			name: "an unknown prefix", icao: lightICAO, callsign: windowUnknownCallsign,
			wantName: windowUnknownCallsign, wantCallsign: windowUnknownCallsign,
		},
		{
			name: "a bare designator", icao: lightICAO, callsign: sampleICAO,
			wantName: sampleICAO, wantCallsign: sampleICAO,
		},
		{name: "no callsign", icao: lightICAO, wantName: lightICAO, wantCallsign: lightICAO},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			plane := windowPlane(testCase.icao, testCase.callsign, windowDepartureNm, 0)
			plane.Altitude = testCase.altitudeFt

			var held caption

			held.describe(plane, boardCorridors().Field)

			if held.callsign != testCase.wantCallsign {
				t.Errorf("describe() callsign = %q, want %q", held.callsign, testCase.wantCallsign)
			}

			if held.name != testCase.wantName || held.number != testCase.wantNumber {
				t.Errorf("describe() = %q %q, want %q %q",
					held.name, held.number, testCase.wantName, testCase.wantNumber)
			}

			if held.altitudeFt != testCase.wantFeet {
				t.Errorf("describe() altitude = %v ft, want %v", held.altitudeFt, testCase.wantFeet)
			}

			if math.Abs(held.nm-windowDepartureNm) > 1e-6 {
				t.Errorf("describe() distance = %v NM, want %v", held.nm, windowDepartureNm)
			}
		})
	}
}

func TestCaptionFigures(t *testing.T) {
	t.Parallel()

	scene, _ := windowScene(t, windowFrame())

	for _, testCase := range []struct {
		name string
		got  func() []byte
		want string
	}{
		{name: "feet down to the nearest fifty", got: func() []byte { return scene.feetFigure(2424) }, want: "2,400"},
		{name: "feet up to the nearest fifty", got: func() []byte { return scene.feetFigure(675) }, want: "700"},
		{name: "tenths close in", got: func() []byte { return scene.nmFigure(4.24) }, want: "4.2"},
		{name: "whole miles further out", got: func() []byte { return scene.nmFigure(13.4) }, want: "13"},
	} {
		if got := string(testCase.got()); got != testCase.want {
			t.Errorf("%s: %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

// TestCaptionHeight checks the caption's height is the altitude in feet,
// and that a zero or negative altitude gives none.
func TestCaptionHeight(t *testing.T) {
	t.Parallel()

	var scene Scene

	for _, testCase := range []struct {
		altitudeFt float64
		known      bool
	}{
		{altitudeFt: 2400, known: true},
		{altitudeFt: 0},
		{altitudeFt: -100},
	} {
		got, known := scene.captionHeight(testCase.altitudeFt)
		if known != testCase.known || (known && got != testCase.altitudeFt) {
			t.Errorf("captionHeight(%v) = %v, %v, want the same feet, %v",
				testCase.altitudeFt, got, known, testCase.known)
		}
	}
}

func TestWindowPenWithNoFace(t *testing.T) {
	t.Parallel()

	pen := windowPen{scale: 2}
	if got := pen.height(); got != 0 {
		t.Errorf("height() with no face = %d, want 0", got)
	}
}

// TestDrawWindowWithNoField checks that a frame with no corridor airfield
// gets the clock and nothing else, and that it drops any caption held from an
// earlier frame.
func TestDrawWindowWithNoField(t *testing.T) {
	t.Parallel()

	const width, height = 1920, 1080

	scene, src := windowScene(t, windowFrame(windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)))
	canv := boardCanvas(t, width, height)
	scene.Draw(canv, 0)

	if scene.caption.icao == "" {
		t.Fatal("no caption with an arrival in reach")
	}

	src.frame.Corridors = source.Corridors{}

	canv.Clear(theme.Night.Field)

	lay := scene.newLayout(canv)
	lay.scope = canv.Bounds()
	scene.drawWindow(&lay, src.frame, time.Second)

	if scene.caption.icao != "" {
		t.Errorf("caption still on %q with no field", scene.caption.icao)
	}

	bottom := image.Rect(0, height/2, width, height)
	if got := inkIn(canv, bottom, theme.Night.Ink) + inkIn(canv, bottom, theme.Night.Data); got != 0 {
		t.Errorf("%d pixels of caption or count with no field", got)
	}

	if got := inkIn(canv, image.Rect(width/2, 0, width, height/4), theme.Night.Ink); got == 0 {
		t.Error("no clock with no field")
	}
}

// TestCaptionLeavesTheCountsRoom checks that the count stays on the frame
// whatever the caption says, a real operator's long name and a callsign too
// long to fit in any form alike.
func TestCaptionLeavesTheCountsRoom(t *testing.T) {
	t.Parallel()

	const width, height = 1920, 1080

	short := windowPlane("484AC4", "EZY12", windowDepartureNm, windowClimbFpm)
	named := short
	named.Callsign = windowLongCallsign
	long := short
	long.Callsign = "QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"

	for _, testCase := range []struct {
		name  string
		plane airplane.Snapshot
	}{
		{name: "room for both", plane: short},
		{name: "a long operator name", plane: named},
		{name: "too long in any form", plane: long},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			scene, _ := windowScene(t, windowFrame(testCase.plane))
			canv := boardCanvas(t, width, height)
			scene.Draw(canv, 0)

			// The arrivals' column is the only thing in the data colour on
			// the right of the bottom band: the caption is a departure.
			if inkIn(canv, image.Rect(width*2/3, height*3/4, width, height), theme.Night.Data) == 0 {
				t.Error("no count beside the caption")
			}
		})
	}
}

// windowUnknownCallsign has a prefix pkg/airlines does not know.
const windowUnknownCallsign = "ZZZ99"

// windowLongCallsign is a real operator whose name makes the caption's
// full form too long to sit beside the count at 1080 rows.
const windowLongCallsign = "SWR52CL"

// TestCaptionFit checks the caption's forms are tried longest first and the
// first that fits is kept: the full form, the callsign in place of the name,
// then the height without the distance, which is kept even when nothing fits.
func TestCaptionFit(t *testing.T) {
	t.Parallel()

	plane := windowPlane(lightICAO, windowLongCallsign, windowArrivalNm, windowDescentFpm)
	scene, _ := windowScene(t, windowFrame(plane))
	canv := boardCanvas(t, 1920, 1080)
	scene.Draw(canv, 0)

	if scene.caption.name != "Swiss International Air Lines" || scene.caption.callsign != windowLongCallsign {
		t.Fatalf("caption on %q %q, want the operator and the callsign", scene.caption.name, scene.caption.callsign)
	}

	lay := scene.newLayout(canv)
	lay.scope = canv.Bounds()
	win := newWindowLayout(&lay)
	line := scene.windowPen(&lay, &win, scene.faces.BodyBold, 0)
	line.x = win.box.Min.X

	widths := [3]int{}
	for form := formFull; form <= formNoDistance; form++ {
		widths[form] = scene.captionLine(&line, 1, form, false)
	}

	if widths[formFull] <= widths[formCallsign] || widths[formCallsign] <= widths[formNoDistance] {
		t.Fatalf("forms end at %v, want each shorter than the one before", widths)
	}

	for _, testCase := range []struct {
		name string
		room int
		want captionForm
	}{
		{name: "room for the full form", room: widths[formFull], want: formFull},
		{name: "a pixel short of it", room: widths[formFull] - 1, want: formCallsign},
		{name: "room for the callsign", room: widths[formCallsign], want: formCallsign},
		{name: "a pixel short of that", room: widths[formCallsign] - 1, want: formNoDistance},
		{name: "no room at all", room: 0, want: formNoDistance},
	} {
		if got := scene.captionFit(&line, testCase.room); got != testCase.want {
			t.Errorf("%s: form %d, want %d", testCase.name, got, testCase.want)
		}
	}

	if line.x != win.box.Min.X || !line.skip {
		t.Errorf("captionFit moved the pen to %d or set skip %v", line.x, line.skip)
	}
}

// TestCaptionRing checks the ring around the captioned aircraft: drawn in
// the accent ink centred on the model while the caption is up, blended while
// it fades, and absent with no caption, no 3D view to draw through, or no
// position to put it at.
//
//nolint:varnamelen // x, y is the pixel-addressing idiom used throughout uScope.
func TestCaptionRing(t *testing.T) {
	t.Parallel()

	const width, height = 1920, 1080

	plane := windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)
	scene, _ := windowScene(t, windowFrame(plane))
	canv := boardCanvas(t, width, height)
	scene.Draw(canv, 0)

	shot := scene.captionView
	if !shot.ok {
		t.Fatal("the 3D view kept nothing to ring through")
	}

	x, y, ok := shot.view.project(plane.Latitude, plane.Longitude, plane.Altitude)
	if !ok {
		t.Fatal("the arrival is not on the picture")
	}

	radius := int(shot.view.cam.modelSpan * captionRingShare)
	reach := radius + captionRingWeight*max(shot.view.weight, 1)
	around := image.Rect(x-reach-2, y-reach-2, x+reach+3, y+reach+3)

	if got := inkIn(canv, around, theme.Night.Accent); got < radius {
		t.Errorf("%d accent pixels around the arrival, want a ring of radius %d", got, radius)
	}

	if got := inkIn(canv, canv.Bounds(), theme.Night.Accent) - inkIn(canv, around, theme.Night.Accent); got != 0 {
		t.Errorf("%d accent pixels away from the arrival", got)
	}

	for _, testCase := range []struct {
		name   string
		change func(held *caption, view *captionView)
		want   bool
	}{
		{name: "held", change: func(*caption, *captionView) {}, want: true},
		{name: "no caption", change: func(held *caption, _ *captionView) { held.icao = "" }},
		{name: "no view", change: func(_ *caption, view *captionView) { view.ok = false }},
		{name: "no position", change: func(held *caption, _ *captionView) { held.latitude, held.longitude = 0, 0 }},
		{name: "faded out", change: func(held *caption, _ *captionView) { held.shownAt = time.Hour }},
	} {
		clean := boardCanvas(t, width, height)
		held, view := scene.caption, shot
		view.dst = clean

		testCase.change(&held, &view)

		probe := &Scene{caption: held, captionView: view, pal: scene.pal}
		probe.drawCaptionRing(0)

		if got := inkIn(clean, around, theme.Night.Field) < around.Dx()*around.Dy(); got != testCase.want {
			t.Errorf("%s: ring drawn %v, want %v", testCase.name, got, testCase.want)
		}
	}
}

// TestCaptionRingFades checks the ring follows the caption's alpha: at half
// way up it is drawn, but blended, so no pixel is the full accent ink.
func TestCaptionRingFades(t *testing.T) {
	t.Parallel()

	plane := windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)
	scene, _ := windowScene(t, windowFrame(plane))
	canv := boardCanvas(t, 1920, 1080)
	scene.Draw(canv, 0)

	clean := boardCanvas(t, 1920, 1080)
	scene.captionView.dst = clean
	scene.caption.shownAt = 0
	scene.drawCaptionRing(captionFade / 2)

	if got := inkIn(clean, clean.Bounds(), theme.Night.Accent); got != 0 {
		t.Errorf("%d pixels of full accent half way through the fade", got)
	}

	if got := inkIn(clean, clean.Bounds(), theme.Night.Field); got == 1920*1080 {
		t.Error("no ring half way through the fade")
	}
}

// TestCaptionRingClipped checks a ring on an aircraft at the edge of the
// picture is cut off by the 3D view's window rather than drawn past it.
//
//nolint:varnamelen // x, y is the pixel-addressing idiom used throughout uScope.
func TestCaptionRingClipped(t *testing.T) {
	t.Parallel()

	plane := windowPlane(lightICAO, "KLM1452", windowArrivalNm, windowDescentFpm)
	scene, _ := windowScene(t, windowFrame(plane))
	canv := boardCanvas(t, 1920, 1080)
	scene.Draw(canv, 0)

	x, y, _ := scene.captionView.view.project(plane.Latitude, plane.Longitude, plane.Altitude)

	whole := boardCanvas(t, 1920, 1080)

	window, ok := whole.Sub(image.Rect(0, 0, x, 1080))
	if !ok {
		t.Fatal("no room left of the arrival")
	}

	scene.captionView.dst = window
	scene.drawCaptionRing(time.Hour)

	if got := inkIn(whole, image.Rect(x, 0, 1920, 1080), theme.Night.Accent); got != 0 {
		t.Errorf("%d ring pixels past the window's edge", got)
	}

	if got := inkIn(whole, image.Rect(0, y-30, x, y+30), theme.Night.Accent); got == 0 {
		t.Error("no ring inside the window")
	}
}

// BenchmarkDrawOverlay prices everything the window overlay and the approach
// strip draw on one frame, with twelve arrivals at 1440p.
func BenchmarkDrawOverlay(b *testing.B) {
	frame := windowFrame(approachQueue(approachBenchPlanes)...)
	scene := approachScene(b, frame, true)
	lay := approachLay(b, approachBenchWidth, approachBenchHeight)

	b.ReportAllocs()

	for b.Loop() {
		scene.drawWindow(&lay, frame, 0)
		scene.drawApproach(&lay, frame)
	}
}

// inkRows is the first and last row in box holding a pixel of exactly col,
// and -1 for both when there is none.
func inkRows(canv *canvas.Canvas, box image.Rectangle, col color.RGBA) (int, int) {
	top, bottom := -1, -1

	for pixelY := box.Min.Y; pixelY < box.Max.Y; pixelY++ {
		for pixelX := box.Min.X; pixelX < box.Max.X; pixelX++ {
			if canv.Image().RGBAAt(pixelX, pixelY) == col {
				bottom = pixelY

				if top < 0 {
					top = pixelY
				}

				break
			}
		}
	}

	return top, bottom
}

// TestHeaderLinesUp draws the overlay and the strip in each combination and
// reads the alignments off the pixels: the tops of the time's figures and of
// the strip's heading on one line, a scale of the small face's empty rows
// below the margin, and in the band the line under the clock standing on the
// distance labels' baseline.
func TestHeaderLinesUp(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name          string
		width, height int
		window, strip bool
		wantTop       int
	}{
		{name: "1080p band", width: 1920, height: 1080, window: true, strip: true, wantTop: 82},
		{name: "1440p band", width: 2560, height: 1440, window: true, strip: true, wantTop: 110},
		{name: "4 to 3 band", width: 1600, height: 1200, window: true, strip: true, wantTop: 70},
		{name: "clock alone", width: 1920, height: 1080, window: true, wantTop: 82},
		{name: "strip alone", width: 1920, height: 1080, strip: true, wantTop: 82},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			frame := windowFrame()
			scene := approachScene(t, frame, testCase.window)
			scene.approach = testCase.strip
			lay := approachLay(t, testCase.width, testCase.height)

			scene.drawWindow(&lay, frame, 0)
			scene.drawApproach(&lay, frame)

			win := newWindowLayout(&lay)
			if testCase.strip {
				heading := image.Rect(win.box.Min.X, 0, win.box.Min.X+testCase.width/8, testCase.height/8)
				if top, _ := inkRows(lay.dst, heading, scene.pal.Muted); top != testCase.wantTop {
					t.Errorf("heading's top at %d, want %d", top, testCase.wantTop)
				}
			}

			if !testCase.window {
				return
			}

			clock := image.Rect(win.box.Max.X-testCase.width/windowClockShare, 0, win.box.Max.X, testCase.height/8)
			if top, _ := inkRows(lay.dst, clock, scene.pal.Ink); top != testCase.wantTop {
				t.Errorf("time's top at %d, want %d", top, testCase.wantTop)
			}

			if testCase.strip {
				checkBandBaseline(t, scene, &lay)
			}
		})
	}
}

// checkBandBaseline compares the last inked row of the line under the clock
// with that of the distance labels under the plot.
func checkBandBaseline(t *testing.T, scene *Scene, lay *layout) {
	t.Helper()

	strip, _ := scene.newApproachLayout(lay)
	labels := image.Rect(strip.plot.Min.X, strip.axisY(), strip.plot.Max.X, strip.wash.Max.Y)
	under := image.Rect(strip.panel.Max.X, strip.axisY(), strip.wash.Max.X, strip.wash.Max.Y)

	_, labelBase := inkRows(lay.dst, labels, scene.pal.Muted)
	_, underBase := inkRows(lay.dst, under, scene.pal.Ink)

	if labelBase < 0 || labelBase != underBase {
		t.Errorf("the line under the clock ends on row %d, the distance labels on %d", underBase, labelBase)
	}
}

// washBounds is the smallest rectangle in box holding every pixel that is
// not the background col.
func washBounds(canv *canvas.Canvas, box image.Rectangle, col color.RGBA) image.Rectangle {
	found := image.Rectangle{}

	for pixelY := box.Min.Y; pixelY < box.Max.Y; pixelY++ {
		for pixelX := box.Min.X; pixelX < box.Max.X; pixelX++ {
			if canv.Image().RGBAAt(pixelX, pixelY) != col {
				found = found.Union(image.Rect(pixelX, pixelY, pixelX+1, pixelY+1))
			}
		}
	}

	return found
}

// TestBottomWashes checks the backings under the caption and the count as
// numbers at 1080p: each is the box its type fills, padded by six glyph
// pixels to the sides and four over and under, with the type's ink inside
// that padding and the text itself on the margins.
func TestBottomWashes(t *testing.T) {
	t.Parallel()

	frame := windowFrame(windowPlane("484AC1", "KLM1452", windowNearArrivalNm, windowDescentFpm))
	frame.Ghosts = []source.Trail{{ICAO: "484AC9", Class: source.TrackInbound, LostAt: frame.Now.Add(-time.Minute)}}

	scene, _ := windowScene(t, frame)
	scene.SetPalette(theme.VectorNight)

	lay := approachLay(t, approachTestWidth, approachTestHeight)
	black := color.RGBA{A: 0xff}
	lay.dst.Clear(black)
	scene.drawWindow(&lay, frame, 0)

	win := newWindowLayout(&lay)
	half := approachTestWidth / 2
	lower := image.Rect(0, approachTestHeight/2, half, approachTestHeight)

	line := scene.windowPen(&lay, &win, scene.faces.BodyBold, 0)
	line.x, line.y = win.box.Min.X, win.box.Max.Y-line.height()
	heading := scene.windowPen(&lay, &win, scene.faces.Small, windowTracking)
	text := image.Rect(win.box.Min.X, line.y-win.scale*windowLineGap-heading.height(),
		scene.captionLine(&line, 1, formFull, false), win.box.Max.Y)

	tally := scene.movementTally(&win, frame)
	figure := scene.windowPen(&lay, &win, scene.faces.Large, 0)
	count := image.Rect(tally.left, win.box.Max.Y-heading.height()-win.scale*windowLineGap-figure.height(),
		win.box.Max.X, win.box.Max.Y)

	for _, testCase := range []struct {
		name string
		area image.Rectangle
		text image.Rectangle
		ink  color.RGBA
	}{
		{name: "caption", area: lower, text: text, ink: scene.pal.Ink},
		{name: "count", area: lower.Add(image.Pt(half, 0)), text: count, ink: scene.classColour(source.TrackInbound)},
	} {
		want := image.Rect(testCase.text.Min.X-18, testCase.text.Min.Y-12, testCase.text.Max.X+18,
			testCase.text.Max.Y+12)
		if got := washBounds(lay.dst, testCase.area, black); got != want {
			t.Errorf("%s: wash %v, want %v", testCase.name, got, want)
		}

		top, bottom := inkRows(lay.dst, testCase.area, testCase.ink)
		if top-want.Min.Y < 12 || want.Max.Y-bottom <= 12 {
			t.Errorf("%s: ink from row %d to %d, inside the padding of %v", testCase.name, top, bottom, want)
		}
	}

	if text.Min.X != 76 || count.Max.X != approachTestWidth-76 || text.Max.Y != approachTestHeight-76 {
		t.Errorf("caption %v and count %v, want them on the 76 pixel margins", text, count)
	}
}

// TestWindowWashFades checks a wash drawn at half the caption's strength is
// half as strong.
func TestWindowWashFades(t *testing.T) {
	t.Parallel()

	scene, _ := windowScene(t, windowFrame())
	scene.SetPalette(theme.VectorNight)

	lay := approachLay(t, approachTestWidth, approachTestHeight)
	lay.dst.Clear(color.RGBA{A: 0xff})
	win := newWindowLayout(&lay)

	scene.drawWindowWash(&lay, &win, image.Rect(100, 100, 200, 200), 0.5)

	got := lay.dst.Image().RGBAAt(150, 150)
	want := float64(scene.pal.Field.B) * approachDarkPanel / 2

	if math.Abs(float64(got.B)-want) > 2 {
		t.Errorf("half-faded wash blue %d, want about %.0f", got.B, want)
	}
}

// TestFitWindowLine cuts the long line under the clock back a word at a time
// from the end, as public's ident and as the private tree's bytes, taking a
// separator left at the end with the word after it.
func TestFitWindowLine(t *testing.T) {
	t.Parallel()

	const (
		ident = "EHAM"
		wind  = ident + " · wind"
		knots = wind + " 14 kt"
		gust  = knots + " G25"
		long  = gust + " SE"
	)

	scene, _ := windowScene(t, windowFrame())
	lay := approachLay(t, approachTestWidth, approachTestHeight)
	win := newWindowLayout(&lay)
	pen := scene.windowPen(&lay, &win, scene.faces.Small, windowTracking)

	for _, testCase := range []struct {
		name string
		room int
		want string
	}{
		{name: "fits", room: pen.measure(long), want: long},
		{name: "the stream's room", room: approachTestWidth/windowClockShare - win.scale*windowCountGap, want: gust},
		{name: "one word less", room: pen.measure(knots), want: knots},
		{name: "down to the wind", room: pen.measure(wind) + 1, want: wind},
		{name: "separator goes too", room: pen.measure(ident + windowLineSeparator), want: ident},
		{name: "not even the ident", room: pen.measure(ident) - 1, want: ""},
	} {
		if got := long[:fitWindowLine(&pen, long, testCase.room)]; got != testCase.want {
			t.Errorf("%s: string %q, want %q", testCase.name, got, testCase.want)
		}

		line := []byte(long)
		if got := line[:fitWindowLine(&pen, line, testCase.room)]; string(got) != testCase.want {
			t.Errorf("%s: bytes %q, want %q", testCase.name, got, testCase.want)
		}
	}
}

// fitAllocRuns is how many cuts the allocation test averages over.
const fitAllocRuns = 100

// TestFitWindowLineAllocations prices the private tree's form of the cut,
// over a line in a buffer the scene would own, at zero.
//
//nolint:paralleltest // AllocsPerRun panics when called from a parallel test.
func TestFitWindowLineAllocations(t *testing.T) {
	scene, _ := windowScene(t, windowFrame())
	lay := approachLay(t, approachTestWidth, approachTestHeight)
	win := newWindowLayout(&lay)
	pen := scene.windowPen(&lay, &win, scene.faces.Small, windowTracking)
	line := []byte("EHAM · wind 14 kt G25 SE")

	if got := testing.AllocsPerRun(fitAllocRuns, func() { fitWindowLine(&pen, line, 100) }); got != 0 {
		t.Errorf("fitWindowLine on bytes allocated %.1f times, want 0", got)
	}
}

func TestGlyphTop(t *testing.T) {
	t.Parallel()

	faces := layerTestFaces(t)

	for _, testCase := range []struct {
		name   string
		got    int
		wanted int
	}{
		{name: "small capital", got: glyphTop(faces.Small, capitalSample), wanted: 2},
		{name: "large figure", got: glyphTop(faces.Large, figureSample), wanted: 6},
		{name: "blank glyph", got: glyphTop(faces.Small, ' '), wanted: 0},
		{name: "no face", got: glyphTop(nil, capitalSample), wanted: 0},
	} {
		if testCase.got != testCase.wanted {
			t.Errorf("%s: top row %d, want %d", testCase.name, testCase.got, testCase.wanted)
		}
	}
}

// handoverPlane is an arrival distanceNm east of the field on a three-degree path,
// with a trail back along the way it came, so the still shows a queue.
func handoverPlane(icao, callsign string, distanceNm float64) airplane.Snapshot {
	const trailFixes = 8

	plane := approachPlane(icao, callsign, distanceNm, distanceNm*glideFtPerNm)
	plane.PositionHistory = make([]airplane.PositionEntry, 0, trailFixes)

	for fix := range trailFixes {
		back := distanceNm + float64(trailFixes-fix)*0.5
		there := approachPlane(icao, callsign, back, back*glideFtPerNm)
		plane.PositionHistory = append(plane.PositionHistory,
			airplane.PositionEntry{Latitude: there.Latitude, Longitude: there.Longitude, Altitude: there.Altitude})
	}

	return plane
}

// TestCaptionHandoverPNG writes the two stills of the hand-over to a
// directory an operator names: the caption on the arrival at 11 NM while a
// nearer one is at 4 NM, then, once that one has come inside arrivalInsideNm,
// on the next one out. The demo fleet seldom lines up like this on its own.
//
// It is skipped unless USCOPE_PNG_DIR is set.
func TestCaptionHandoverPNG(t *testing.T) {
	t.Parallel()

	dir := os.Getenv("USCOPE_PNG_DIR")
	if dir == "" {
		t.Skip("USCOPE_PNG_DIR is not set")
	}

	held := handoverPlane("484AE1", "KLM1452", 11)
	ahead := handoverPlane("484AE3", "TRA6721", 4)
	next := handoverPlane("484AE4", "KLM88", 14)
	scene, src := windowScene(t, windowFrame(next, held, ahead))
	scene.Apply(Settings{
		View: ViewMinimal3D, Window: true, Approach: true, Colour: ColourCorridor, RangeNm: waterProbeRangeNm,
	})
	scene.SetPalette(theme.VectorNight)

	canv, err := canvas.New(1920, 1080)
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}

	scene.Draw(canv, 0)
	writeHandoverPNG(t, filepath.Join(dir, "handover-before.png"), canv)

	src.frame = windowFrame(handoverPlane(next.ICAO, next.Callsign, 12.6), handoverPlane(held.ICAO, held.Callsign, 5.6))

	for elapsed := time.Second; elapsed <= 3*time.Second; elapsed += time.Second / 2 {
		scene.Draw(canv, elapsed)
	}

	if scene.caption.icao != next.ICAO {
		t.Fatalf("caption on %q after the hand-over, want %q", scene.caption.icao, next.ICAO)
	}

	writeHandoverPNG(t, filepath.Join(dir, "handover-after.png"), canv)
}

// writeHandoverPNG writes canv to path.
func writeHandoverPNG(t *testing.T, path string, canv *canvas.Canvas) {
	t.Helper()

	file, err := os.Create(path) //nolint:gosec // an operator-named directory, the trust boundary --png also runs at.
	if err != nil {
		t.Fatalf("os.Create(%s): %v", path, err)
	}

	defer func() { _ = file.Close() }()

	if err := png.Encode(file, canv.Image()); err != nil {
		t.Fatalf("png.Encode(%s): %v", path, err)
	}
}

// levelPlane is handoverPlane at a fixed height, its trail flown at the same
// height: a downwind, or the level segment before the glide path.
func levelPlane(icao, callsign string, distanceNm, feet float64) airplane.Snapshot {
	plane := handoverPlane(icao, callsign, distanceNm)
	plane.Altitude = feet

	for index := range plane.PositionHistory {
		plane.PositionHistory[index].Altitude = feet
	}

	return plane
}

// TestCaptionFloorAndPickPNG writes two stills to a directory an operator
// names: a free caption choosing the arrival at 11 NM and 3,000 ft over one
// at 12 NM and 7,000 ft, and an arrival flying level at 2,000 ft at 9 NM
// still holding the caption it took further out.
//
// It is skipped unless USCOPE_PNG_DIR is set.
func TestCaptionFloorAndPickPNG(t *testing.T) {
	t.Parallel()

	dir := os.Getenv("USCOPE_PNG_DIR")
	if dir == "" {
		t.Skip("USCOPE_PNG_DIR is not set")
	}

	high := levelPlane("484AE5", "VLG2SM", 12, windowHighFt)
	lower := levelPlane("484AE6", "KLM56H", 11, windowLowFt)
	scene, src := windowScene(t, windowFrame(high, lower))
	scene.Apply(Settings{
		View: ViewMinimal3D, Window: true, Approach: true, Colour: ColourCorridor, RangeNm: waterProbeRangeNm,
	})
	scene.SetPalette(theme.VectorNight)

	canv, err := canvas.New(1920, 1080)
	if err != nil {
		t.Fatalf("canvas.New: %v", err)
	}

	scene.Draw(canv, 0)

	if scene.caption.icao != lower.ICAO {
		t.Fatalf("caption on %q, want the lower arrival %q", scene.caption.icao, lower.ICAO)
	}

	writeHandoverPNG(t, filepath.Join(dir, "pick-lower.png"), canv)

	level := levelPlane(lower.ICAO, lower.Callsign, 9, 2000)
	level.VertRate = 0
	src.frame = windowFrame(levelPlane(high.ICAO, high.Callsign, 10, windowHighFt), level)

	for elapsed := time.Second; elapsed <= 3*time.Second; elapsed += time.Second / 2 {
		scene.Draw(canv, elapsed)
	}

	if scene.caption.icao != lower.ICAO || scene.caption.leaving {
		t.Fatalf("caption on %q leaving %v, want it held on %q", scene.caption.icao, scene.caption.leaving, lower.ICAO)
	}

	writeHandoverPNG(t, filepath.Join(dir, "level-2000-held.png"), canv)
}
