package runways

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"strings"
	"testing"
)

// Codes the tests below share.
const (
	eham       = "EHAM"
	other      = "YYYY"
	gpsCode    = "K1A2"
	identCode  = "US-0001"
	plainIdent = "1A2B"
)

// body assembles a decompressed body by hand, so a test can write down exactly
// the bytes it wants Decode to meet, including ones Encode would never produce.
type body []byte

// uvarint appends unsigned varints.
func (b body) uvarint(values ...uint64) body {
	for _, value := range values {
		b = binary.AppendUvarint(b, value)
	}

	return b
}

// varint appends zigzag varints.
func (b body) varint(values ...int64) body {
	for _, value := range values {
		b = binary.AppendVarint(b, value)
	}

	return b
}

// text appends a length-prefixed string.
func (b body) text(s string) body { return append(b.uvarint(uint64(len(s))), s...) }

// pad appends zero bytes, for the cases where a count has to find enough bytes
// behind it to get past the floor check and fail on the thing under test.
func (b body) pad(count int) body { return append(b, make([]byte, count)...) }

// head is the magic and the version.
func head() body { return append(body(nil), magic...).uvarint(version) }

// runwayBody is one valid runway: 18R/36L, 148 ft, from 52.3, 4.73 to 52.2974, 4.7449.
func runwayBody() body {
	return body(nil).text("18R").text("36L").uvarint(148).varint(5_230_000, 473_000, -2_600, 1_490)
}

// airportBody is one airport holding one valid runway.
func airportBody() body { return body(nil).text(eham).uvarint(1).pastBody(runwayBody()) }

// pastBody appends another body.
func (b body) pastBody(more body) body { return append(b, more...) }

// validBody is a whole file with one airport and one runway.
func validBody() body { return head().uvarint(1).pastBody(airportBody()) }

// runwayWith is an airport of one runway whose four steps are given.
func runwayWith(steps ...int64) body {
	return head().uvarint(1).text(eham).uvarint(1).text("18R").text("36L").uvarint(148).varint(steps...)
}

// pack gzips a body the way Encode would.
func pack(t *testing.T, raw []byte) *bytes.Reader {
	t.Helper()

	var packed bytes.Buffer

	if err := compress(&packed, raw); err != nil {
		t.Fatalf("compress() error = %v, want nil", err)
	}

	return bytes.NewReader(packed.Bytes())
}

// TestDecodeRefuses puts hand-built bodies through Decode and checks the
// sentinel each one earns.
func TestDecodeRefuses(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name string
		raw  body
		want error
	}{
		{name: "an empty body is not ours", raw: body{}, want: ErrMagic},
		{name: "a body shorter than the magic is not ours", raw: body("URW"), want: ErrMagic},
		{name: "other magic is not ours", raw: body("NOPE").uvarint(1, 0), want: ErrMagic},
		{name: "no version", raw: body(magic), want: ErrTruncated},
		{name: "a newer version", raw: body(magic).uvarint(2, 0), want: ErrVersion},
		{name: "no airport count", raw: body(magic).uvarint(version), want: ErrTruncated},
		{name: "more airports than the cap", raw: head().uvarint(maxAirports + 1), want: ErrCount},
		{name: "more airports than the bytes could hold", raw: head().uvarint(5), want: ErrCount},
		{name: "a byte after the last airport", raw: head().uvarint(0).pad(1), want: ErrTrailing},
		{name: "an airport ident of no length", raw: head().uvarint(1, 0).pad(minAirportBytes), want: ErrIdent},
		{name: "an airport ident that is too long", raw: head().uvarint(1, 9).pad(minAirportBytes), want: ErrIdent},
		{
			name: "an airport ident in lower case",
			raw:  head().uvarint(1).text("eham").pad(minAirportBytes),
			want: ErrIdent,
		},
		{
			name: "an airport with no runways",
			raw:  head().uvarint(1).text(eham).uvarint(0).pad(minAirportBytes),
			want: ErrCount,
		},
		{
			name: "more runways than the cap",
			raw:  head().uvarint(1).text(eham).uvarint(maxRunways + 1).pad(minAirportBytes),
			want: ErrCount,
		},
		{
			name: "more runways than the bytes could hold",
			raw:  head().uvarint(1).text(eham).uvarint(3).pastBody(runwayBody()),
			want: ErrCount,
		},
		{
			name: "a designator of no length",
			raw:  head().uvarint(1).text(eham).uvarint(1).uvarint(0).pad(minAirportBytes),
			want: ErrIdent,
		},
		{
			name: "a designator with a punctuation mark",
			raw:  head().uvarint(1).text(eham).uvarint(1).text("1!").pad(minAirportBytes),
			want: ErrIdent,
		},
		{
			name: "a width past the format's maximum",
			raw: head().uvarint(1).text(eham).uvarint(1).text("18R").text("36L").uvarint(maxWidthFt+1).
				varint(0, 0, 1, 0),
			want: ErrWidth,
		},
		{name: "a step that would overflow", raw: runwayWith(math.MaxInt64, 0, 1, 0), want: ErrRange},
		{name: "a step that would underflow", raw: runwayWith(0, math.MinInt64, 1, 0), want: ErrRange},
		{name: "a low end past the pole", raw: runwayWith(limitLat+1, 0, 0, 1), want: ErrRange},
		{name: "a low end past the antimeridian", raw: runwayWith(0, limitLon+1, 1, 0), want: ErrRange},
		{name: "a high end past the pole", raw: runwayWith(limitLat-1, 0, 10, 0), want: ErrRange},
		{name: "a high end past the antimeridian", raw: runwayWith(0, limitLon-1, 0, 10), want: ErrRange},
		{name: "longer than the latitude span", raw: runwayWith(0, 0, spanLat+1, 0), want: ErrRange},
		{name: "longer than the longitude span", raw: runwayWith(0, 0, 1, spanLon+1), want: ErrRange},
		{name: "both ends in the same place", raw: runwayWith(0, 0, 0, 0), want: ErrRange},
		{name: "a byte after a valid file", raw: validBody().pad(1), want: ErrTrailing},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			set, err := Decode(pack(t, testCase.raw))
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Decode() error = %v, want errors.Is %v", err, testCase.want)
			}

			if set != nil {
				t.Errorf("Decode() = %v alongside an error, want nil", set)
			}
		})
	}
}

