// Package runways carries the runways of the world's large and medium
// airports, so the scope can draw each one to scale where it lies and an
// arrival can be seen lining up with it.
//
// The data is OurAirports' runways.csv, filtered and packed once by
// internal/tools/runwaygen and compiled into the binary. See README.md in this
// directory for the provenance, the licence, the filter and the format.
//
// A Set is a flat slice sorted by each runway's southern end. That is the
// whole index: a scope's box is a latitude band, and a binary search into the
// band followed by a longitude test touches a few hundred runways at most,
// which costs less than the cell map pkg/shore needs for a hundred times the
// points.
//
// A Set is read-only once Decode has built it, so any number of goroutines may
// call Within on the same one.
package runways

import (
	"bytes"
	"cmp"
	_ "embed"
	"math"
	"slices"
	"sort"
	"sync"
)

const (
	// maxLatSpan is the furthest apart in latitude a runway's two ends may
	// be, in degrees: about six nautical miles, past the longest runway there
	// is. Decode refuses a runway longer than this, which is what lets Within
	// start its walk that far south of the box and know it has missed
	// nothing.
	maxLatSpan = 0.1

	// maxLonSpan is the same cap in longitude. It is wider because a degree
	// of longitude shrinks towards the poles: four kilometres at 80 north is
	// a fifth of a degree.
	maxLonSpan = 1.0

	// fullTurn is one world of longitude.
	fullTurn = 360

	// halfUnit is half a step of the 1e-5 degree grid the file is stored on.
	halfUnit = 0.5 / unit
)

// Point is one end of a runway, in degrees.
type Point struct {
	Lat float64
	Lon float64
}

// Runway is one strip of pavement between its two thresholds.
//
// Low and High are the ends OurAirports calls le and he: the low-numbered and
// the high-numbered designator. Their order carries no other meaning.
type Runway struct {
	// Airport is the field's ICAO code, the same identity the scope's airport
	// marks use, or OurAirports' own ident for a field that has none.
	Airport string

	// LowIdent and HighIdent are the designators painted on the two ends,
	// such as "18R" and "36L".
	LowIdent  string
	HighIdent string

	Low  Point
	High Point

	// WidthFt is the published width in feet, or zero where the source has
	// none or one that is not believable.
	WidthFt int
}

// south is the lower of the two latitudes, which is what a Set is sorted on.
func (r *Runway) south() float64 { return math.Min(r.Low.Lat, r.High.Lat) }

// Set is every runway in the file.
type Set struct {
	// runways is sorted by south, and every string in it is a window on one
	// shared string, so a decode makes a handful of allocations rather than
	// three per runway.
	runways []Runway
}

// newSet sorts the runways into the order Within searches. The sort is stable
// so two runways with the same southern latitude keep the file's order, and a
// file decodes into the same Set every time.
func newSet(runways []Runway) *Set {
	slices.SortStableFunc(runways, func(left, right Runway) int { return cmp.Compare(left.south(), right.south()) })

	return &Set{runways: runways}
}

// Len is how many runways the set holds. A nil Set holds none.
func (s *Set) Len() int {
	if s == nil {
		return 0
	}

	return len(s.runways)
}

// Within appends to dst every runway whose bounding box meets the box, which
// is given in degrees, and returns the extended slice.
//
// Nothing is allocated once dst has the capacity, which is what lets the
// tilted views ask on every frame: a caller keeps one scratch slice and hands
// it back as dst[:0]. The runways are copies, so the caller may keep them.
//
// A nil Set appends nothing. A box whose longitudes run past 180 on either
// side finds the runways on the far side of the dateline as well, at their own
// longitudes rather than shifted into the box. A box with a NaN in it, or a
// minimum past its maximum, finds nothing.
func (s *Set) Within(latMin, latMax, lonMin, lonMax float64, dst []Runway) []Runway {
	if s == nil || badBox(latMin, latMax, lonMin, lonMax) {
		return dst
	}

	// A runway's northern end is at most maxLatSpan above its southern one,
	// so nothing that starts further south than this can reach the box. The
	// half unit of slack is for a runway at exactly that span: its southern
	// end is stored on the 1e-5 grid and the subtraction here is not, so
	// without it the two can disagree in the last bit and drop the runway.
	floor := latMin - maxLatSpan - halfUnit
	first := sort.Search(len(s.runways), func(i int) bool { return s.runways[i].south() >= floor })

	for index := first; index < len(s.runways); index++ {
		runway := &s.runways[index]
		if runway.south() > latMax {
			break
		}

		if math.Max(runway.Low.Lat, runway.High.Lat) >= latMin && meetsLongitudes(runway, lonMin, lonMax) {
			dst = append(dst, *runway)
		}
	}

	return dst
}

// meetsLongitudes reports whether the runway's longitudes overlap the box's,
// trying the runway as it is and one world either side of it.
func meetsLongitudes(runway *Runway, lonMin, lonMax float64) bool {
	west, east := math.Min(runway.Low.Lon, runway.High.Lon), math.Max(runway.Low.Lon, runway.High.Lon)

	for _, shift := range [...]float64{0, -fullTurn, fullTurn} {
		if west+shift <= lonMax && east+shift >= lonMin {
			return true
		}
	}

	return false
}

// badBox rejects a box no runway can meet. NaN is named because every
// comparison against one is false and would slip past the ordering test.
func badBox(latMin, latMax, lonMin, lonMax float64) bool {
	return math.IsNaN(latMin) || math.IsNaN(latMax) ||
		math.IsNaN(lonMin) || math.IsNaN(lonMax) ||
		latMin > latMax || lonMin > lonMax
}

// The packed data, built by internal/tools/runwaygen from OurAirports.
// Regenerate it with `make runway-data`.
//
//nolint:gochecknoglobals // go:embed needs a package-level variable.
//go:embed runways.bin.gz
var packed []byte

// loaded is the decode that happens at most once. It is a pointer so the
// sync.Once inside is never copied.
//
//nolint:gochecknoglobals // the cache has to outlive the call that fills it.
var loaded = &cache{data: packed}

// cache holds the decoded set and replays the outcome, error included, to
// every caller after the first. The bytes are a field so a test can put a
// damaged file through the path the real one takes.
type cache struct {
	once sync.Once
	data []byte
	set  *Set
	err  error
}

// Load decodes the embedded data, once, and hands the same Set to every later
// caller. The returned Set is read-only and safe to share.
func Load() (*Set, error) { return loaded.load() }

// load runs the decode under the Once.
func (c *cache) load() (*Set, error) {
	c.once.Do(func() {
		c.set, c.err = Decode(bytes.NewReader(c.data))
	})

	return c.set, c.err
}
