package runways

import (
	"cmp"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
)

// The packed format, version 1.
//
// The file is gzip over a body laid out like this, every number a varint:
//
//	"URWY"          four bytes of magic
//	version         uvarint
//	airport count   uvarint
//	per airport:
//	  ident           uvarint length, 1 to 8, then that many bytes of A-Z, 0-9 and "-"
//	  runway count    uvarint, one or more
//	  per runway:
//	    low ident       uvarint length, 1 to 4, then bytes of A-Z and 0-9
//	    high ident      the same
//	    width in feet   uvarint, 0 to 500, zero meaning unknown
//	    low latitude    zigzag varint, units of 1e-5 degrees, the step from the
//	    low longitude   previous runway's low end across the whole file, the
//	                    first one from zero
//	    high latitude   zigzag varint, the step from this runway's own low end
//	    high longitude
//
// Fixed point at 1e-5 degrees is about a metre, finer than a pixel at any
// range the scope draws. Both ends are stored as steps because runways of one
// airport lie within a few kilometres of each other and the file is sorted
// that way, so a step takes two or three bytes where a position takes five.
// The airport is written once for its runways instead of once each, which is
// most of what the gzip would otherwise have had to find.
//
// Airports are written sorted by code and runways by designator, so the same
// input produces byte-identical output.
const (
	// magic opens the body and is checked before anything else, so a file
	// that is not ours fails with something better than a varint error.
	magic = "URWY"

	// version is what Encode writes. A reader that does not know a version
	// refuses the file rather than guessing at its layout.
	version = 1

	// unit is the fixed-point scale: one unit is 1e-5 degrees.
	unit = 1e5

	// maxWidthFt is the widest runway the format carries. The widest paved
	// one on the ground is under 200 feet, and a figure past 500 is a typo in
	// the source, which Build turns into "unknown" instead.
	maxWidthFt = 500

	// maxLat and maxLon are the edges of the world in degrees.
	maxLat = 90
	maxLon = 180
)

// The same limits in fixed-point units, which is what the decoder compares
// in. The span limits come from the constants in runways.go, so Within's
// search window and what Decode accepts cannot drift apart.
const (
	limitLat int64 = maxLat * unit
	limitLon int64 = maxLon * unit

	spanLat int64 = maxLatSpan * unit
	spanLon int64 = maxLonSpan * unit

	// stepLimit bounds a single step before it is added to anything. A step
	// from one end of the world to the other is 2 * limitLon, so anything
	// larger is out of range whatever it is added to, and rejecting it first
	// keeps the sum from overflowing an int64.
	stepLimit = 2 * limitLon
)

// The limits Decode enforces. They are not tuning knobs: they are what stops
// a corrupt or crafted file from making uScope allocate its way out of memory
// before a single byte of geometry has been read.
const (
	// maxBody is how much decompressed data Decode will hold. The real file
	// is about a quarter of a megabyte decompressed, and at the caps below a
	// full file would still fit with room to spare.
	maxBody = 8 << 20

	// maxRunways and maxAirports are the totals across the whole file. The
	// world has about 50,000 runways in OurAirports and a tenth of that at
	// the airports kept.
	maxRunways  = 100_000
	maxAirports = 50_000

	// The fewest bytes one item can take, which is what turns a declared
	// count into a floor on the bytes that must follow it. A runway is two
	// one-byte idents with their lengths, a width and four steps. An airport
	// is a one-byte ident with its length, a runway count and one runway.
	minRunwayBytes  = 9
	minAirportBytes = 3 + minRunwayBytes
)

