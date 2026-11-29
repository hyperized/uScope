package radar

import (
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/hyperized/uAirwaves/pkg/airplane"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/pkg/airlines"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/psf"
	"github.com/hyperized/uScope/pkg/text"
)

// The window overlay: type set on the bare 3D picture for someone watching
// from a distance. A clock with the corridor airfield under it at the top
// right, a caption naming the aircraft coming in or climbing out at the
// bottom left, and the hour's arrivals and departures at the bottom right.
// While the caption shows, the aircraft it names carries a ring, so a viewer
// can find it among the rest.
//
// Every piece keeps its text inside the same margins, and the caption and
// the count sit on a wash padded like the approach strip's panel. With the
// strip on as well, the clock moves into the strip's panel, which then runs
// the width of the picture as one header band.
//
// It is drawn on every frame after the picture and touches nothing the
// picture is drawn from, which is why none of it is in layerKey: the bare 3D
// view has no layer to go stale in the first place.
const (
	// windowUnitHeight is how many canvas rows make one step of glyph scale.
	// The scene's own uiScale steps at every 1080 rows, which leaves 1080p
	// and 1440p at the same pixel sizes; the overlay is sized as a share of
	// the picture instead, and 360 divides 720, 1080, 1440 and 2160 alike, so
	// each of those gets a whole scale and the same proportions.
	windowUnitHeight = 360

	// windowMarginDivisor puts the type a twenty-fifth of the width, four
	// percent, in from every edge of the picture.
	windowMarginDivisor = 25

	// windowLineGap is the air between two lines of one piece, in glyph
	// pixels, so it grows with the type.
	windowLineGap = 2

	// windowClockShare is the share of the picture's width the clock keeps
	// at the right of the header band: a quarter, measured from the right
	// margin. The line under the clock has that less windowCountGap to fit
	// in, with or without the band, so it reads the same either way.
	windowClockShare = 4

	// windowColumnGap is the air between the two figures of the hourly count,
	// in glyph pixels.
	windowColumnGap = 16

	// windowCountGap is the least room left between the caption and the
	// count, in glyph pixels. A caption that would come closer is shortened
	// until it does not, so the count never leaves the frame.
	windowCountGap = 12

	// captionRingShare is the radius of the ring around the captioned
	// aircraft as a share of the model's drawn span, and captionRingWeight
	// how many of the picture's line weights it is drawn at. Three quarters
	// of the span at one weight, the private director's ring, was lost on
	// the live picture: near the field the ring sat among a dozen route
	// lines of the same weight and the owner did not see it at all. A wider
	// and heavier ring is the one mark there that is not a line.
	captionRingShare  = 1.25
	captionRingWeight = 3

	// windowTracking spaces the small capitals out by one glyph pixel.
	windowTracking = 1

	// arrivalReachNm and departureReachNm are how close to the field an
	// aircraft has to be for the caption to name it. An arrival is worth
	// watching from further out, since it is coming towards the field. The
	// approach strip keeps its own reach, approachReachNm.
	arrivalReachNm   = 20.0
	departureReachNm = 8.0

	// arrivalInsideNm is where the caption lets an arrival go: nearer than
	// six miles. The receiver loses arrivals four to five miles out, and a
	// caption kept on one past that sat on its last figures until the track
	// expired. Letting go first hands the caption to the next one while that
	// one is still heard.
	arrivalInsideNm = 6.0

	// arrivalFloorFt only catches an aircraft that is low while still outside
	// arrivalInsideNm. It has to sit under the 2,000 ft Schiphol's arrivals
	// fly level at from about 10 NM until they meet the glide path near 6 NM:
	// at 2,000 ft the caption dropped them four miles early.
	arrivalFloorFt = 1500.0

	// handoverNm is how far out a free caption looks first. It takes the
	// nearest arrival at or beyond it, so the one it names has a few minutes
	// of approach left to watch, and only when there is none the farthest
	// arrival nearer in.
	handoverNm = 10.0

	// captionFreshFor is the oldest an aircraft's last report may be for the
	// caption to name it or keep it. The scene has no clock of its own for
	// this: it is the frame's Now less the snapshot's LastUpdate.
	captionFreshFor = 5 * time.Second

	// landedReachNm and landedSpeedKt mark an aircraft on the ground at the
	// field: within reach of its reference point and slower over the ground
	// than any fixed-wing aircraft flies a final. Five miles holds every
	// runway of a field the size of Schiphol. Speed rather than height,
	// because a transponder on the ground stops sending altitude and its
	// last airborne figure and descent rate stay on the snapshot: an
	// aircraft that has landed still reads as descending, low, while it
	// taxis. The altitude is pressure altitude besides, a few hundred feet
	// off the field's elevation on a high or low pressure day.
	landedReachNm = 5.0
	landedSpeedKt = 50.0

	// captionFade is how long the caption takes to come up or go away.
	captionFade = time.Second

	// movementWindow is how far back the hourly count looks: a rolling hour,
	// so the figure does not drop to zero on the hour.
	movementWindow = time.Hour

	// feetStep rounds the caption's height to 50 ft. Altitude is reported
	// in 25 ft steps, and a figure that flickers between two of them on
	// every report is harder to read from across a room than it is worth.
	feetStep = 50

	// tenthsBelowNm is the distance under which the caption gives tenths of
	// a nautical mile, because a final approach covers the last ten in a few
	// minutes and a whole number would sit still for most of it.
	tenthsBelowNm = 10

	// callsignPrefix is how many letters of a callsign name the operator.
	callsignPrefix = 3
)

