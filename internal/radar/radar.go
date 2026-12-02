// Package radar draws the scope.
//
// It is the scene DESIGN.md is the contract for: a header band, a square scope
// on the left with range rings and one thin trail per aircraft, a right column
// holding a board of flight strips and the legend under them, and a row of
// softkeys along the bottom.
//
// The scene follows the glass cockpit's colour grammar, which internal/theme
// carries: magenta marks the selected aircraft and nothing else, cyan is a
// reading about the machine, green is valid or engaged, amber is a caution and
// red is a warning. Nothing here names a colour of its own.
//
// There are four views, which are two pictures times two amounts of
// furniture: flat or in perspective, with the chrome or with none of it. v
// cycles them and view.go is where the two questions are asked.
//
// Aircraft are coloured by altitude band or by operator, which is what the c
// key and --colour pick between. Airline colours come from pkg/airlines and
// are adapted to whichever field the palette draws on.
//
// The f key filters the traffic down to one entry of whichever legend that
// leaves on screen: one altitude band, or one operator and the aircraft with
// no operator at all. Every view asks the same predicate, so the scope, the
// rows, the centroid and the range all agree about what is on the field. See
// filter.go.
//
// The aircraft arrive through internal/source, which is the only thing that
// knows whether they came off a radio or were invented. Everything here works
// on a source.Frame and would not notice the difference.
//
// The scope's furniture is drawn on a background layer of its own and copied
// under each frame, so the rings, the labels, the airfields and the coastline
// cost one memmove per frame instead of being drawn again. The layer is
// redrawn when the canvas size, the range, the receiver position, the palette
// or one of the overlay toggles changes, and not otherwise.
//
// Minimal mode is the aircraft and their trails on the bare field, edge to
// edge, with no header, no key bar, no column and no furniture at all. The
// keys keep working: the airfield and shore toggles still change state while
// it is on, they simply have nothing to draw. The bare 3D view is the same
// idea tilted, and the two share one pair of overlay toggles.
//
// The bare 3D view can give its right quarter to the flight strip board, which
// j and --minimal-board switch. The board is the only place someone watching a
// big screen can read who an aeroplane is. See boardcolumn.go.
//
// Every size comes from the canvas bounds and the metrics of the face it is
// set in. A block that does not fit is dropped rather than drawn over its
// neighbour, so the same scene renders at 1280x720 on the panel and on a canvas
// of a few dozen pixels. A strip gives its fields up one at a time as the column
// narrows, in the order strips.go sets out. Below 640 pixels wide the right
// column goes altogether; below 320 pixels tall the labels go. A canvas 2160
// pixels tall or more draws every fixed size, the type and the thresholds at a
// whole multiple of the design size, which scale.go works out. The w key takes
// the column away at any width, which gives the scope and the 3D view the whole
// frame between the header and the softkeys.
//
// A Scene carries the selection, the range mode and the trail toggle, so it
// is not safe for concurrent use. The run loop calls Draw and Handle from one
// goroutine, which is the contract.
package radar

import (
	"image"
	"image/color"
	"math"
	"time"

	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/internal/theme"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/psf"
	"github.com/hyperized/uScope/pkg/runways"
	"github.com/hyperized/uScope/pkg/shore"
	"github.com/hyperized/uScope/pkg/sprite"
)

// Spacing, in pixels at the design size. These are the only fixed numbers in
// the scene; everything else comes from a font metric. Every one of them is
// multiplied by the layout's scale before it is drawn; see uiScale.
const (
	baseMargin    = 16
	marginDivisor = 8

	blockGap = 16
	rowLead  = 4

	// headerPadY is the air above and below the header band's tallest face,
	// and ruleHeight is the hairline under it.
	headerPadY = 6
	ruleHeight = 1

	// The softkeys along the bottom. Every key is one box holding its cap
	// letter and the word for what it does, the way the bottom row of a glass
	// panel works, so the bar reads as a strip of switches under the picture
	// rather than as a caption on it.
	//
	// keyPadX is the air inside the box at either end, keyPadY the air above
	// and below the type, keyCapGap the gap from the cap letter to its label,
	// and keyGap the gap on to the next box. keyEngagedHeight and
	// keyEngagedInset are the green bar that marks a setting that is on: two
	// pixels tall, held off the box's own sides so it reads as a light inside
	// the switch rather than as its bottom edge.
	keyPadX          = 4
	keyPadY          = 3
	keyCapGap        = 5
	keyGap           = 5
	keyEngagedHeight = 2
	keyEngagedInset  = 2

	// Letter spacing for the small all-caps labels. Terminus is tight at 6
	// pixels wide, and a tracked-out label reads as a heading rather than as
	// text someone forgot to finish.
	labelTracking  = 1
	headerTracking = 2
)