// TestDecodeAccepts covers the files that are fine, so the refusals above are
// known to be about the one thing each names.
func TestDecodeAccepts(t *testing.T) {
	t.Parallel()

	t.Run("no airports at all", func(t *testing.T) {
		t.Parallel()

		set, err := Decode(pack(t, head().uvarint(0)))
		if err != nil || set.Len() != 0 {
			t.Fatalf("Decode() = %v, %v, want an empty set and no error", set, err)
		}
	})

	t.Run("one runway, read back field by field", func(t *testing.T) {
		t.Parallel()

		set, err := Decode(pack(t, validBody()))
		if err != nil {
			t.Fatalf("Decode() error = %v, want nil", err)
		}

		got := set.runways
		want := Runway{
			Airport: eham, LowIdent: "18R", HighIdent: "36L", WidthFt: 148,
			Low: Point{Lat: 52.3, Lon: 4.73}, High: Point{Lat: 52.274, Lon: 4.7449},
		}

		if len(got) != 1 || got[0] != want {
			t.Errorf("Decode() runways = %+v, want [%+v]", got, want)
		}
	})

	t.Run("a runway at exactly the span limits", func(t *testing.T) {
		t.Parallel()

		set, err := Decode(pack(t, runwayWith(0, 0, spanLat, spanLon)))
		if err != nil || set.Len() != 1 {
			t.Fatalf("Decode() = %v, %v, want one runway and no error", set, err)
		}
	})
}

// TestDecodeNotAGzipFile covers the two ways the outer layer fails.
func TestDecodeNotAGzipFile(t *testing.T) {
	t.Parallel()

	t.Run("plain text", func(t *testing.T) {
		t.Parallel()

		if _, err := Decode(strings.NewReader("this is not gzip")); err == nil {
			t.Fatal("Decode() error = nil, want one")
		}
	})

	t.Run("a stream cut before its end", func(t *testing.T) {
		t.Parallel()

		var packed bytes.Buffer
		if err := compress(&packed, validBody()); err != nil {
			t.Fatalf("compress() error = %v, want nil", err)
		}

		cut := packed.Bytes()[:packed.Len()-10]
		if _, err := Decode(bytes.NewReader(cut)); err == nil {
			t.Fatal("Decode() error = nil, want one")
		}
	})

	t.Run("a body past the cap", func(t *testing.T) {
		t.Parallel()

		_, err := Decode(pack(t, make([]byte, maxBody+1)))
		if !errors.Is(err, ErrCount) {
			t.Fatalf("Decode() error = %v, want errors.Is ErrCount", err)
		}
	})
}