// Format errors. Each is a sentinel so a caller can tell a file that was
// never ours from one that is ours and damaged.
var (
	// ErrMagic means the first four bytes are not "URWY".
	ErrMagic = errors.New("runways: not a runways file")

	// ErrVersion means the file is ours and newer than this decoder.
	ErrVersion = errors.New("runways: unsupported format version")

	// ErrTruncated means a number or a string ran off the end of the data, or
	// a varint ran past the width of a 64-bit integer, which amounts to the
	// same thing: the bytes at that offset are not something this decoder can
	// read.
	ErrTruncated = errors.New("runways: data ends early")

	// ErrCount means a declared count is larger than what follows it could
	// possibly hold, larger than the caps above allow, or zero where the
	// format wants at least one.
	ErrCount = errors.New("runways: count is larger than the data")

	// ErrIdent means an airport code or a designator of the wrong length or
	// with a byte outside its alphabet.
	ErrIdent = errors.New("runways: bad ident")

	// ErrWidth means a width past the format's maximum.
	ErrWidth = errors.New("runways: width out of range")

	// ErrRange means a coordinate off the globe, a runway longer than the
	// spans Within relies on, or one whose two ends are the same point.
	ErrRange = errors.New("runways: coordinates out of range")

	// ErrTrailing means bytes after the last airport.
	ErrTrailing = errors.New("runways: data after the last airport")
)

// ends is one runway's four coordinates in fixed-point units.
type ends struct {
	lowLat, lowLon, highLat, highLon int64
}

// valid applies every geometric rule at once: on the globe, no longer than the
// spans, and not a single point. Encode, Build and Decode all go through it so
// they cannot disagree about what a runway is.
func (e ends) valid() bool {
	return within(e.lowLat, limitLat) && within(e.highLat, limitLat) &&
		within(e.lowLon, limitLon) && within(e.highLon, limitLon) &&
		within(e.highLat-e.lowLat, spanLat) && within(e.highLon-e.lowLon, spanLon) &&
		(e.highLat != e.lowLat || e.highLon != e.lowLon)
}

// within reports whether value lies in [-limit, limit].
func within(value, limit int64) bool { return value >= -limit && value <= limit }

// point turns a fixed-point pair back into degrees, which is the one place
// the division happens so Build and Decode agree on every bit.
func point(lat, lon int64) Point {
	return Point{Lat: float64(lat) / unit, Lon: float64(lon) / unit}
}

// scaleEnds rounds a runway's coordinates onto the grid and checks them.
func scaleEnds(runway *Runway) (ends, error) {
	for _, degrees := range [...]float64{runway.Low.Lat, runway.High.Lat} {
		if math.IsNaN(degrees) || math.Abs(degrees) > maxLat {
			return ends{}, fmt.Errorf("%w: latitude %v", ErrRange, degrees)
		}
	}

	for _, degrees := range [...]float64{runway.Low.Lon, runway.High.Lon} {
		if math.IsNaN(degrees) || math.Abs(degrees) > maxLon {
			return ends{}, fmt.Errorf("%w: longitude %v", ErrRange, degrees)
		}
	}

	grid := ends{
		lowLat:  int64(math.Round(runway.Low.Lat * unit)),
		lowLon:  int64(math.Round(runway.Low.Lon * unit)),
		highLat: int64(math.Round(runway.High.Lat * unit)),
		highLon: int64(math.Round(runway.High.Lon * unit)),
	}

	if !grid.valid() {
		return ends{}, fmt.Errorf("%w: %s %s/%s is too long or has no length",
			ErrRange, runway.Airport, runway.LowIdent, runway.HighIdent)
	}

	return grid, nil
}

// compareRunways is the one order Build and Encode both use, which is what
// makes the packed file independent of the order the source listed things in.
func compareRunways(left, right Runway) int {
	return cmp.Or(
		cmp.Compare(left.Airport, right.Airport),
		cmp.Compare(left.LowIdent, right.LowIdent),
		cmp.Compare(left.HighIdent, right.HighIdent),
		cmp.Compare(left.Low.Lat, right.Low.Lat),
		cmp.Compare(left.Low.Lon, right.Low.Lon),
		cmp.Compare(left.High.Lat, right.High.Lat),
		cmp.Compare(left.High.Lon, right.High.Lon),
	)
}