// The responsive thresholds. Below these the scene drops a whole block rather
// than shrinking it: a bitmap face has one design size, and scaling it down
// does not make small text, it makes unreadable text.
const (
	// minColumnWidth is the canvas width below which the right column goes
	// and the scope takes the whole frame.
	minColumnWidth = 640

	// minLabelHeight is the canvas height below which every small label goes:
	// the cardinal letters, the range numbers, the airport names.
	//
	// Both are logical pixels, multiplied by the layout's scale before they are
	// compared, so a canvas twice the size in both directions makes the decision
	// the smaller one makes.
	minLabelHeight = 320
)

// opaque is the alpha every colour the scene produces carries. The
// framebuffer has no alpha channel, so a translucent pixel would be flattened
// the moment it left the canvas.
const opaque = 0xFF

// Faces are the four console fonts the scene sets type in.
//
// A nil face is not an error: the block that would have used it skips itself,
// the same way a block that does not fit does. That is what lets the scene
// survive an 80x24 terminal of half blocks.
type Faces struct {
	Small    *psf.Font
	Body     *psf.Font
	BodyBold *psf.Font
	Large    *psf.Font
}

// BatteryReader is the part of a battery the header draws.
//
// It is two methods rather than uAirwaves' whole *battery.Status because that
// is all the scene reads, and because a test then hands over a struct of its
// own instead of a live poller. It is declared here, where it is consumed, for
// the same reason app.KeyHandler is declared in internal/app.
//
// An implementation is read on the draw path, so it has to be safe to call
// from the drawing goroutine while whatever fills it runs on another.
// uAirwaves' Status takes a mutex and satisfies that.
type BatteryReader interface {
	// GetPercentage is the charge left, 0 to 100, or negative when nothing has
	// been read yet.
	GetPercentage() int8

	// IsCharging reports whether the machine is on external power.
	IsCharging() bool
}

// Toggler is what the b key asks to flip the dongle's bias-tee.
//
// It is one method and it returns nothing, which is the whole design. Setting
// the bias-tee is a USB control transfer, and a dongle wedged by an unplug or
// a bus reset mid-write can take seconds to answer. Doing that on the
// goroutine that draws would freeze the scope; uAirwaves learned the same
// thing on its event loop and put the flip behind a worker there too.
//
// So an implementation returns at once and does the work somewhere else. It
// is also where the in-flight guard and the failure report belong: the scene
// has nothing useful to do with either, and a key that reports an error it
// cannot act on is a key that stutters.
//
// It is declared here, where it is consumed, for the same reason
// BatteryReader is.
type Toggler interface {
	// Toggle asks for the bias-tee to flip to whatever it is not. It must not
	// block: it is called from the key handler, between two frames.
	Toggle()
}

