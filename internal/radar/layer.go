package radar

import (
	"math"

	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/internal/theme"
	"github.com/hyperized/uScope/pkg/canvas"
)

// The layer key's tolerances.
const (
	// fixPrecision is the grid the receiver position is snapped to before it
	// goes into the key: 1e-4 degrees, about eleven metres.
	//
	// A self-locate estimate moves in its last decimal on every frame. Without
	// the rounding the layer would be redrawn for eleven metres of imaginary
	// movement, which is the whole cost the layer exists to avoid.
	fixPrecision = 1e4

	// maxDegrees bounds a coordinate before it is converted to an integer.
	// Latitude and longitude both fit inside it with room to spare.
	maxDegrees = 360
)

// layerKey is everything the background layer's picture depends on.
//
// It is compared whole with ==, so every field has to be comparable and the
// list has to be complete: a setting that changes the picture and is missing
// here would leave a stale layer on screen until something else moved.
type layerKey struct {
	width    int
	height   int
	rangeNm  float64
	lat      int64
	lon      int64
	palette  theme.Palette
	shore    bool
	airports bool
	fix      source.FixMode

	// doubtNm is the estimate's radius as the home marker draws it, and zero
	// in every other fix mode. It is in the key because the home marker's ring is drawn at
	// that radius while the position is an estimate, and the self-locator
	// tightens or widens it as observations come in without the position
	// itself moving off its snapped grid. Gated on the mode so a stale radius
	// carried on a GPS fix cannot rebuild a layer that draws nothing with it.
	doubtNm float64

	// auto is in the key because the outer ring's label opens with AUTO while
	// auto range is on. Toggling r on a still scope changes no other field, so
	// without this the word would appear only once something else moved.
	auto bool

	// view is in the key because v changes the whole picture behind the
	// aircraft: the same canvas size, range and palette draw rings and a home
	// marker in one view and two overlays around a different centre in the
	// other. Neither 3D view builds a key at all, for the reason layerless
	// gives.
	view View

	// wide is in the key because w moves the rings. The scope box grows from a
	// square beside the column to the whole width, and geometry centres the
	// rings in whatever box it is handed, so the same canvas size, range and
	// palette draw the same circle around a different point. Without this the
	// layer would keep the old centre until something else moved and the
	// aircraft, which are measured afresh every frame, would sit beside their
	// own rings.
	wide bool

	// bar is in the key because the bare view's bar moves the centre of the
	// projection down by its height, and the shore in the layer has to move
	// with the aircraft drawn over it.
	bar bool

	// centreLat and centreLon are minimal mode's own projection centre,
	// snapped onto the same grid the receiver's position is.
	//
	// The centre moves on its own, without a key being pressed, which is what
	// makes it the one field here that has to be read every frame. A glide
	// does rebuild the layer once per frame for its two seconds, and there is
	// nothing to be done about that: the shore genuinely is somewhere else on
	// each of those frames.
	centreLat int64
	centreLon int64

	// exposure is whether the corridors are drawn, and corridors what they
	// were drawn from; see exposureKey. The generations and the minute tick
	// are what let the picture fade with nobody touching a key.
	exposure  bool
	corridors exposureKey

	// runways is whether the runways are on the layer. The set behind them
	// never changes after New, so the switch is all the key needs.
	runways bool
}

// paintBackground puts the background layer under the frame, redrawing it
// first if anything it depends on has moved.
//
// The copy is one memmove over the pixel slice. Redrawing the rings, the
// labels, the airports and a few thousand shore segments instead would be the
// most expensive thing in the frame, and none of it changes between two frames
// that share a key.
func (s *Scene) paintBackground(dst *canvas.Canvas, frame source.Frame) {
	if s.layerless() {
		s.layer = nil

		// The bare tilted view's sky is its clear; see skyClears.
		if !s.skyClears() {
			dst.Clear(s.pal.Field)
		}

		return
	}

	key := s.layerKeyFor(dst, frame)
	if s.layer == nil || s.layerKey != key {
		s.renderLayer(dst, key, frame)
	}

	copy(dst.Image().Pix, s.layer.Image().Pix)
}