// The overlay's words. The caption keeps aviation's units, as the rest of the
// scope does: altitude in feet and distance in nautical miles. Its headings
// use the same words as the approach strip's INBOUND TRAFFIC, so the two read
// as one vocabulary.
const (
	captionInText    = "INBOUND"
	captionOutText   = "OUTBOUND"
	landedLabel      = "LANDED THIS HOUR"
	tookOffLabel     = "TOOK OFF"
	captionSeparator = " · "
	captionFeet      = " ft"
	captionNm        = " NM"
	captionSpace     = " "
)

// caption is the aircraft the bottom-left caption is on and what it last
// said about it.
//
// The figures are kept rather than read again each frame because an aircraft
// that drops off the frame while the caption is fading out has to go on being
// described for the rest of the fade. Every string here points into the
// airline table or into a snapshot's callsign, so holding one copies nothing.
type caption struct {
	icao     string
	class    source.TrackClass
	name     string
	number   string
	callsign string
	nm       float64

	// latitude, longitude and altitudeFt are where the aircraft was last
	// seen, which is where its ring stays while the caption fades out after
	// the aircraft has left the frame. altitudeFt is also what captionHeight
	// turns into the caption's height.
	latitude, longitude, altitudeFt float64

	// shownAt is the render clock the caption came up at, and leaveAt the
	// one it started going away at, which only means anything while leaving.
	shownAt time.Duration
	leaveAt time.Duration
	leaving bool
}

// windowShown reports whether the overlay is on screen: the bare 3D view with
// --minimal-window on.
func (s *Scene) windowShown() bool { return s.shown == ViewMinimal3D && s.overlay }

// windowLayout is where the overlay's pieces go on this frame. box is the
// scope box less the margin on every side: the lines the type keeps inside.
type windowLayout struct {
	box    image.Rectangle
	scale  int
	shadow int
}

// newWindowLayout fits the overlay into the scope box, which is the picture
// less the bar and the board when either is on.
func newWindowLayout(lay *layout) windowLayout {
	bounds := lay.dst.Bounds()
	scale := max(1, bounds.Dy()/windowUnitHeight)
	margin := bounds.Dx() / windowMarginDivisor

	return windowLayout{
		box:    lay.scope.Inset(margin),
		scale:  scale,
		shadow: (scale + 1) / 2,
	}
}

// drawWindow draws the overlay over the picture, or nothing while it is off.
func (s *Scene) drawWindow(lay *layout, frame source.Frame, elapsed time.Duration) {
	if !s.windowShown() {
		return
	}

	win := newWindowLayout(lay)

	// The band's wash goes down before the clock, which stands on it; the
	// strip draws the rest of itself after the overlay.
	var band *approachLayout

	if strip, ok := s.headerBand(lay); ok {
		s.drawApproachWash(lay, &strip)
		band = &strip
	}

	s.drawWindowClock(lay, &win, frame, band)

	if !frame.Corridors.Placed() {
		s.caption = caption{}

		return
	}

	s.followCaption(frame, elapsed)
	s.drawCaptionRing(elapsed)

	tally := s.movementTally(&win, frame)
	s.drawCaption(lay, &win, elapsed, tally.left-win.scale*windowCountGap)
	s.drawMovements(lay, &win, &tally)
}