// Scene is the radar.
type Scene struct {
	faces      Faces
	pal        theme.Palette
	src        source.Source
	scopeRange *scope.Scope
	icon       *sprite.Bitmap
	now        func() time.Time

	// sunTheme is the auto theme: on when --theme auto or the l key asked the
	// sun to pick night or day. See autotheme.go.
	sunTheme autoTheme

	// daylight is the sun block's condition and times, shown in the header
	// and in the bare views' bar. See sunblock.go.
	daylight daylight

	// trail is how much of each aircraft's track is drawn, which the t key
	// cycles, and autoRange is what the r key toggles.
	trail     trailMode
	autoRange bool

	// zoom is how many increments inside the fitted range the fit lands,
	// from --zoom. It only means anything while autoRange is on, and it is
	// never cleared by a key: + and - turn auto off, which takes the fit and
	// the zoom on it out of the picture together, and r gives both back.
	zoom int

	// colour is what an aircraft's colour means, which the c key cycles.
	colour ColourMode

	// filter is which slice of the traffic is drawn, which the f key cycles.
	//
	// It follows the colour mode, because it is the legend with one entry
	// picked out of it: three altitude bands in one mode, the busiest
	// operators and OTHER in the other. Pressing c puts it back to filterAll
	// for the same reason. A filter holding an airline while the scope was
	// coloured by height would be a setting with nothing on screen to explain
	// it.
	filter filterState

	// airports is whether the airfield markers are drawn, which the a key
	// toggles.
	airports bool

	// shoreOn is whether the coastline is drawn, which the m key toggles, and
	// shoreSet is the data behind it. A nil set draws nothing whatever the
	// toggle says, which is the state on a run that was never handed the data.
	//
	// The toggle covers the water tint and the land fill as well as the
	// outlines. They are one picture rather than two overlays: a coastline
	// with no fill behind it says where a line is, and the fill is what says
	// which side of it is sea.
	shoreOn  bool
	shoreSet *shore.Set

	// The scratch the land fill projects into, all of it reused between
	// layer rebuilds so a fill costs no allocation once the buffers have
	// grown.
	//
	// The points of every ring in view go into one slice and each ring is
	// recorded as a span on it, because a span cannot be turned into a slice
	// while the slice it points into is still growing: a reallocation would
	// move the array out from under the earlier rings. landRings is resolved
	// from the spans once the last ring is in, which is the same two-step
	// pkg/shore's decoder uses for the same reason.
	landPoints []image.Point
	landSpans  []landSpan
	landRings  [][]image.Point

	// runways is whether the runways are drawn, and runwaySet the data behind
	// it. One switch covers every view, because a runway is part of the map
	// in all four and the stream that asks for it has nobody to press a key.
	// runwayScratch is what Set.Within copies into, reused so the tilted
	// views can ask on every frame without allocating.
	runways       bool
	runwaySet     *runways.Set
	runwayScratch []runways.Runway

	// land3 is the land the tilted ground fills from and coast3 the
	// coastlines drawn over it, each kept between frames with a box on the
	// floor beside every line. See cacheLines3.
	land3  lineCache3
	coast3 lineCache3

	// hazePoints holds the haze's circles on the canvas for one frame and
	// hazeRings each circle as a slice of it: the band edges the water is
	// filled between and the zones the land is coloured by. They are kept
	// apart from the land scratch because the land fill reads them while it
	// fills that.
	hazePoints []image.Point
	hazeRings  [][]image.Point

	// hazeReady says the circles in hazeRings were projected for the frame
	// being drawn, before the sky, so the ground need not project them
	// again; the ground clears it as it uses them. groundRows marks the rows
	// of the window the ground's water will cover edge to edge, which the
	// sky leaves alone. See groundRows3.
	hazeReady  bool
	groundRows []bool

	// sky is the tilted views' sky: the sun it was last worked out from and
	// the colours and rows that came to. See sky3d.go.
	sky sky3

	// shown is which of the four views is on screen, which the v key cycles
	// and --view picks the start of. The minimal, perspective and bare helpers
	// in view.go are how everything else asks.
	shown View

	// wide is whether the right column is off the frame and the picture has
	// the whole width between the header and the key bar, which the w key
	// toggles.
	//
	// It starts off. The column is where the selected flight, the rows and the
	// legend are read, and a scope that opened without them would be one whose
	// numbers an operator had to go looking for. No flag carries it either:
	// hiding the figures is something you do while looking at the scope,
	// not something you decide before the program starts.
	//
	// Minimal has no column, so the flag changes nothing there and the w key
	// is not bound while it is on screen. See toggleWide.
	wide bool

	// minimalShore and minimalAirports are minimal mode's own copies of the
	// two overlay toggles, and they are what m and a flip while it is on.
	//
	// Both start off, so minimal opens on a bare field, which is what it is
	// for, unless Settings asked otherwise (--minimal-shore and
	// --minimal-airports). They are separate from shoreOn and airports rather than shared
	// because the two views want opposite defaults: the scope is a map with
	// aircraft on it and minimal is aircraft with nothing behind them, so a
	// shared pair would mean every trip into minimal started by turning two
	// things off and every trip back started by turning them on again.
	minimalShore    bool
	minimalAirports bool

	// minimalBar is whether the bare views carry their thin bar across the
	// top, which h flips there. It starts off for the reason the pair above
	// does: a bare view opens bare. See bar.go.
	minimalBar bool

	// board is whether the bare 3D view gives its right quarter to the flight
	// strip board, which j flips there. It starts off for the reason
	// minimalBar does. See boardcolumn.go.
	board bool

	// approach is whether the bare 3D view carries the approach strip, and
	// approachDots and approachLabels the frame's dots and the places their
	// labels took, kept here so a frame of them reaches the heap never. See
	// approach.go.
	approach       bool
	approachDots   approachDots
	approachLabels approachLabels

	// overlay is whether the bare 3D view carries the window overlay: the
	// clock, the caption and the hourly count set over the picture. caption
	// is the aircraft the caption is on, and captionStarted says a frame has
	// been drawn with the overlay, so the first one can come up without a
	// fade. captionView is what the 3D view drew this frame's aircraft
	// through, for the ring around the captioned one. See window.go.
	overlay        bool
	caption        caption
	captionStarted bool
	captionView    captionView

	// keyPressAt is the render clock at the last key press in a bare view,
	// and keyPressed says there has been one. Both are written by Handle and
	// read by Draw, which take turns on the run loop's goroutine. See
	// keyBarRevealed.
	keyPressAt time.Duration
	keyPressed bool

	// Minimal mode's own projection centre and the glide that moves it, all
	// of it inert while recentre is zero. recentre is the cadence --recenter
	// asked for. centre is where minimal mode projects from on this frame;
	// glideFrom and glideTo are the ends of the move in progress and glideAt
	// the elapsed reading it started at. lastFit is the frame clock the last
	// centring happened on, which is what the cadence is measured against,
	// and haveCentre separates "nothing chosen yet" from "centred on the
	// equator".
	//
	// follow.go works all of it out. It lives on the Scene rather than in a
	// struct of its own because the draw path has to reach it without an
	// allocation, and because it is state of the same kind as the toggles
	// above it.
	recentre   time.Duration
	centre     geo
	glideFrom  geo
	glideTo    geo
	glideAt    time.Duration
	gliding    bool
	haveCentre bool
	lastFit    time.Time

	// The background layer: everything on the scope that does not move
	// between frames, kept on a canvas of its own and copied under each frame
	// rather than drawn again. layerRuns counts how many times it has been
	// drawn, which is what lets a test prove it is not once per frame.
	layer     *canvas.Canvas
	layerKey  layerKey
	layerRuns int

	// clip is the 3D view's own window onto the frame: a canvas sharing the
	// frame's pixels but bounded by the scope box, so a bowl taller than the
	// box or an envelope wider than the range is cut at the edge instead of
	// being drawn across the column beside it. clipOf and clipBox are what it
	// was built for, so it is rebuilt when the canvas or the box moves and not
	// once per frame.
	clip    *canvas.Canvas
	clipOf  *canvas.Canvas
	clipBox image.Rectangle

	// posed is the 3D view's scratch for one aircraft's model: where each of
	// its vertices landed on the canvas and which way round it is to the
	// camera. It is a field for the reason the format buffers below are, and
	// one is enough because an aircraft is projected, drawn and done with
	// before the next one is started.
	posed posed

	// light is whether the palette draws on a light field. It is kept beside
	// the palette rather than worked out per aircraft because an airline's
	// colour is adapted once per draw call and the answer cannot change
	// between two of them.
	light bool

	// look is which of the four looks the scene is drawing in, copied off
	// the palette by SetPalette. Only the K softkey reads it, and it is kept
	// here for the reason light is: the answer is fixed for the whole frame,
	// and asking the palette once is cheaper than asking it per cap.
	look theme.Look

	// The 3D view's camera. azimuth and elevation are in degrees, and
	// azimuth is where the last keypress left it rather than where the camera
	// is pointing now: orbiting winds it forward from azimuthAt, which is the
	// render clock the current revolution started on. elapsed is the reading
	// the last drawn frame was given, and it is here because a key press
	// arrives between two frames and has to freeze the orbit where the picture
	// actually is.
	azimuth   float64
	elevation float64
	azimuthAt time.Duration
	elapsed   time.Duration
	orbiting  bool

	// stars is whether the tilted views' night sky carries its star field,
	// which the z key toggles. It starts on: the field is what lets a camera
	// that turns once every two minutes be seen to turn at all.
	stars bool

	// lights is when the aircraft carry their exterior lights, which the s
	// key cycles, one of the three spellings once Apply has run and the zero
	// value, read as off, before it. flashFrom is the render clock the frame
	// before this one was drawn at. The strobes and the beacon are lit by
	// what happened between the two readings rather than at the instant of
	// either; see flashLit.
	lights    LightsMode
	flashFrom time.Duration

	// corridors is whether the lost tracks are drawn as the corridor
	// exposure, which the u key toggles, and exposure what the last frame
	// carried for it, copied off the frame in Draw the way the bias-tee bits
	// are so the background layer can draw from it without being handed the
	// frame.
	corridors bool

	// airways is whether the exposure carries the high airways.
	airways  bool
	exposure exposure

	// The tubes' scratch, kept so a frame that draws them allocates nothing
	// once the largest picture so far has been drawn. tubeLeft, tubeRight and
	// tubeCentre are one run of a flat band and tubeRing the band's outline.
	// tubePoints, tubePatches, tubeGroups and tubeOrders are a tilted
	// frame's face outlines, the faces, the stretches of tube they make up and
	// the order those are painted in; tubeUnder and tubeOver are the lines a
	// stretch paints under and over its near wall, and tubeLines the
	// centrelines painted after everything. tubeRings is the one-ring list
	// BlendPolygon is handed.
	tubeLeft    []image.Point
	tubeRight   []image.Point
	tubeCentre  [][2]float64
	tubeRing    []image.Point
	tubeRings   [1][]image.Point
	tubePoints  []image.Point
	tubePatches []tubePatch
	tubeGroups  []tubeGroup
	tubeOrders  []tubeOrder
	tubeUnder   []tubeLine
	tubeOver    []tubeLine
	tubeLines   []tubeLine

	// envelope is whether the receiving envelope is drawn, which the e key
	// toggles. It starts on: the envelope is most of the reason the view
	// exists, and a 3D scope without it is a tilted scope.
	envelope bool

	// exaggerate is how far altitude is stretched into height, which
	// --exaggerate sets. See DefaultExaggerate for why it is not 1.
	exaggerate float64

	// counts is the legend's per-frame operator tally in airline mode. It is a
	// field rather than a local so the table it holds outlives the frame that
	// filled it and the draw path never allocates one.
	counts tally

	// seen is what the filter's dead band and the fade-in remember about
	// each aircraft from one frame to the next. See coast.go.
	seen seenTable

	// rangeLabelRects and rangeLabelCount are where the background layer put
	// its range labels the last time it drew them, so the airport overlay
	// drawn right after it can skip a marker that would sit on top of one.
	// Both are reset and refilled at the start of every drawRings call rather
	// than grown into, which is what keeps a fixed array the right container
	// for them: ringCount never draws more than three, so three is all the
	// room they ever need.
	rangeLabelRects [ringCount]image.Rectangle
	rangeLabelCount int

	// battery is what the header's indicator reads, or nil on a machine with
	// no battery to read. Nil is the normal state on a desktop, so it is a
	// state rather than a failure and nothing is drawn for it.
	battery BatteryReader

	// biasTee is what the b key flips, or nil on a run nobody wired one to,
	// which is every run that is not driving the radio itself.
	biasTee Toggler

	// biasSupported and biasEnabled are the last frame's bias-tee, copied out
	// of it in Draw the way elapsed is.
	//
	// They are read off the frame rather than out of the source because the
	// key bar draws the cap and the key handler reads the same two bits, and
	// neither may reach through the seam: the answer would be a USB transfer
	// on the draw path in one case and on the key path in the other. The
	// source caches the pair and the frame carries the cache.
	//
	// A b press before the first frame therefore does nothing. That is the
	// right way round: until a frame has arrived nothing knows whether there
	// is a dongle to talk to.
	biasSupported bool
	biasEnabled   bool

	// The selection is keyed by ICAO so it survives the list being re-sorted
	// when an aircraft overtakes another. selIndex and icaos are what the
	// n and p keys step through, refreshed from the list every frame.
	selICAO  string
	selIndex int
	icaos    []string

	// groups is icaos sorted into the IN, OUT and OTHER sections corridor
	// colouring lists them in. See groups.go.
	groups groupIndex

	// pinned says the operator chose this aircraft. Until they do, the
	// selection follows the nearest contact rather than sticking to whichever
	// aeroplane happened to be first in the list when the program started.
	// n, p, Up and Down pin it; Esc lets go again.
	pinned bool

	// selHidden says the pinned aircraft is still flying but the filter is
	// keeping it off the field.
	//
	// The pin holds through it: an operator who chose an aeroplane and then
	// narrowed the filter has not unchosen it, and the choice has to survive
	// the filter being widened again. The card says so with a tag rather than
	// going blank, because a panel about an aircraft nothing on screen shows
	// needs to explain itself.
	selHidden bool

	// The scratch buffers every number in the scene is formatted into.
	// Reusing them is what keeps the draw path free of allocations; the note
	// at the top of format.go explains why they are byte arrays and not
	// strings. digits holds one plain number, grouped the same number with
	// thousands separators, coords one half of a position, and clock the
	// header's time, appended by time.AppendFormat because Time.Format
	// allocates a string on every frame.
	digits  [32]byte
	grouped [40]byte
	coords  [24]byte
	clock   [16]byte

	// rec records each frame and replays it in bands on drawWorkers
	// goroutines cut into drawBands bands. It is nil with one worker, which
	// leaves Draw exactly the serial path it always was. The three sit at
	// the end so the fields the frame reads keep the places they had.
	rec         *canvas.Recorder
	drawWorkers int
	drawBands   int
}

