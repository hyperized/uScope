package radar

import (
	"image/color"
	"math"

	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/runways"
)

// The runways' measurements, in design pixels, so they grow with the layout's
// scale the way every other stroke does.
const (
	// runwayFloorPx is the narrowest a runway is drawn. A runway is 45 to 60
	// metres wide, which is under a pixel at every range the stream uses, so
	// without a floor the width to scale would round to a hairline and the
	// strip would read as one more coastline.
	runwayFloorPx = 2

	// runwayMinPx is the shortest a runway has to come out on screen to be
	// drawn at all. Under twice its own floor width it is a dot, and a field
	// of dots says nothing about which way anybody lands.
	runwayMinPx = 2 * runwayFloorPx

	// runwayMiddle is the share of the way along a runway its middle is.
	runwayMiddle = 0.5
)

// runwaysDrawn reports whether the runways are on: switched on, and handed
// the data to draw them from.
func (s *Scene) runwaysDrawn() bool { return s.runways && s.runwaySet != nil }

// runwayInk is the colour a runway is drawn in. It is the airfield label's
// ink rather than a palette entry of its own: a runway is part of the
// airfield, it has to read on the light vector ground as well as the dark
// one, and Muted is the quietest colour that does on every palette while
// staying well under the aircraft.
func (s *Scene) runwayInk() color.RGBA { return s.pal.Muted }

// runwayWeight is the stroke width a runway is drawn at: its published width
// to scale at pxPerNm, floored so it stays visible. A runway with no width in
// the data gets the floor.
func runwayWeight(widthFt int, pxPerNm float64, floor int) int {
	scaled := float64(widthFt) / ftPerNm * pxPerNm

	return max(floor, int(math.Round(scaled)))
}

// queryRunways fills the Scene's scratch with the runways inside reachNm of
// the origin and returns them.
//
// The box is a square around a circle, so it asks for a little more than is
// on screen and the caller's own test throws the rest away. Longitude is
// widened by the cosine of the latitude for the reason drawShore widens it.
func (s *Scene) queryRunways(origin geo, cosLat0, reachNm float64) []runways.Runway {
	latSpan := reachNm / nmPerDegree
	lonSpan := latSpan / max(cosLat0, minCosLat)

	s.runwayScratch = s.runwaySet.Within(
		origin.lat-latSpan, origin.lat+latSpan,
		origin.lon-lonSpan, origin.lon+lonSpan,
		s.runwayScratch[:0],
	)

	return s.runwayScratch
}

// drawRunways puts the runways on the flat views' ground, each a straight
// stroke between its two thresholds, clipped to the edge of the picture the
// way the coastline is.
//
// It runs on the background layer, so the cost is paid on a rebuild and a
// steady frame pays nothing. The box and the circle come off the projection
// rather than the receiver, for the reason drawShore gives: minimal projects
// around its own centre and reaches to the canvas corner.
func (s *Scene) drawRunways(lay *layout, view scopeFrame) {
	if !s.runwaysDrawn() {
		return
	}

	proj := view.proj
	ring := circle{
		centerX: float64(view.geom.centerX),
		centerY: float64(view.geom.centerY),
		radius:  proj.limitNm * proj.scale,
	}

	ink := s.runwayInk()
	floor, shortest := lay.px(runwayFloorPx), float64(lay.px(runwayMinPx))

	found := s.queryRunways(geo{lat: proj.lat0, lon: proj.lon0}, proj.cosLat0, proj.limitNm)

	for index := range found {
		runway := &found[index]

		fromX, fromY := proj.offset(runway.Low.Lat, runway.Low.Lon)
		toX, toY := proj.offset(runway.High.Lat, runway.High.Lon)

		if math.Hypot(toX-fromX, toY-fromY) < shortest {
			continue
		}

		piece, inside := ring.clip(segment{fromX: fromX, fromY: fromY, toX: toX, toY: toY})
		if !inside {
			continue
		}

		weight := runwayWeight(runway.WidthFt, proj.scale, floor)
		lay.dst.StrokeLineAA(piece.fromX, piece.fromY, piece.toX, piece.toY, weight, ink)
	}
}

// drawRunways3 puts the runways on the tilted views' ground.
//
// A runway is kept when its middle is inside the reach the rest of the ground
// furniture keeps to, which is decided on the floor before anything is
// projected. Both ends then have to be in front of the camera: a runway is a
// few miles long at most, so one with an end behind the lens is under the
// camera's feet and off the bottom of the picture anyway.
//
// The length test is on the runway's scale at its depth, not on the length of
// the stroke. A runway pointing at the camera is foreshortened to a few
// pixels at a low tilt, and dropping it for that would take out half of an
// airfield's runways and leave the other half, which reads as a different
// airfield. Foreshortened it still says which way it points.
//
// The width is taken to scale at the runway's middle. Perspective makes the
// near end wider than the far one, but a stroke has one width, and at every
// range the stream uses the floor wins long before that difference shows.
func (s *Scene) drawRunways3(dst *canvas.Canvas, view scene3, unit int) {
	if !s.runwaysDrawn() || !view.plottable {
		return
	}

	ink := s.runwayInk()
	floor, shortest := runwayFloorPx*unit, float64(runwayMinPx*unit)

	found := s.queryRunways(view.origin, view.cosLat0, view.reachNm)

	for index := range found {
		runway := &found[index]

		low := view.ground(runway.Low.Lat, runway.Low.Lon)
		high := view.ground(runway.High.Lat, runway.High.Lon)

		middle := low.along(high, runwayMiddle)
		if !view.inRange(middle) {
			continue
		}

		// Behind the lens the depth is negative and so is this, which the
		// length test below refuses along with the runways that are too small.
		pxPerNm := view.cam.focal / view.cam.depth(middle)
		if math.Hypot(high.east-low.east, high.north-low.north)*pxPerNm < shortest {
			continue
		}

		fromX, fromY, near := view.cam.atF(low)
		toX, toY, far := view.cam.atF(high)

		if !near || !far {
			continue
		}

		weight := runwayWeight(runway.WidthFt, pxPerNm, floor)
		dst.StrokeLineAA(fromX, fromY, toX, toY, weight, ink)
	}
}