// TestDecodeEveryPrefix cuts a valid body at every length and checks Decode
// fails cleanly each time, with one of the sentinels a short file can earn.
func TestDecodeEveryPrefix(t *testing.T) {
	t.Parallel()

	raw := validBody()

	for cut := range raw {
		_, err := Decode(pack(t, raw[:cut]))
		if !errors.Is(err, ErrMagic) && !errors.Is(err, ErrTruncated) && !errors.Is(err, ErrCount) {
			t.Errorf("Decode(first %d of %d bytes) error = %v, want a truncation sentinel", cut, len(raw), err)
		}
	}
}

// TestDecoderTruncation drives the decoder's own methods over every prefix of
// the thing they read. Decode cannot reach most of these, because the count
// checks in front of them have already refused a body too short to hold what
// it announces.
func TestDecoderTruncation(t *testing.T) {
	t.Parallel()

	t.Run("a runway cut at every byte", func(t *testing.T) {
		t.Parallel()

		raw := runwayBody()

		for cut := range raw {
			dec := decoder{buf: raw[:cut], text: string(raw[:cut])}

			if err := dec.runway(eham); !errors.Is(err, ErrTruncated) {
				t.Errorf("runway(first %d of %d bytes) error = %v, want ErrTruncated", cut, len(raw), err)
			}
		}
	})

	t.Run("an airport cut at every byte", func(t *testing.T) {
		t.Parallel()

		raw := airportBody()

		for cut := range raw {
			dec := decoder{buf: raw[:cut], text: string(raw[:cut])}

			err := dec.airport()
			if !errors.Is(err, ErrTruncated) && !errors.Is(err, ErrCount) {
				t.Errorf("airport(first %d of %d bytes) error = %v, want a truncation sentinel", cut, len(raw), err)
			}
		}
	})

	t.Run("an ident longer than what is left", func(t *testing.T) {
		t.Parallel()

		raw := body{3, 'A'}
		dec := decoder{buf: raw, text: string(raw)}

		if _, err := dec.ident(maxDesignator, isUpperDigit); !errors.Is(err, ErrTruncated) {
			t.Fatalf("ident() error = %v, want ErrTruncated", err)
		}
	})

	t.Run("a varint that never ends", func(t *testing.T) {
		t.Parallel()

		raw := bytes.Repeat([]byte{0xff}, 12)
		dec := decoder{buf: raw, text: string(raw)}

		if _, err := dec.uvarint(); !errors.Is(err, ErrTruncated) {
			t.Fatalf("uvarint() error = %v, want ErrTruncated", err)
		}

		if _, err := dec.varint(); !errors.Is(err, ErrTruncated) {
			t.Fatalf("varint() error = %v, want ErrTruncated", err)
		}
	})
}

// TestDecoderRunwayCap reaches the one cap Decode cannot reach without a file
// of a hundred thousand runways: the total across airports.
func TestDecoderRunwayCap(t *testing.T) {
	t.Parallel()

	raw := airportBody()
	dec := decoder{buf: raw, text: string(raw), out: make([]Runway, maxRunways)}

	if err := dec.airport(); !errors.Is(err, ErrCount) {
		t.Fatalf("airport() error = %v, want ErrCount", err)
	}
}

// TestCache checks the Once replays an outcome, error included, to every
// caller after the first.
func TestCache(t *testing.T) {
	t.Parallel()

	t.Run("damaged data fails the same way every time", func(t *testing.T) {
		t.Parallel()

		damaged := &cache{data: []byte("junk")}

		first, firstErr := damaged.load()
		second, secondErr := damaged.load()

		if firstErr == nil || first != nil || second != nil {
			t.Fatalf("load() = %v, %v, want a nil set and an error", first, firstErr)
		}

		if !errors.Is(secondErr, firstErr) {
			t.Errorf("second load() error = %v, want the first one, %v", secondErr, firstErr)
		}
	})

	t.Run("good data decodes once and is shared", func(t *testing.T) {
		t.Parallel()

		var packed bytes.Buffer
		if err := compress(&packed, validBody()); err != nil {
			t.Fatalf("compress() error = %v, want nil", err)
		}

		good := &cache{data: packed.Bytes()}

		first, err := good.load()
		if err != nil || first.Len() != 1 {
			t.Fatalf("load() = %v, %v, want one runway and no error", first, err)
		}

		if second, _ := good.load(); second != first {
			t.Error("second load() returned another Set, want the same one")
		}
	})
}