// headerBand is the approach strip's layout when the strip is on screen
// beside the overlay, and false when the clock stands alone.
func (s *Scene) headerBand(lay *layout) (approachLayout, bool) {
	if !s.approachShown() {
		return approachLayout{}, false
	}

	return s.newApproachLayout(lay)
}

// captionView is what the 3D view drew the frame's aircraft through, kept by
// draw3D so the overlay, drawn after it, can put a ring on the one the
// caption is about. ok is false on a frame with no aircraft drawn.
type captionView struct {
	view scene3
	dst  *canvas.Canvas
	ok   bool
}

// drawCaptionRing rings the aircraft the caption is on, fading with the
// caption.
//
// The ring is a circle on the screen around the model, not one on the
// ground, so it stays round at any tilt and sits on the aircraft rather than
// under it. It is drawn through the 3D view's own clipped window, so an
// aircraft at the edge of the picture gets part of a ring.
//
//nolint:varnamelen // x, y is the pixel-addressing idiom used throughout uScope.
func (s *Scene) drawCaptionRing(elapsed time.Duration) {
	held := &s.caption
	shot := &s.captionView

	if held.icao == "" || !shot.ok {
		return
	}

	x, y, ok := shot.view.project(held.latitude, held.longitude, held.altitudeFt)
	if !ok {
		return
	}

	radius := int(shot.view.cam.modelSpan * captionRingShare)
	weight := max(shot.view.weight, 1) * captionRingWeight
	shot.dst.BlendStrokeCircle(x, y, radius, weight, s.pal.Accent, held.alpha(elapsed))
}

// drawWindowClock sets the local time at the top right, and under it the
// corridor airfield the caption and the count are about.
//
// The time's glyphs start on the line the tops of the small capitals do,
// rather than its cell on the margin: the large face has four more empty
// rows over its digits than the small one has over its capitals, and those
// read as the clock sitting low. In the header band the line under the time
// shares the distance labels' baseline, so the band has one bottom row.
func (s *Scene) drawWindowClock(lay *layout, win *windowLayout, frame source.Frame, band *approachLayout) {
	clock := frame.Now.AppendFormat(s.clock[:0], clockFormat)
	pen := s.windowPen(lay, win, s.faces.Large, 0)
	width := pen.measureBytes(clock)
	pen.x = win.box.Max.X - width
	pen.y = win.box.Min.Y + (glyphTop(s.faces.Small, capitalSample)-glyphTop(s.faces.Large, figureSample))*win.scale
	pen.drawBytes(clock, s.pal.Ink, 1)

	field := frame.Corridors.Field.ICAO
	if field == "" {
		return
	}

	under := pen.y + pen.height() + win.scale*windowLineGap
	if band != nil {
		under = band.axisY()
	}

	small := s.windowPen(lay, win, s.faces.Small, windowTracking)
	field = field[:fitWindowLine(&small, field, lay.dst.Bounds().Dx()/windowClockShare-win.scale*windowCountGap)]
	small.x, small.y = win.box.Max.X-small.measure(field), under
	small.draw(field, s.pal.Ink, 1)
}

// capitalSample and figureSample are the glyphs whose first inked row
// stands for a face's capitals and its figures.
const (
	capitalSample = 'I'
	figureSample  = '0'
)

// glyphTop is the first row of sample's glyph in face that has ink, in glyph
// pixels, and zero for no face or a blank glyph.
//
//nolint:varnamelen // x, y is the pixel-addressing idiom used throughout uScope.
func glyphTop(face *psf.Font, sample rune) int {
	if face == nil {
		return 0
	}

	glyph, _ := face.Glyph(sample)
	for y := range face.Height() {
		for x := range face.Width() {
			if glyph.Set(x, y) {
				return y
			}
		}
	}

	return 0
}

// windowLineSeparator is what is left at the end of a line under the clock
// when the word after a separator is cut: the separator's space and dot.
const windowLineSeparator = " ·"