// Option adjusts a Scene at construction.
type Option func(*Scene)

// WithPalette replaces the colours at construction.
func WithPalette(pal theme.Palette) Option {
	return func(s *Scene) { s.SetPalette(pal) }
}

// SetPalette replaces the colours on a scene that is already built. This is
// what the l key uses to cycle the theme at run time: internal/app calls it
// on every scene that implements it, not only the one on screen, so
// switching scenes later still shows the theme that was chosen.
//
// It takes the light-field flag and the look off the palette rather than being
// told either separately. One setter means the three can never disagree: a
// scene told its look by one path and its colours by another would sooner or
// later draw one look under the other one's cap. theme.Palette answers Light
// by measuring its own field and carries the look it belongs to, so both
// answers come from the thing being drawn with.
func (s *Scene) SetPalette(pal theme.Palette) {
	s.pal = pal
	s.light = pal.Light()
	s.look = pal.Look
}

// WithColour picks what an aircraft's colour means at construction.
func WithColour(mode ColourMode) Option {
	return func(s *Scene) { s.colour = mode }
}

// WithClock replaces the fallback clock. It is only consulted when the source
// hands back a frame with no timestamp on it, which a real source never does.
// A nil function leaves time.Now in place.
func WithClock(now func() time.Time) Option {
	return func(s *Scene) {
		if now != nil {
			s.now = now
		}
	}
}