// TestMeetsLongitudes covers the box against a runway as it is and a world to
// either side.
func TestMeetsLongitudes(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name           string
		west, east     float64
		lonMin, lonMax float64
		want           bool
	}{
		{name: "inside", west: 4.7, east: 4.8, lonMin: 4, lonMax: 5, want: true},
		{name: "touching the box's west edge", west: 3.9, east: 4, lonMin: 4, lonMax: 5, want: true},
		{name: "touching the box's east edge", west: 5, east: 5.1, lonMin: 4, lonMax: 5, want: true},
		{name: "east of the box", west: 5.1, east: 5.2, lonMin: 4, lonMax: 5, want: false},
		{name: "west of the box", west: 3.8, east: 3.9, lonMin: 4, lonMax: 5, want: false},
		{
			name:   "a box past 180 finds a runway on the west side",
			west:   -179.95,
			east:   -179.9,
			lonMin: 170,
			lonMax: 190,
			want:   true,
		},
		{
			name:   "a box before -180 finds a runway on the east side",
			west:   179.9,
			east:   179.95,
			lonMin: -190,
			lonMax: -170,
			want:   true,
		},
		{
			name:   "a box past 180 misses a runway on the near side but out of reach",
			west:   160,
			east:   160.1,
			lonMin: 170,
			lonMax: 190,
			want:   false,
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			runway := &Runway{Low: Point{Lon: testCase.west}, High: Point{Lon: testCase.east}}

			if got := meetsLongitudes(runway, testCase.lonMin, testCase.lonMax); got != testCase.want {
				t.Errorf("meetsLongitudes(%v..%v in %v..%v) = %v, want %v",
					testCase.west, testCase.east, testCase.lonMin, testCase.lonMax, got, testCase.want)
			}
		})
	}
}