// fitWindowLine is how many bytes of line to keep: the longest part of it,
// cut back a word at a time from the end, that pen sets no wider than room,
// and none when not even the first word fits. A separator the cut leaves at the end goes with the word
// after it, so "EHAM · wind 14 kt G25 SE" loses " SE" first and comes down to
// "EHAM" rather than to "EHAM ·". The words go from the end because the line
// leads with the airfield's ident, which is what names the field the rest is
// about. It takes the private tree's byte line as well as public's ident, so
// both feed the same rule.
func fitWindowLine[T string | []byte](pen *windowPen, line T, room int) int {
	for len(line) > 0 && pen.measure(string(line)) > room {
		line = line[:lastSpace(line)]

		if cut := len(line) - len(windowLineSeparator); cut >= 0 && string(line[cut:]) == windowLineSeparator {
			line = line[:cut]
		}
	}

	return len(line)
}

// lastSpace is the index of the last space in line, or zero when there is
// none, which cuts a line of one word away entirely.
func lastSpace[T string | []byte](line T) int {
	for index := len(line) - 1; index > 0; index-- {
		if line[index] == ' ' {
			return index
		}
	}

	return 0
}

// followCaption decides which aircraft the caption is on for this frame.
//
// The caption names an arrival with some of its approach still to fly. Free,
// it looks first at the eligible arrivals on the approach, those known to be
// at or under approachCeilingFt: the nearest at handoverNm or beyond, else
// the farthest nearer in. Then the same two steps over the eligible arrivals
// higher up or of unknown height, then the nearest live departure within
// departureReachNm. Eligible means within arrivalReachNm, outside
// arrivalInsideNm, not known to be under arrivalFloorFt, and heard within
// captionFreshFor. A held arrival keeps the caption until it stops being
// eligible, however near another one comes, so the caption moves once per
// aircraft and never hops between two. It does not go when it reads as
// passing through for a while: an arrival flying level on a downwind or a
// base leg points away from or across the field and would otherwise drop out
// and come back. A held departure goes when it stops qualifying or an
// arrival turns up. The caption always fades out before it changes aircraft,
// so two names never cross on screen. An aircraft that leaves the frame
// takes the caption with it at once, still fading.
func (s *Scene) followCaption(frame source.Frame, elapsed time.Duration) {
	held := &s.caption
	field := frame.Corridors

	// A render clock that ran backwards, which a scene coming back on
	// screen can see, would hold the caption invisible until it caught up.
	if held.icao != "" && (elapsed < held.shownAt || (held.leaving && elapsed < held.leaveAt)) {
		held.shownAt, held.leaving = elapsed-captionFade, false
	}

	best := s.captionCandidate(frame)

	if held.icao != "" {
		s.keepCaption(frame, elapsed, best)
	}

	if held.icao == "" && best.found {
		*held = caption{icao: best.plane.ICAO, class: best.class, shownAt: elapsed}
		held.describe(best.plane, field.Field)

		// The first frame the scene draws comes up whole, so a still
		// rendered with --png shows the caption rather than its first frame
		// of fade.
		if !s.captionStarted {
			held.shownAt = elapsed - captionFade
		}
	}

	s.captionStarted = true
}

// keepCaption refreshes the held aircraft's figures and starts the fade out
// when it is time to let go. A caption whose fade out has finished is
// cleared, which leaves room for the next one on the same frame.
func (s *Scene) keepCaption(frame source.Frame, elapsed time.Duration, best captionPick) {
	held := &s.caption
	plane := findByICAO(frame.Planes, held.icao)

	if plane != nil {
		held.describe(*plane, frame.Corridors.Field)
	}

	if !held.leaving && s.captionDone(plane, frame, best) {
		held.leaveAt = elapsed - time.Duration((1-held.alpha(elapsed))*float64(captionFade))
		held.leaving = true
	}

	if held.leaving && held.alpha(elapsed) <= 0 {
		*held = caption{}
	}
}

// captionDone reports whether the held aircraft, nil when it has left the
// frame, should give up the caption.
func (s *Scene) captionDone(plane *airplane.Snapshot, frame source.Frame, best captionPick) bool {
	if plane == nil {
		return true
	}

	if s.caption.class == source.TrackInbound {
		return s.arrivalDone(*plane, frame)
	}

	class, _, near := s.captionClass(*plane, frame)

	return !near || class != s.caption.class || (best.found && best.class == source.TrackInbound)
}

// arrivalDone reports whether a held arrival should give up the caption: it
// has stopped being eligible, or has left the picture or turned into a
// departure. Reading as transit does not count, for the downwind leg's sake.
func (s *Scene) arrivalDone(plane airplane.Snapshot, frame source.Frame) bool {
	class, distanceNm, shown := s.fromField(plane, frame.Corridors)

	return !shown || class == source.TrackOutbound || !captionLive(plane, frame.Now) ||
		!s.arrivalInReach(plane, distanceNm)
}