// WithBattery wires the header's battery indicator to a reader.
//
// Without it the header has no indicator at all, which is the right answer on
// a machine with no battery: an empty glyph would say the battery is flat.
func WithBattery(reader BatteryReader) Option {
	return func(s *Scene) { s.battery = reader }
}

// WithBiasTee wires the b key to whatever flips the dongle's LNA power.
//
// Without it the key does nothing and the cap is never drawn, which is the
// right answer for a run with no radio behind it. The cap also stays away
// when a toggler is wired but the frame says the source does not support one:
// internal/app wires the same toggler whichever source was chosen, and the
// source is what knows whether there is a dongle.
func WithBiasTee(toggler Toggler) Option {
	return func(s *Scene) { s.biasTee = toggler }
}

// WithShore supplies the coastlines the scope draws under everything else.
//
// Without it, or with a nil set, no shore is drawn however the toggle and the
// flag are set. That is a run that was never handed the data rather than a
// failure, so there is nothing to report and nothing to refuse: the rest of
// the scope is unaffected.
func WithShore(set *shore.Set) Option {
	return func(s *Scene) { s.shoreSet = set }
}

// WithRunways supplies the runways the scope draws when Settings.Runways is
// on. Without it, or with a nil set, none are drawn, for the reason WithShore
// gives for the coast.
func WithRunways(set *runways.Set) Option {
	return func(s *Scene) { s.runwaySet = set }
}