// TestBadBox covers each reason a box is refused.
func TestBadBox(t *testing.T) {
	t.Parallel()

	nan := math.NaN()

	for _, testCase := range []struct {
		name                           string
		latMin, latMax, lonMin, lonMax float64
		want                           bool
	}{
		{name: "an ordinary box", latMin: 1, latMax: 2, lonMin: 3, lonMax: 4, want: false},
		{name: "a box of one point", latMin: 1, latMax: 1, lonMin: 3, lonMax: 3, want: false},
		{name: "NaN latitude minimum", latMin: nan, latMax: 2, lonMin: 3, lonMax: 4, want: true},
		{name: "NaN latitude maximum", latMin: 1, latMax: nan, lonMin: 3, lonMax: 4, want: true},
		{name: "NaN longitude minimum", latMin: 1, latMax: 2, lonMin: nan, lonMax: 4, want: true},
		{name: "NaN longitude maximum", latMin: 1, latMax: 2, lonMin: 3, lonMax: nan, want: true},
		{name: "latitudes the wrong way round", latMin: 2, latMax: 1, lonMin: 3, lonMax: 4, want: true},
		{name: "longitudes the wrong way round", latMin: 1, latMax: 2, lonMin: 4, lonMax: 3, want: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := badBox(testCase.latMin, testCase.latMax, testCase.lonMin, testCase.lonMax); got != testCase.want {
				t.Errorf("badBox() = %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestHardSurface covers the allow list and the way the text is cut.
func TestHardSurface(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]bool{
		"ASP": true, "ASPH": true, "ASPHALT": true, "BIT": true, "BITUM": true, "BITUMEN": true,
		"CON": true, "CONC": true, "CONCRETE": true, "PEM": true, "MAC": true, "TAR": true,
		"PAVED": true, "COM": true, "COP": true,
		"asphalt": true, " Concrete ": true, "ASPH-G": true, "ASPH/ CONC": true, "CONC,ASPH": true,
		"ASP GRS": true, "Asphalt/Grass": true,
		"": false, "   ": false, "-": false, "TURF": false, "GRS": false, "GRAVEL": false,
		"DIRT": false, "WATER": false, "UNK": false, "GRASS / ASPH": false, "ASPHX": false,
	} {
		if got := hardSurface(text); got != want {
			t.Errorf("hardSurface(%q) = %v, want %v", text, got, want)
		}
	}
}

// TestIdentity covers the order the airport's code is picked in.
func TestIdentity(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name            string
		icao, gps, base string
		want            string
		wantOK          bool
	}{
		{name: "the ICAO code wins", icao: eham, gps: "XXXX", base: other, want: eham, wantOK: true},
		{
			name:   "a lower-case ICAO code is not one",
			icao:   "eham",
			gps:    gpsCode,
			base:   other,
			want:   gpsCode,
			wantOK: true,
		},
		{
			name:   "an ICAO code with a digit is not one",
			icao:   "EH4M",
			gps:    "",
			base:   identCode,
			want:   identCode,
			wantOK: true,
		},
		{name: "a short ICAO code is not one", icao: "EHA", gps: gpsCode, base: other, want: gpsCode, wantOK: true},
		{name: "the GPS code comes next", icao: "", gps: gpsCode, base: plainIdent, want: gpsCode, wantOK: true},
		{
			name:   "a GPS code of the wrong length falls through",
			icao:   "",
			gps:    "K1A",
			base:   plainIdent,
			want:   plainIdent,
			wantOK: true,
		},
		{name: "the ident is the last resort", icao: "", gps: "", base: identCode, want: identCode, wantOK: true},
		{name: "an ident that is too long is no code", icao: "", gps: "", base: "TOOLONGIDENT", wantOK: false},
		{name: "an ident with a bad byte is no code", icao: "", gps: "", base: "BAD!", wantOK: false},
		{name: "nothing at all", wantOK: false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, ok := identity(testCase.icao, testCase.gps, testCase.base)
			if got != testCase.want || ok != testCase.wantOK {
				t.Errorf("identity(%q, %q, %q) = %q, %v, want %q, %v",
					testCase.icao, testCase.gps, testCase.base, got, ok, testCase.want, testCase.wantOK)
			}
		})
	}
}

// TestWidth covers what counts as a believable width.
func TestWidth(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]int{
		"148": 148, "1": 1, "500": 500,
		"": 0, "0": 0, "-5": 0, "501": 0, "9999": 0, "148.0": 0, "wide": 0,
	} {
		if got := width(text); got != want {
			t.Errorf("width(%q) = %d, want %d", text, got, want)
		}
	}
}

// TestAsciiUpper checks the one thing it exists for: the dotless i stays put.
func TestAsciiUpper(t *testing.T) {
	t.Parallel()

	for text, want := range map[string]string{
		"18c": "18C", "abz": "ABZ", "AB-1": "AB-1", "ı": "ı", "": "",
	} {
		if got := asciiUpper(text); got != want {
			t.Errorf("asciiUpper(%q) = %q, want %q", text, got, want)
		}
	}
}

// TestEndsValid covers each rule at its edge.
func TestEndsValid(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name string
		grid ends
		want bool
	}{
		{name: "an ordinary runway", grid: ends{lowLat: 100, lowLon: 100, highLat: 200, highLon: 150}, want: true},
		{name: "the same point twice", grid: ends{lowLat: 100, lowLon: 100, highLat: 100, highLon: 100}, want: false},
		{
			name: "same latitude, other longitude",
			grid: ends{lowLat: 100, lowLon: 100, highLat: 100, highLon: 101},
			want: true,
		},
		{
			name: "same longitude, other latitude",
			grid: ends{lowLat: 100, lowLon: 100, highLat: 101, highLon: 100},
			want: true,
		},
		{name: "the pole", grid: ends{lowLat: limitLat, lowLon: 0, highLat: limitLat - 1, highLon: 0}, want: true},
		{
			name: "past the pole",
			grid: ends{lowLat: limitLat + 1, lowLon: 0, highLat: limitLat, highLon: 0},
			want: false,
		},
		{
			name: "past the south pole",
			grid: ends{lowLat: -limitLat - 1, lowLon: 0, highLat: -limitLat, highLon: 0},
			want: false,
		},
		{name: "the antimeridian", grid: ends{lowLat: 0, lowLon: limitLon, highLat: 1, highLon: limitLon}, want: true},
		{
			name: "past the antimeridian",
			grid: ends{lowLat: 0, lowLon: limitLon + 1, highLat: 1, highLon: limitLon},
			want: false,
		},
		{
			name: "high end past the antimeridian",
			grid: ends{lowLat: 0, lowLon: limitLon, highLat: 1, highLon: limitLon + 1},
			want: false,
		},
		{
			name: "high end past the pole",
			grid: ends{lowLat: limitLat, lowLon: 0, highLat: limitLat + 1, highLon: 0},
			want: false,
		},
		{name: "the longest span north", grid: ends{lowLat: 0, lowLon: 0, highLat: spanLat, highLon: 0}, want: true},
		{
			name: "past the longest span south",
			grid: ends{lowLat: 0, lowLon: 0, highLat: -spanLat - 1, highLon: 0},
			want: false,
		},
		{
			name: "past the longest span east",
			grid: ends{lowLat: 0, lowLon: 0, highLat: 1, highLon: spanLon + 1},
			want: false,
		},
		{name: "the longest span west", grid: ends{lowLat: 0, lowLon: 0, highLat: 1, highLon: -spanLon}, want: true},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			if got := testCase.grid.valid(); got != testCase.want {
				t.Errorf("%+v.valid() = %v, want %v", testCase.grid, got, testCase.want)
			}
		})
	}
}