// layerless reports whether the view on screen draws straight into the frame
// rather than over a cached background.
//
// Three of the four do, for two different reasons. Minimal with both its
// overlays, the runways and the corridor exposure off has nothing behind the aircraft but
// the field, so holding a second canvas the size of the first to keep one
// colour in would be waste; turn any of them on and it wants the layer like
// any other view, because a few thousand shore segments are not something to
// draw thirty times a second.
// Neither 3D view can cache anything at all: the camera moves on every frame
// the orbit is running, so a layer would be rebuilt on each one and cost the
// same drawing plus a copy of the whole canvas on top.
func (s *Scene) layerless() bool {
	if s.perspective() {
		return true
	}

	return s.minimal() && !s.shoreDrawn() && !s.airportsDrawn() && !s.exposureDrawn() && !s.runwaysDrawn()
}

// layerKeyFor reads the current state of everything the layer depends on.
func (s *Scene) layerKeyFor(dst *canvas.Canvas, frame source.Frame) layerKey {
	bounds := dst.Bounds()

	return layerKey{
		width:    bounds.Dx(),
		height:   bounds.Dy(),
		rangeNm:  s.scopeRange.GetCurrent(),
		lat:      snap(frame.Receiver.Latitude),
		lon:      snap(frame.Receiver.Longitude),
		palette:  s.pal,
		shore:    s.shoreDrawn(),
		airports: s.airportsDrawn(),
		fix:      frame.Receiver.Mode,
		doubtNm:  doubtNm(frame.Receiver),
		auto:     s.autoRange,

		view:      s.shown,
		wide:      s.wide,
		bar:       s.barShown(),
		centreLat: snap(s.centre.lat),
		centreLon: snap(s.centre.lon),

		exposure:  s.exposureDrawn(),
		corridors: s.exposureKey(),

		runways: s.runwaysDrawn(),
	}
}

// renderLayer draws the background afresh.
//
// It carves the frame exactly the way Draw does, taking the key bar off the
// bottom and the header off the top before splitting what is left, because the
// rings it draws have to land under the aircraft Draw puts on top of them. The
// two measure rather than share a layout, so neither can be handed one the
// other has already spent.
func (s *Scene) renderLayer(dst *canvas.Canvas, key layerKey, frame source.Frame) {
	bounds := dst.Bounds()
	if s.layer == nil || s.layer.Bounds() != bounds {
		// A canvas the size of another canvas cannot fail. canvas.New refuses
		// only a dimension of zero or less, and dst came from that same
		// constructor, so its bounds are positive by construction.
		s.layer, _ = canvas.New(bounds.Dx(), bounds.Dy()) //nolint:errcheck // see above.
	}

	s.layer.Clear(s.pal.Field)

	lay := s.newLayout(s.layer)

	// A bare view takes the whole canvas less its bar, so there is no key bar
	// or header to make room for and nothing to split off for a column. The
	// box is the one Draw hands measureMinimal, which is what keeps the shore
	// in the layer under the aircraft drawn over it. Only the flat bare view
	// gets this far: the tilted one is layerless.
	if s.bare() {
		lay.scope = belowBar(bounds, s.barHeight(&lay))
	} else {
		lay.bottom -= s.keyBarHeight(&lay)
		lay.top += s.headerHeight(&lay)
		lay.split()
	}

	s.drawField(&lay, frame)

	s.layerKey = key
	s.layerRuns++
}

// doubtNm is the radius the key carries: the receiver's own DoubtNm while the
// position is an estimate, and zero otherwise.
func doubtNm(receiver source.Receiver) float64 {
	if receiver.Mode != source.FixEstimated {
		return 0
	}

	return receiver.DoubtNm()
}

// snap rounds a coordinate onto the grid the layer key compares on.
//
// A NaN folds to zero rather than being converted. Converting a NaN to an
// integer is undefined in the spec, and a key field that compared unequal to
// itself would rebuild the layer on every frame for as long as the bad
// coordinate lasted.
func snap(degrees float64) int64 {
	if math.IsNaN(degrees) {
		return 0
	}

	return int64(math.Round(min(max(degrees, -maxDegrees), maxDegrees) * fixPrecision))
}