// Encode writes the runways to w in the packed format, gzipped.
//
// The input may come in any order: it is sorted on a copy first. A runway the
// format cannot carry, or that Decode would refuse, fails here with the same
// sentinel Decode would have used, so a generator never writes a file the
// scope cannot start from.
//
// It is the generator's half of the format and is exported for that reason,
// and because it is the only way to build a Set by hand: Encode into a buffer
// and Decode back out is how a test makes one.
func Encode(out io.Writer, runways []Runway) error {
	if len(runways) > maxRunways {
		return fmt.Errorf("%w: %d runways, the cap is %d", ErrCount, len(runways), maxRunways)
	}

	sorted := slices.Clone(runways)
	slices.SortFunc(sorted, compareRunways)

	groups := byAirport(sorted)
	if len(groups) > maxAirports {
		return fmt.Errorf("%w: %d airports, the cap is %d", ErrCount, len(groups), maxAirports)
	}

	body := make([]byte, 0, len(magic)+binary.MaxVarintLen64*2)
	body = append(body, magic...)
	body = binary.AppendUvarint(body, version)
	body = binary.AppendUvarint(body, uint64(len(groups)))

	var previous ends

	for _, group := range groups {
		var err error

		body, previous, err = appendAirport(body, group, previous)
		if err != nil {
			return err
		}
	}

	return compress(out, body)
}

// byAirport cuts a sorted slice into one window per airport.
func byAirport(sorted []Runway) [][]Runway {
	var groups [][]Runway

	for start := 0; start < len(sorted); {
		end := start + 1
		for end < len(sorted) && sorted[end].Airport == sorted[start].Airport {
			end++
		}

		groups = append(groups, sorted[start:end])
		start = end
	}

	return groups
}

// compress writes the body through gzip at the level that matters most here:
// the file is built once by a generator and decompressed on every start, so
// the encoder's time is free and the reader's size is not.
//
// NewWriterLevel's error is dropped rather than returned. It has exactly one
// cause, a level outside the range the package accepts, and the level here is
// a constant well inside it. Returning it would be a branch no test could
// ever reach, and if it somehow did fire the nil writer would panic on the
// next line rather than quietly write nothing.
func compress(out io.Writer, body []byte) error {
	zipped, _ := gzip.NewWriterLevel(out, gzip.BestCompression) //nolint:errcheck // see above.

	if _, err := zipped.Write(body); err != nil {
		_ = zipped.Close()

		return fmt.Errorf("runways: compressing: %w", err)
	}

	if err := zipped.Close(); err != nil {
		return fmt.Errorf("runways: finishing gzip: %w", err)
	}

	return nil
}

// appendAirport writes one airport and its runways. previous is the last low
// end written, which the first runway's step is taken from; the new one is
// returned.
func appendAirport(dst []byte, group []Runway, previous ends) ([]byte, ends, error) {
	airport := group[0].Airport
	if !charsOK(airport, 1, maxAirportIdent, isAirportByte) {
		return dst, previous, fmt.Errorf("%w: airport %q", ErrIdent, airport)
	}

	dst = binary.AppendUvarint(dst, uint64(len(airport)))
	dst = append(dst, airport...)
	dst = binary.AppendUvarint(dst, uint64(len(group)))

	for index := range group {
		var err error

		dst, previous, err = appendRunway(dst, &group[index], previous)
		if err != nil {
			return dst, previous, err
		}
	}

	return dst, previous, nil
}