// WithSprite replaces the aircraft silhouette. A nil bitmap leaves the
// built-in one alone.
func WithSprite(icon *sprite.Bitmap) Option {
	return func(s *Scene) {
		if icon != nil {
			s.icon = icon
		}
	}
}

// New builds the radar around its four faces, its data and its range control.
//
// Those three are parameters rather than options because a radar without them
// has nothing to draw; the options are the things that have a useful default.
// Auto range, the airfield markers and the shore all start on, the trails
// start on trailLong and the colour mode on altitude, which is the state the
// scope is most useful in when nobody has touched a key yet. The view starts on the scope: the
// other three are views to switch to, not ones to explain on first sight. The
// camera starts orbiting with its envelope drawn, because a 3D view arrived at
// by pressing v once should be doing the thing it was added for.
func New(faces Faces, src source.Source, scopeRange *scope.Scope, opts ...Option) *Scene {
	scene := &Scene{
		faces:      faces,
		src:        src,
		scopeRange: scopeRange,
		icon:       sprite.Airplane(),
		now:        time.Now,
		trail:      trailLong,
		autoRange:  true,
		airports:   true,
		shoreOn:    true,
		colour:     ColourAltitude,
		selIndex:   -1,
		shown:      ViewScope,
		elevation:  defaultElevation,
		orbiting:   true,
		envelope:   true,
		stars:      true,
		corridors:  true,
		exaggerate: DefaultExaggerate,

		drawWorkers: 1,
		drawBands:   canvas.DefaultBands,
	}

	// The starting palette goes in through the setter rather than into the
	// literal above, so the three fields it keeps in step are set the one way
	// they are ever set. A literal that assigned pal on its own would leave
	// the look and the light flag on their zero values, and a scene nobody
	// passed WithPalette would draw glass night under a cap that had never
	// been told which look it was naming.
	scene.SetPalette(theme.Night)

	for _, opt := range opts {
		opt(scene)
	}

	if scene.drawWorkers > 1 {
		scene.rec = canvas.NewRecorder(canvas.WithWorkers(scene.drawWorkers), canvas.WithBands(scene.drawBands))
	}

	return scene
}

// layout is the frame carved into blocks, worked out once per Draw.
//
// The key bar takes its room off the bottom and the header off the top,
// because both belong to an edge whatever else is on screen. What is left is
// split into the scope, which is square and as large as the height allows,
// and the column beside it.
type layout struct {
	dst    *canvas.Canvas
	scope  image.Rectangle
	column image.Rectangle
	left   int
	right  int
	top    int
	bottom int
	labels bool

	// wide is the w key's answer, copied out of the scene so split can carve
	// the frame without reaching back for it. The background layer measures
	// through the same function, which is what keeps the rings it draws under
	// the aircraft Draw puts on top of them.
	wide bool

	// scale is how many canvas pixels one of the layout's own pixels is, which
	// uiScale works out from the canvas. Every fixed size in the scene is
	// multiplied by it through unit and px, and so is every glyph. Zero reads
	// as one, so a layout written out as a literal draws at the design size.
	scale int
}