// captionPick is the aircraft the caption would pick if it were free, its
// class and its distance from the field; found is false when nothing
// qualifies.
type captionPick struct {
	plane airplane.Snapshot
	class source.TrackClass
	nm    float64
	found bool
}

// nearer takes plane when it is nearer the field than the pick so far.
func (p *captionPick) nearer(plane airplane.Snapshot, distanceNm float64) {
	if !p.found || distanceNm < p.nm {
		p.plane, p.nm, p.found = plane, distanceNm, true
	}
}

// farther takes plane when it is farther from the field than the pick so far.
func (p *captionPick) farther(plane airplane.Snapshot, distanceNm float64) {
	if !p.found || distanceNm > p.nm {
		p.plane, p.nm, p.found = plane, distanceNm, true
	}
}

// captionCandidate is the aircraft the caption would pick if it were free:
// among the eligible arrivals on the approach, the nearest at handoverNm or
// beyond, else the farthest nearer in; then the same over the rest of the
// eligible arrivals; else the nearest departure in reach.
//
// An arrival high above the approach, on a downwind or a wide circuit, can
// sit between 6 and 12 NM for minutes. Picked first, it held the caption
// while the aircraft on the final under it went unnamed. Only the pick
// prefers the approach: a held aircraft that climbs keeps the caption.
func (s *Scene) captionCandidate(frame source.Frame) captionPick {
	arrival := captionPick{class: source.TrackInbound}
	ahead := [arrivalTiers]captionPick{arrival, arrival}
	inside := ahead
	departure := captionPick{class: source.TrackOutbound}

	for _, plane := range frame.Planes {
		class, distanceNm, near := s.captionClass(plane, frame)
		if !near {
			continue
		}

		tier := s.arrivalTier(plane)

		switch {
		case class == source.TrackOutbound:
			departure.nearer(plane, distanceNm)
		case distanceNm >= handoverNm:
			ahead[tier].nearer(plane, distanceNm)
		default:
			inside[tier].farther(plane, distanceNm)
		}
	}

	for _, pick := range [...]captionPick{ahead[0], inside[0], ahead[1], inside[1], departure} {
		if pick.found {
			return pick
		}
	}

	return captionPick{}
}

// arrivalTiers is how many groups the free pick sorts arrivals into: those
// on the approach first, then the rest.
const arrivalTiers = 2

// arrivalTier is 0 for an aircraft known to be at or under the approach
// strip's ceiling and 1 for one above it or of unknown height.
func (s *Scene) arrivalTier(plane airplane.Snapshot) int {
	if feet, known := s.captionHeight(plane.Altitude); known && feet <= approachCeilingFt {
		return 0
	}

	return 1
}

// captionClass is an aircraft's track class, its distance from the field,
// and whether the caption may name it: shown on the picture, heard within
// captionFreshFor, and an eligible arrival or a departure in reach.
func (s *Scene) captionClass(plane airplane.Snapshot, frame source.Frame) (source.TrackClass, float64, bool) {
	class, distanceNm, shown := s.fromField(plane, frame.Corridors)
	if !shown || !captionLive(plane, frame.Now) {
		return source.TrackTransit, distanceNm, false
	}

	switch class {
	case source.TrackInbound:
		return class, distanceNm, s.arrivalInReach(plane, distanceNm)
	case source.TrackOutbound:
		return class, distanceNm, distanceNm <= departureReachNm
	case source.TrackTransit:
		fallthrough
	default:
		return class, distanceNm, false
	}
}

// arrivalInReach reports whether an arrival distanceNm out is where the
// caption names one: inside arrivalReachNm, outside arrivalInsideNm, and not
// known to be under arrivalFloorFt. An unknown height does not rule it out,
// since on the private tree that is what a missing pressure reading gives.
func (s *Scene) arrivalInReach(plane airplane.Snapshot, distanceNm float64) bool {
	if distanceNm <= arrivalInsideNm || distanceNm > arrivalReachNm {
		return false
	}

	feet, known := s.captionHeight(plane.Altitude)

	return !known || feet >= arrivalFloorFt
}

// captionLive reports whether the aircraft was heard within captionFreshFor
// of the frame. A report a little ahead of the frame's clock counts as live,
// as seenBucket rounds it to now.
func captionLive(plane airplane.Snapshot, now time.Time) bool {
	return now.Sub(plane.LastUpdate) <= captionFreshFor
}