// appendRunway writes one runway.
func appendRunway(dst []byte, runway *Runway, previous ends) ([]byte, ends, error) {
	for _, designator := range [...]string{runway.LowIdent, runway.HighIdent} {
		if !charsOK(designator, 1, maxDesignator, isUpperDigit) {
			return dst, previous, fmt.Errorf("%w: designator %q at %s", ErrIdent, designator, runway.Airport)
		}

		dst = binary.AppendUvarint(dst, uint64(len(designator)))
		dst = append(dst, designator...)
	}

	if runway.WidthFt < 0 || runway.WidthFt > maxWidthFt {
		return dst, previous, fmt.Errorf("%w: %d ft at %s", ErrWidth, runway.WidthFt, runway.Airport)
	}

	grid, err := scaleEnds(runway)
	if err != nil {
		return dst, previous, err
	}

	dst = binary.AppendUvarint(dst, uint64(runway.WidthFt))
	dst = binary.AppendVarint(dst, grid.lowLat-previous.lowLat)
	dst = binary.AppendVarint(dst, grid.lowLon-previous.lowLon)
	dst = binary.AppendVarint(dst, grid.highLat-grid.lowLat)
	dst = binary.AppendVarint(dst, grid.highLon-grid.lowLon)

	return dst, grid, nil
}

// Decode reads a packed runways file and builds the Set it describes.
//
// Every count in the file is checked against the bytes that are left and
// against the caps above before anything is allocated for it, and every
// string, width and coordinate is checked as it is read, so a damaged or
// hostile file produces a sentinel error rather than a panic, an
// out-of-memory kill or a runway Within would mishandle.
//
// Every string in the Set is a window on one copy of the decompressed body, so
// a decode costs a handful of allocations rather than three per runway.
func Decode(r io.Reader) (*Set, error) {
	zipped, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("runways: reading gzip header: %w", err)
	}

	defer func() { _ = zipped.Close() }()

	body, err := io.ReadAll(io.LimitReader(zipped, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("runways: decompressing: %w", err)
	}

	if len(body) > maxBody {
		return nil, fmt.Errorf("%w: more than %d bytes of body", ErrCount, maxBody)
	}

	dec := decoder{buf: body, text: string(body)}

	if err := dec.header(); err != nil {
		return nil, err
	}

	if err := dec.airports(); err != nil {
		return nil, err
	}

	if dec.remaining() != 0 {
		return nil, fmt.Errorf("%w: %d bytes", ErrTrailing, dec.remaining())
	}

	return newSet(dec.out), nil
}

// decoder walks the decompressed body once. text is the same bytes as buf, as
// the string the idents are cut from.
type decoder struct {
	buf      []byte
	text     string
	pos      int
	previous ends
	out      []Runway
}

// header checks the magic and the version.
func (d *decoder) header() error {
	if len(d.buf) < len(magic) || d.text[:len(magic)] != magic {
		return ErrMagic
	}

	d.pos = len(magic)

	found, err := d.uvarint()
	if err != nil {
		return err
	}

	if found != version {
		return fmt.Errorf("%w: file says %d, this build reads %d", ErrVersion, found, version)
	}

	return nil
}

// airports reads the airport count and every airport after it.
func (d *decoder) airports() error {
	count, err := d.countOf(minAirportBytes, maxAirports)
	if err != nil {
		return err
	}

	for range count {
		if err := d.airport(); err != nil {
			return err
		}
	}

	return nil
}

// airport reads one airport's ident and its runways.
func (d *decoder) airport() error {
	ident, err := d.ident(maxAirportIdent, isAirportByte)
	if err != nil {
		return err
	}

	count, err := d.countOf(minRunwayBytes, uint64(maxRunways-len(d.out))) //nolint:gosec // out never outgrows the cap.
	if err != nil {
		return err
	}

	if count == 0 {
		return fmt.Errorf("%w: airport %s has no runways", ErrCount, ident)
	}

	for range count {
		if err := d.runway(ident); err != nil {
			return err
		}
	}

	return nil
}