// Draw paints one frame.
//
// Everything on screen comes from the data and the clock in the frame. What
// elapsed is read for is animation rather than reading: minimal mode's glide,
// the orbit, the lights' flashes, the key bar's hold and a new aircraft's
// fade-in all have to advance
// once per drawn frame whatever the feed is doing, and the run loop's own
// clock is the only thing that measures that.
//
// With WithDrawWorkers above one the frame is recorded and replayed in bands
// on the scene's crew, and Draw returns only once every band is painted, so
// the canvas is complete and free to hand on when it does.
func (s *Scene) Draw(dst *canvas.Canvas, elapsed time.Duration) {
	if s.rec != nil {
		s.rec.Begin(dst)
		defer s.rec.End()
	}

	frame := s.src.Frame()
	if frame.Now.IsZero() {
		frame.Now = s.now()
	}

	// First, so a palette the sun changes is the one every layer below is
	// keyed and drawn on, the key cap included.
	s.resolveTheme(frame)
	s.resolveSky(frame)
	s.resolveDaylight(frame)

	// Kept for the camera keys, which arrive between two frames and have to
	// know where the orbit had got to when the last one was drawn. The reading
	// it replaces is what the lights measure this frame's interval from.
	s.flashFrom = s.elapsed
	s.elapsed = elapsed
	s.seen.begin(elapsed)

	// Same reason: the b key arrives between two frames and decides what to
	// ask for from the state the last one carried.
	s.biasSupported, s.biasEnabled = frame.BiasTee.Supported, frame.BiasTee.Enabled
	s.exposure = exposure{
		trails:          frame.Ghosts,
		generation:      frame.GhostGeneration,
		routes:          frame.Routes,
		routeGeneration: frame.RouteGeneration,
		airways:         frame.Airways,
		corridors:       frame.Corridors,
		now:             frame.Now,
	}

	// The operator tally is counted before anything is drawn, because in
	// airline mode the filter is one of its entries and everything below has
	// to agree about which. See countOperators.
	s.countOperators(frame)

	s.syncSelection(frame)

	// Minimal mode following the traffic fits its own range, around the
	// centroid and at the cadence rather than around the receiver and on
	// every frame. Running both would have the two pull against each other
	// once a frame, which is exactly the breathing the cadence is for.
	if s.following() {
		s.follow(frame, elapsed)
	} else {
		s.fitRange(frame)
	}

	// The field, the rings, the labels, the home marker, the airports and the
	// shore all come from the background layer, which is redrawn only when
	// something it depends on moves. Everything below is what changes.
	s.paintBackground(dst, frame)

	// The layout is a local whose address is handed down rather than a value
	// returned by pointer, because a pointer returned from newLayout escapes
	// to the heap and that is the one allocation a frame would otherwise make.
	lay := s.newLayout(dst)

	// A bare view is the aircraft and nothing else, edge to edge. It skips the
	// three blocks that would take room off the canvas, so the traffic gets
	// the whole frame rather than the square the column left behind. The scope
	// box is the canvas itself, less the bar when there is one and less the
	// board's column when the bare 3D view has one, and both bare views centre
	// their picture in what is left.
	//
	// The bar, when h has put it there, takes its height off the top of the
	// scope box rather than being painted over the picture, so the sky's
	// horizon and the centre of the projection move down with everything
	// else. It is drawn after the picture all the same: the flat view's
	// aircraft are not clipped to the box, and a sprite near the top edge
	// would otherwise sit on the band. The key bar a press reveals is the
	// other way round; see drawRevealedKeyBar.
	if s.bare() {
		bar := s.barHeight(&lay)
		lay.scope = belowBar(lay.dst.Bounds(), bar)
		column := s.carveBoard(&lay)
		s.drawScope(&lay, frame, elapsed)
		s.drawBoardColumn(&lay, frame, column)
		s.drawWindow(&lay, frame, elapsed)
		s.drawApproach(&lay, frame)
		s.drawBar(&lay, frame, bar)
		s.drawRevealedKeyBar(&lay, elapsed)

		return
	}

	s.drawKeyBar(&lay)
	s.drawHeader(&lay, frame)
	lay.split()
	s.drawScope(&lay, frame, elapsed)
	s.drawColumn(&lay, frame)
}

// drawScope paints whatever the scope box holds in the view on screen: the
// flat picture, or the perspective one.
//
// It is the seam the four views meet at. Which picture is drawn is one
// question and how much furniture surrounds it is another, so the two bare
// views come through here as well, with the box set to the whole canvas.
func (s *Scene) drawScope(lay *layout, frame source.Frame, elapsed time.Duration) {
	if s.perspective() {
		s.draw3D(lay, frame, elapsed)

		return
	}

	s.drawTraffic(lay, frame)
}