// fromField is an aircraft's track class and its distance from the corridor
// airfield in nautical miles, and false when it has no position or the
// filter is hiding it. The caption and the approach strip both sort the
// traffic through it, so an aircraft the caption calls an arrival is one the
// strip plots.
//
// An aircraft on the ground at the field passes through, whatever Classify
// makes of it. Taxiing in it keeps the descent rate it touched down with,
// which Classify reads as an arrival, and it is the nearest of them all; a
// departure waiting at the holding point is not climbing out yet either.
func (s *Scene) fromField(plane airplane.Snapshot, field source.Corridors) (source.TrackClass, float64, bool) {
	if !positioned(plane.Latitude, plane.Longitude) || !s.visible(plane) {
		return source.TrackTransit, 0, false
	}

	distanceNm := field.Field.DistanceToNm(plane.Latitude, plane.Longitude)
	if landed(plane, distanceNm) {
		return source.TrackTransit, distanceNm, true
	}

	return field.Classify(plane), distanceNm, true
}

// landed reports whether an aircraft distanceNm from the field is on the
// ground there: within landedReachNm and known to be moving slower than
// landedSpeedKt. A snapshot with no ground speed yet carries a negative one,
// and that is not taken for standing still.
func landed(plane airplane.Snapshot, distanceNm float64) bool {
	return distanceNm <= landedReachNm && plane.Velocity >= 0 && plane.Velocity < landedSpeedKt
}

// findByICAO is the aircraft with this address on the frame, or nil when it
// is no longer there. The pointer is into the frame's own list.
func findByICAO(planes []airplane.Snapshot, icao string) *airplane.Snapshot {
	for index := range planes {
		if planes[index].ICAO == icao {
			return &planes[index]
		}
	}

	return nil
}

// describe takes the caption's figures off the aircraft. The operator's name
// comes from pkg/airlines when the callsign's prefix is in it, followed by
// the rest of the callsign as the flight number; otherwise the callsign
// stands alone, or the address when there is no callsign at all.
func (c *caption) describe(plane airplane.Snapshot, field source.Airfield) {
	callsign := strings.TrimSpace(plane.Callsign)

	c.name, c.number = callsign, ""
	if callsign == "" {
		c.name = plane.ICAO
	}

	c.callsign = c.name

	if airline, known := airlines.Lookup(callsign); known && len(callsign) > callsignPrefix {
		c.name, c.number = airline.Name, strings.TrimSpace(callsign[callsignPrefix:])
	}

	c.latitude, c.longitude, c.altitudeFt = plane.Latitude, plane.Longitude, plane.Altitude
	c.nm = field.DistanceToNm(plane.Latitude, plane.Longitude)
}

// captionHeight is the height the caption and the approach strip give for
// an altitude, both in feet, and false when there is none to give. A
// snapshot says it has no altitude with zero, and a figure at or under it is
// not worth a caption or a dot. It is the one place either takes a height
// from.
func (*Scene) captionHeight(altitudeFt float64) (float64, bool) {
	return altitudeFt, altitudeFt > 0
}

// alpha is how far the caption has come up, from zero to one.
func (c *caption) alpha(elapsed time.Duration) float64 {
	since := elapsed - c.shownAt
	if c.leaving {
		since = captionFade - (elapsed - c.leaveAt)
	}

	return min(max(float64(since)/float64(captionFade), 0), 1)
}

// captionForm is how much the caption's second line says. Each form is
// shorter than the one before it, and the caption takes the first that ends
// before room.
type captionForm int

const (
	// formFull names the operator and the flight number.
	formFull captionForm = iota

	// formCallsign gives the callsign in place of the operator's name, which
	// is what makes a long name fit.
	formCallsign

	// formNoDistance is the callsign and the height, for when even the
	// callsign form runs into the count.
	formNoDistance
)