// runway reads one runway and keeps it.
func (d *decoder) runway(airport string) error {
	low, err := d.ident(maxDesignator, isUpperDigit)
	if err != nil {
		return err
	}

	high, err := d.ident(maxDesignator, isUpperDigit)
	if err != nil {
		return err
	}

	width, err := d.uvarint()
	if err != nil {
		return err
	}

	if width > maxWidthFt {
		return fmt.Errorf("%w: %d ft at %s", ErrWidth, width, airport)
	}

	grid, err := d.position()
	if err != nil {
		return err
	}

	d.previous = grid
	d.out = append(d.out, Runway{
		Airport:   airport,
		LowIdent:  low,
		HighIdent: high,
		Low:       point(grid.lowLat, grid.lowLon),
		High:      point(grid.highLat, grid.highLon),
		WidthFt:   int(width), //nolint:gosec // checked against maxWidthFt above.
	})

	return nil
}

// position reads the four steps and turns them into the runway's ends.
func (d *decoder) position() (ends, error) {
	var steps [4]int64

	for index := range steps {
		step, err := d.varint()
		if err != nil {
			return ends{}, err
		}

		if !within(step, stepLimit) {
			return ends{}, fmt.Errorf("%w: a step of %d units", ErrRange, step)
		}

		steps[index] = step
	}

	lowLat, lowLon := d.previous.lowLat+steps[0], d.previous.lowLon+steps[1]
	grid := ends{lowLat: lowLat, lowLon: lowLon, highLat: lowLat + steps[2], highLon: lowLon + steps[3]}

	if !grid.valid() {
		return ends{}, fmt.Errorf("%w: runway ends at %d,%d and %d,%d", ErrRange,
			grid.lowLat, grid.lowLon, grid.highLat, grid.highLon)
	}

	return grid, nil
}

// ident reads a length-prefixed string and returns a window on the body.
func (d *decoder) ident(maxLen int, allowed func(byte) bool) (string, error) {
	length, err := d.uvarint()
	if err != nil {
		return "", err
	}

	if length < 1 || length > uint64(maxLen) { //nolint:gosec // maxLen is a small positive constant.
		return "", fmt.Errorf("%w: length %d", ErrIdent, length)
	}

	if length > uint64(d.remaining()) { //nolint:gosec // remaining is never negative.
		return "", ErrTruncated
	}

	end := d.pos + int(length) //nolint:gosec // length is at most maxLen.
	text := d.text[d.pos:end]

	if !charsOK(text, 1, maxLen, allowed) {
		return "", fmt.Errorf("%w: %q", ErrIdent, text)
	}

	d.pos = end

	return text, nil
}

// countOf reads a count and refuses one the rest of the file could not hold.
//
// perItem is the fewest bytes one item can take, so the count multiplied by
// it is a floor on the bytes that must follow. Without this check a corrupt
// varint could ask the decoder to make room for four billion runways and find
// out there were ten bytes left only after the allocation.
func (d *decoder) countOf(perItem int, limit uint64) (uint64, error) {
	value, err := d.uvarint()
	if err != nil {
		return 0, err
	}

	if value > limit {
		return 0, fmt.Errorf("%w: %d is past the cap of %d", ErrCount, value, limit)
	}

	if value > uint64(d.remaining()/perItem) { //nolint:gosec // remaining is never negative.
		return 0, fmt.Errorf("%w: %d items in %d bytes", ErrCount, value, d.remaining())
	}

	return value, nil
}

// remaining is how many bytes are left to read.
func (d *decoder) remaining() int { return len(d.buf) - d.pos }

// uvarint reads one unsigned varint.
func (d *decoder) uvarint() (uint64, error) {
	value, width := binary.Uvarint(d.buf[d.pos:])
	if width <= 0 {
		return 0, ErrTruncated
	}

	d.pos += width

	return value, nil
}

// varint reads one zigzag-coded signed varint.
func (d *decoder) varint() (int64, error) {
	value, width := binary.Varint(d.buf[d.pos:])
	if width <= 0 {
		return 0, ErrTruncated
	}

	d.pos += width

	return value, nil
}