// newLayout measures the frame and takes the margin out of it.
//
// The margin is an eighth of the short edge up to 16 design pixels, so a small
// canvas is not all border. Taking an eighth also means two margins can never take
// more than a quarter of the width, so the box left over is always at least a
// pixel wide and there is nothing to guard against.
func (s *Scene) newLayout(dst *canvas.Canvas) layout {
	bounds := dst.Bounds()
	scale := uiScale(bounds)
	margin := min(baseMargin*scale, min(bounds.Dx(), bounds.Dy())/marginDivisor)

	return layout{
		dst:    dst,
		left:   bounds.Min.X + margin,
		right:  bounds.Max.X - margin,
		top:    bounds.Min.Y + margin,
		bottom: bounds.Max.Y - margin,
		labels: bounds.Dy() >= minLabelHeight*scale,
		wide:   s.wide,
		scale:  scale,
	}
}

// split divides what the header and the key bar left into the scope square
// and the column beside it.
//
// The scope is square because a range ring has to be a circle; a scope
// stretched to fill an oblong box would put the same number of nautical miles
// at different pixel distances depending on the bearing.
//
// The w key is the one case where the box is not square. There is no column
// beside it to leave room for, so the box is everything and the two views make
// their own use of it: the flat scope puts the same circle in the middle of
// it, the perspective one fills it.
func (l *layout) split() {
	width, height := l.right-l.left, l.bottom-l.top
	if width <= 0 || height <= 0 {
		return
	}

	// A wide scope takes the whole box and leaves no column, which is what the
	// w key asks for. The flat view draws the same rings in it: geometry sizes
	// them by the box's short edge, which is still the height, and centres
	// them in it, so the ring keeps the radius it had and moves to the middle
	// of the frame. The 3D view frames its camera on the box's width and
	// genuinely grows with it.
	if l.wide {
		l.scope = image.Rect(l.left, l.top, l.right, l.bottom)

		return
	}

	side := min(width, height)

	// Narrow canvases lose the column. Two half-width blocks side by side are
	// worse than one that works. With nothing beside it the scope is centred
	// in what is left, because a square pinned to the left edge of a wide box
	// reads as a mistake.
	if l.dst.Bounds().Dx() < l.px(minColumnWidth) {
		left := l.left + (width-side)/2
		l.scope = image.Rect(left, l.top, left+side, l.top+side)

		return
	}

	l.scope = image.Rect(l.left, l.top, l.left+side, l.top+side)
	l.column = image.Rect(l.scope.Max.X+l.px(blockGap), l.top, l.right, l.bottom)

	if l.column.Dx() <= 0 {
		l.column = image.Rectangle{}
	}
}

// fits reports whether a block of this height still has room at the top.
func (l *layout) fits(height int) bool { return l.top+height <= l.bottom }

// bandColour picks an aircraft's colour from its altitude.
//
// An altitude of zero means nobody has decoded one yet, not sea level: a
// Snapshot starts at zero and stays there until an altitude message arrives.
// Those are drawn muted so they read as "unknown" rather than as "very low".
//
// The boundaries live in bandOf rather than here, because the f key selects a
// band and this paints one. Two copies of the same three thresholds would be
// two chances for the colour on the scope and the filter hiding it to
// disagree.
func (s *Scene) bandColour(altitude float64) color.RGBA {
	switch bandOf(altitude) {
	case bandLow:
		return s.pal.AltLow
	case bandMid:
		return s.pal.AltMid
	case bandHigh:
		return s.pal.AltHigh
	case bandUnknown:
		fallthrough
	default:
		return s.pal.Muted
	}
}

// fade mixes a colour towards the field by alpha, where 1 is the colour
// itself and 0 is the field.
//
// Trails fade this way rather than through the canvas alpha channel because
// the scope is a near-uniform field: mixing once per segment and drawing the
// result solid gives the same picture as compositing every pixel, and costs
// one blend instead of hundreds.
func (s *Scene) fade(col color.RGBA, alpha float64) color.RGBA {
	return color.RGBA{
		R: mix(s.pal.Field.R, col.R, alpha),
		G: mix(s.pal.Field.G, col.G, alpha),
		B: mix(s.pal.Field.B, col.B, alpha),
		A: opaque,
	}
}

// mix interpolates one channel between the field and the ink, where an alpha
// of 1 is all ink and 0 is all field.
//
// The clamp lives here rather than in fade so mix is safe whatever it is
// handed. NaN is folded to the field explicitly rather than left to the
// clamp, because min and max propagate a NaN instead of pinning it, and
// converting a NaN to uint8 is undefined in the spec: one bad alpha would
// otherwise produce whatever the compiler felt like that day. Once alpha is
// in range the result cannot leave the byte, so there is nothing to clamp on
// the way out.
func mix(field, ink uint8, alpha float64) uint8 {
	if math.IsNaN(alpha) {
		return field
	}

	clamped := min(max(alpha, 0), 1)

	return uint8(math.Round(float64(field) + (float64(ink)-float64(field))*clamped)) //nolint:gosec // in range.
}