// drawCaption sets the caption at the bottom left in the longest form whose
// second line ends at or before room, or the shortest form when none does.
// Its wash follows the width of what it says and fades with it.
func (s *Scene) drawCaption(lay *layout, win *windowLayout, elapsed time.Duration, room int) {
	held := &s.caption
	if held.icao == "" {
		return
	}

	alpha := held.alpha(elapsed)
	line := s.windowPen(lay, win, s.faces.BodyBold, 0)
	line.x, line.y = win.box.Min.X, win.box.Max.Y-line.height()
	form := s.captionFit(&line, room)

	heading := s.windowPen(lay, win, s.faces.Small, windowTracking)
	heading.x = win.box.Min.X
	heading.y = line.y - win.scale*windowLineGap - heading.height()

	word := captionInText
	if held.class == source.TrackOutbound {
		word = captionOutText
	}

	right := max(s.captionLine(&line, alpha, form, false), heading.x+heading.measure(word))
	s.drawWindowWash(lay, win, image.Rect(win.box.Min.X, heading.y, right, win.box.Max.Y), alpha)

	heading.draw(word, s.classColour(held.class), alpha)
	s.captionLine(&line, alpha, form, true)
}

// captionFit is the longest form of the caption's second line that, set
// from line's pen position, ends at or before room, and the shortest form
// when none does. The count beside it is drawn either way.
func (s *Scene) captionFit(line *windowPen, room int) captionForm {
	form := formFull
	for form < formNoDistance && s.captionLine(line, 1, form, false) > room {
		form++
	}

	return form
}

// captionLine runs the caption's second line in form through pen, measuring
// it when draw is false and setting it when true, and returns the x past its
// end. The pieces go down one at a time so no string is ever built, which is
// also what lets the caption try each form against the room per frame.
func (s *Scene) captionLine(pen *windowPen, alpha float64, form captionForm, draw bool) int {
	held := &s.caption
	start := pen.x
	pen.skip = !draw

	if form == formFull {
		pen.draw(held.name, s.pal.Ink, alpha)

		if held.number != "" {
			pen.draw(captionSpace, s.pal.Ink, alpha)
			pen.draw(held.number, s.pal.Ink, alpha)
		}
	} else {
		pen.draw(held.callsign, s.pal.Ink, alpha)
	}

	if feet, known := s.captionHeight(held.altitudeFt); known {
		pen.draw(captionSeparator, s.pal.Ink, alpha)
		pen.drawBytes(s.feetFigure(feet), s.pal.Ink, alpha)
		pen.draw(captionFeet, s.pal.Ink, alpha)
	}

	if form != formNoDistance {
		pen.draw(captionSeparator, s.pal.Ink, alpha)
		pen.drawBytes(s.nmFigure(held.nm), s.pal.Ink, alpha)
		pen.draw(captionNm, s.pal.Ink, alpha)
	}

	end := pen.x
	pen.x = start

	return end
}

// feetFigure writes a height to the nearest feetStep, with the thousands
// separated the way the scope's other altitudes are.
func (s *Scene) feetFigure(feet float64) []byte {
	return s.thousands(math.Round(feet/feetStep) * feetStep)
}

// nmFigure writes a distance in tenths under tenthsBelowNm and in whole
// nautical miles from there out.
func (s *Scene) nmFigure(nm float64) []byte {
	if nm < tenthsBelowNm {
		return s.fixed(nm, 1)
	}

	return s.whole(nm)
}

// movementWindowTally is the hour's count, counted once a frame, and the x
// its left column starts at, measured before anything is drawn so the
// caption can tell whether it has room.
type movementWindowTally struct {
	arrivals, departures int
	left                 int
}

// movementTally counts the hour's movements and measures where the count
// will start.
func (s *Scene) movementTally(win *windowLayout, frame source.Frame) movementWindowTally {
	arrivals, departures := source.Movements(frame.Ghosts, frame.Now.Add(-movementWindow))
	right := s.movementColumn(win, departures, tookOffLabel)
	left := s.movementColumn(win, arrivals, landedLabel)

	return movementWindowTally{
		arrivals: arrivals, departures: departures,
		left: win.box.Max.X - right - win.scale*windowColumnGap - left,
	}
}

// movementColumn is how wide one column of the count is: its figure or its
// label, whichever is wider.
func (s *Scene) movementColumn(win *windowLayout, count int, label string) int {
	figure, _ := text.Measure(s.faces.Large, string(s.count(count)), text.WithScale(win.scale))
	words, _ := text.Measure(s.faces.Small, label, text.WithScale(win.scale), text.WithSpacing(win.scale))

	return max(figure, words)
}

// drawMovements sets the hourly count at the bottom right: arrivals, then
// departures, each a figure over its label in its corridor colour and
// right-aligned in its column, so the right edge stays put as the figures
// grow a digit.
//
// Its wash spans both columns from the top of the figures down to the
// labels, padded as the caption's is, so the bottom corners match.
func (s *Scene) drawMovements(lay *layout, win *windowLayout, tally *movementWindowTally) {
	figure := s.windowPen(lay, win, s.faces.Large, 0)
	words := s.windowPen(lay, win, s.faces.Small, windowTracking)
	top := win.box.Max.Y - words.height() - win.scale*windowLineGap - figure.height()
	s.drawWindowWash(lay, win, image.Rect(tally.left, top, win.box.Max.X, win.box.Max.Y), 1)

	right := win.box.Max.X
	right -= s.drawMovement(lay, win, right, tally.departures, tookOffLabel, s.classColour(source.TrackOutbound))
	right -= win.scale * windowColumnGap
	s.drawMovement(lay, win, right, tally.arrivals, landedLabel, s.classColour(source.TrackInbound))
}

// drawWindowWash lays the overlay's see-through ground under area, the box
// its type fills, padded the way the approach strip pads its own: the
// strip's side padding left and right, its top padding over and under.
// alpha fades it with the text it is under.
func (s *Scene) drawWindowWash(lay *layout, win *windowLayout, area image.Rectangle, alpha float64) {
	wash := image.Rect(
		area.Min.X-win.scale*approachPad, area.Min.Y-win.scale*approachTopPad,
		area.Max.X+win.scale*approachPad, area.Max.Y+win.scale*approachTopPad,
	)
	lay.dst.BlendRect(wash, s.pal.Field, s.washAlpha()*alpha)
}

// drawMovement sets one column of the count ending at right and returns its
// width.
func (s *Scene) drawMovement(
	lay *layout, win *windowLayout, right, count int, label string, ink color.RGBA,
) int {
	width := s.movementColumn(win, count, label)

	words := s.windowPen(lay, win, s.faces.Small, windowTracking)
	words.x, words.y = right-words.measure(label), win.box.Max.Y-words.height()
	words.draw(label, ink, 1)

	figure := s.windowPen(lay, win, s.faces.Large, 0)
	value := s.count(count)
	figure.x = right - figure.measureBytes(value)
	figure.y = words.y - win.scale*windowLineGap - figure.height()
	figure.drawBytes(value, ink, 1)

	return width
}

// windowPen sets a run of pieces one after another in one face and size,
// each over a shadow in the field colour so it reads on sea, land and sky
// alike. With skip set it only moves along, which is how a run is measured
// with the same arithmetic that draws it.
type windowPen struct {
	lay     *layout
	face    *psf.Font
	scale   int
	spacing int
	shadow  int
	ground  color.RGBA
	x, y    int
	skip    bool
}

// windowPen is a pen in face at the overlay's scale, with tracking in glyph
// pixels.
func (s *Scene) windowPen(lay *layout, win *windowLayout, face *psf.Font, tracking int) windowPen {
	return windowPen{
		lay:     lay,
		face:    face,
		scale:   win.scale,
		spacing: tracking * win.scale,
		shadow:  win.shadow,
		ground:  s.pal.Field,
	}
}

// height is one line of the pen's face at its scale.
func (p *windowPen) height() int {
	if p.face == nil {
		return 0
	}

	return p.face.Height() * p.scale
}

// measure is how wide value would be.
func (p *windowPen) measure(value string) int {
	width, _ := text.Measure(p.face, value, text.WithScale(p.scale), text.WithSpacing(p.spacing))

	return width
}

// measureBytes is measure for a formatted figure.
func (p *windowPen) measureBytes(value []byte) int { return p.measure(string(value)) }

// draw sets value at the pen and moves the pen past it.
func (p *windowPen) draw(value string, ink color.RGBA, alpha float64) {
	if !p.skip {
		scale, spacing, fade := text.WithScale(p.scale), text.WithSpacing(p.spacing), text.WithAlpha(alpha)
		text.Draw(p.lay.dst, p.face, p.x+p.shadow, p.y+p.shadow, value, p.ground, scale, spacing, fade)
		text.Draw(p.lay.dst, p.face, p.x, p.y, value, ink, scale, spacing, fade)
	}

	p.x += p.measure(value)
}

// drawBytes is draw for a formatted figure.
func (p *windowPen) drawBytes(value []byte, ink color.RGBA, alpha float64) {
	p.draw(string(value), ink, alpha)
}
