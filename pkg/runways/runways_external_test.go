package runways_test

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hyperized/uScope/pkg/runways"
)

// The fixtures Build reads.
const (
	airportsFixture      = "testdata/airports.csv"
	runwaysFixture       = "testdata/runways.csv"
	shortRowFixture      = "testdata/short-row.csv"
	missingColumnFixture = "testdata/missing-column.csv"
)

// runwayHeader is a runways.csv header with every column Build needs.
const runwayHeader = `"airport_ident","width_ft","surface","closed","le_ident","le_latitude_deg",` +
	`"le_longitude_deg","he_ident","he_latitude_deg","he_longitude_deg"` + "\n"

// airportHeader is an airports.csv header with every column Build needs.
const airportHeader = `"ident","type","icao_code","gps_code"` + "\n"

// grid rounds a coordinate onto the format's 1e-5 degree grid, which is the
// only kind a runway comes back off a decode as.
func grid(degrees float64) float64 { return math.Round(degrees*1e5) / 1e5 }

// runway is shorthand for a runway whose coordinates are already on the grid.
func runway(airport, low, high string, lowLat, lowLon, highLat, highLon float64, width int) runways.Runway {
	return runways.Runway{
		Airport: airport, LowIdent: low, HighIdent: high, WidthFt: width,
		Low:  runways.Point{Lat: grid(lowLat), Lon: grid(lowLon)},
		High: runways.Point{Lat: grid(highLat), Lon: grid(highLon)},
	}
}

// byIdent orders runways for comparison, so a test does not depend on the
// order a Set happens to hand them back in.
func byIdent(a, b runways.Runway) int {
	return strings.Compare(a.Airport+a.LowIdent+a.HighIdent, b.Airport+b.LowIdent+b.HighIdent)
}

// sample is a handful of runways around the world, including both sides of
// the dateline, a southern and a western hemisphere, and the poles' edge.
func sample() []runways.Runway {
	return []runways.Runway{
		runway("KJFK", "04L", "22R", 40.6221, -73.7857, 40.6403, -73.7671, 200),
		runway("EHAM", "18R", "36L", 52.3293, 4.7312, 52.3033, 4.7461, 148),
		runway("EHAM", "06", "24", 52.2879, 4.73402, 52.3046, 4.77752, 0),
		runway("YSSY", "16R", "34L", -33.9461, 151.1772, -33.9741, 151.1666, 150),
		runway("NFFN", "02", "20", -17.7627, 177.4569, -17.7391, 177.4643, 148),
		runway("NFNA", "14", "32", -18.0493, -179.9801, -18.0412, -179.9561, 100),
		runway("BGTL", "11", "29", 76.5272, -68.7185, 76.5301, -68.6808, 150),
	}
}

// encoded packs runways through Encode and fails the test if it refuses.
func encoded(t *testing.T, list []runways.Runway) []byte {
	t.Helper()

	var packed bytes.Buffer
	if err := runways.Encode(&packed, list); err != nil {
		t.Fatalf("Encode() error = %v, want nil", err)
	}

	return packed.Bytes()
}

// setOf is how an external test gets a Set: through the file format.
func setOf(t *testing.T, list []runways.Runway) *runways.Set {
	t.Helper()

	set, err := runways.Decode(bytes.NewReader(encoded(t, list)))
	if err != nil {
		t.Fatalf("Decode() error = %v, want nil", err)
	}

	return set
}

// everything is a box that holds the world, with a wide longitude range so the
// dateline shifts cannot hide a runway.
func everything(set *runways.Set) []runways.Runway {
	found := set.Within(-90, 90, -180, 180, nil)
	slices.SortFunc(found, byIdent)

	return found
}

// TestRoundTrip checks what goes in comes out, whatever order it went in.
func TestRoundTrip(t *testing.T) {
	t.Parallel()

	want := sample()
	slices.SortFunc(want, byIdent)

	reversed := slices.Clone(sample())
	slices.Reverse(reversed)

	for name, input := range map[string][]runways.Runway{"as listed": sample(), "reversed": reversed} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := everything(setOf(t, input))
			if !slices.Equal(got, want) {
				t.Errorf("round trip = %+v, want %+v", got, want)
			}
		})
	}

	t.Run("the same bytes whatever the order", func(t *testing.T) {
		t.Parallel()

		if !bytes.Equal(encoded(t, sample()), encoded(t, reversed)) {
			t.Error("Encode() differs between two orders of the same runways, want identical bytes")
		}
	})

	t.Run("an empty list", func(t *testing.T) {
		t.Parallel()

		if set := setOf(t, nil); set.Len() != 0 {
			t.Errorf("Len() = %d, want 0", set.Len())
		}
	})

	t.Run("coordinates off the grid are rounded onto it", func(t *testing.T) {
		t.Parallel()

		off := runways.Runway{
			Airport: "EHAM", LowIdent: "18R", HighIdent: "36L",
			Low:  runways.Point{Lat: 52.300399780273, Lon: 4.783480167388},
			High: runways.Point{Lat: 52.31399917, Lon: 4.80302},
		}

		got := everything(setOf(t, []runways.Runway{off}))
		if len(got) != 1 || got[0].Low != (runways.Point{Lat: 52.3004, Lon: 4.78348}) {
			t.Errorf("round trip = %+v, want the low end at 52.3004, 4.78348", got)
		}
	})
}

// TestEncodeRefuses checks Encode turns away what Decode would, with the same
// sentinel.
func TestEncodeRefuses(t *testing.T) {
	t.Parallel()

	good := runway("EHAM", "18R", "36L", 52.3293, 4.7312, 52.3033, 4.7461, 148)

	edit := func(change func(*runways.Runway)) []runways.Runway {
		bad := good
		change(&bad)

		return []runways.Runway{bad}
	}

	for _, testCase := range []struct {
		name string
		list []runways.Runway
		want error
	}{
		{name: "no airport", list: edit(func(r *runways.Runway) { r.Airport = "" }), want: runways.ErrIdent},
		{
			name: "an airport in lower case",
			list: edit(func(r *runways.Runway) { r.Airport = "eham" }),
			want: runways.ErrIdent,
		},
		{
			name: "an airport too long",
			list: edit(func(r *runways.Runway) { r.Airport = "ABCDEFGHI" }),
			want: runways.ErrIdent,
		},
		{name: "no low designator", list: edit(func(r *runways.Runway) { r.LowIdent = "" }), want: runways.ErrIdent},
		{
			name: "a high designator too long",
			list: edit(func(r *runways.Runway) { r.HighIdent = "36LRC" }),
			want: runways.ErrIdent,
		},
		{
			name: "a designator with a dash",
			list: edit(func(r *runways.Runway) { r.LowIdent = "1-8" }),
			want: runways.ErrIdent,
		},
		{name: "a negative width", list: edit(func(r *runways.Runway) { r.WidthFt = -1 }), want: runways.ErrWidth},
		{
			name: "a width past the maximum",
			list: edit(func(r *runways.Runway) { r.WidthFt = 501 }),
			want: runways.ErrWidth,
		},
		{
			name: "a NaN latitude",
			list: edit(func(r *runways.Runway) { r.Low.Lat = math.NaN() }),
			want: runways.ErrRange,
		},
		{
			name: "an infinite latitude",
			list: edit(func(r *runways.Runway) { r.High.Lat = math.Inf(1) }),
			want: runways.ErrRange,
		},
		{
			name: "a latitude past the pole",
			list: edit(func(r *runways.Runway) { r.Low.Lat = 90.5 }),
			want: runways.ErrRange,
		},
		{
			name: "a NaN longitude",
			list: edit(func(r *runways.Runway) { r.High.Lon = math.NaN() }),
			want: runways.ErrRange,
		},
		{
			name: "a longitude past the dateline",
			list: edit(func(r *runways.Runway) { r.Low.Lon = -180.5 }),
			want: runways.ErrRange,
		},
		{
			name: "a runway longer than the span",
			list: edit(func(r *runways.Runway) { r.High.Lat = 52.5 }),
			want: runways.ErrRange,
		},
		{
			name: "two ends in one place",
			list: edit(func(r *runways.Runway) { r.High = r.Low }),
			want: runways.ErrRange,
		},
		{name: "more runways than the cap", list: make([]runways.Runway, 100_001), want: runways.ErrCount},
		{name: "more airports than the cap", list: manyAirports(50_001), want: runways.ErrCount},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var packed bytes.Buffer

			err := runways.Encode(&packed, testCase.list)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Encode() error = %v, want errors.Is %v", err, testCase.want)
			}

			if packed.Len() != 0 {
				t.Errorf("Encode() wrote %d bytes alongside an error, want none", packed.Len())
			}
		})
	}
}

// manyAirports is count runways, each at an airport of its own. They are not
// valid runways, which is the point: the cap is checked before anything else.
func manyAirports(count int) []runways.Runway {
	list := make([]runways.Runway, count)
	for index := range list {
		list[index].Airport = "A" + strconv.Itoa(index)
	}

	return list
}

// failingWriter accepts the first limit bytes and refuses everything after.
type failingWriter struct{ limit int }

var errDiskFull = errors.New("the disk is full")

func (w *failingWriter) Write(data []byte) (int, error) {
	if w.limit < len(data) {
		return 0, errDiskFull
	}

	w.limit -= len(data)

	return len(data), nil
}

// TestEncodeReportsAWriterThatFails covers both places gzip can fail: while it
// is being written to and when it is closed.
func TestEncodeReportsAWriterThatFails(t *testing.T) {
	t.Parallel()

	// The gzip header is ten bytes and goes out with the first write, so a
	// writer that takes ten and no more fails at Close instead.
	for name, limit := range map[string]int{"on the first write": 0, "when the stream is closed": 10} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			err := runways.Encode(&failingWriter{limit: limit}, sample())
			if !errors.Is(err, errDiskFull) {
				t.Fatalf("Encode() error = %v, want errDiskFull wrapped in it", err)
			}
		})
	}
}

// Airport codes the Within tests tell their runways apart by.
const (
	codeA = "AAAA"
	codeB = "BBBB"
	codeC = "CCCC"
	codeD = "DDDD"
	codeE = "EEEE"
	codeF = "FFFF"
	codeG = "GGGG"

	keep = "KEEP"
	edit = "EDIT"
)

// boxCase is one query against the Within set and the airports it must find.
type boxCase struct {
	name                           string
	latMin, latMax, lonMin, lonMax float64
	want                           []string
}

// box is a boxCase on one line.
func box(name string, latMin, latMax, lonMin, lonMax float64, want ...string) boxCase {
	return boxCase{name: name, latMin: latMin, latMax: latMax, lonMin: lonMin, lonMax: lonMax, want: want}
}

// withinSet is the set the box cases below are written against.
func withinSet(t *testing.T) *runways.Set {
	t.Helper()

	return setOf(t, []runways.Runway{
		runway(codeA, "01", "19", 52.00, 4.00, 52.01, 4.01, 0),
		runway(codeB, "02", "20", 51.90, 4.50, 52.00, 4.50, 0),
		runway(codeC, "03", "21", 52.50, 4.00, 52.51, 4.01, 0),
		runway(codeD, "04", "22", 52.00, 9.00, 52.01, 9.01, 0),
		runway(codeE, "05", "23", -10.00, 179.95, -10.01, 179.99, 0),
		runway(codeF, "06", "24", -10.00, -179.99, -10.01, -179.95, 0),
		runway(codeG, "07", "25", 0.00, 10.00, 0.01, 10.00, 0),
	})
}

// ordinaryBoxes are the cases that need no wrapping round the world.
func ordinaryBoxes() []boxCase {
	return []boxCase{
		box("a box round one runway", 51.99, 52.02, 3.9, 4.1, codeA),
		box("a box over empty sea", 40, 41, 0, 1),
		box("the right latitudes but the wrong longitudes", 51.99, 52.02, 5, 6),
		box("the right longitudes but the wrong latitudes", 53, 54, 3.9, 4.1),
		box("a box wide enough for four", 51.0, 52.6, 3, 10, codeA, codeB, codeC, codeD),
		box("the box's southern edge on a runway's north end", 52.01, 52.2, 3.9, 4.1, codeA),
		box("the box's northern edge on a runway's south end", 51.0, 52.0, 3.9, 4.6, codeA, codeB),
		box("just past a runway's north end", 52.0101, 52.2, 3.9, 4.1),
		box("just short of a runway's south end", 51.0, 51.9999, 3.9, 4.1),
		box("a runway at the span limit reaches into the box", 52.0, 52.0, 4.4, 4.6, codeB),
		box("a box of one point inside a runway's box", 52.005, 52.005, 4.005, 4.005, codeA),
		box("a box on the equator", -0.5, 0.5, 9.9, 10.1, codeG),
	}
}

// wrappingBoxes are the ones that reach past the dateline, or are refused.
func wrappingBoxes() []boxCase {
	return []boxCase{
		box("a box past 180 finds the runway at -179.99", -11, -9, 170, 190, codeE, codeF),
		box("a box before -180 finds the runway at 179.99", -11, -9, -190, -170, codeE, codeF),
		box("a box that stops at 180 does not wrap", -11, -9, 170, 180, codeE),
		box("a NaN in the box", math.NaN(), 53, 3, 5),
		box("latitudes the wrong way round", 53, 51, 3, 5),
		box("longitudes the wrong way round", 51, 53, 5, 3),
	}
}

// TestWithin covers the box against a small set, one case at a time.
func TestWithin(t *testing.T) {
	t.Parallel()

	set := withinSet(t)

	for _, testCase := range slices.Concat(ordinaryBoxes(), wrappingBoxes()) {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			found := set.Within(testCase.latMin, testCase.latMax, testCase.lonMin, testCase.lonMax, nil)
			got := make([]string, 0, len(found))

			for _, runway := range found {
				got = append(got, runway.Airport)
			}

			slices.Sort(got)

			if !slices.Equal(got, testCase.want) {
				t.Errorf("Within() found %v, want %v", got, testCase.want)
			}
		})
	}
}

// TestWithinKeepsWhatItWasGiven checks Within appends rather than replaces,
// and hands back copies.
func TestWithinKeepsWhatItWasGiven(t *testing.T) {
	t.Parallel()

	set := setOf(t, sample())
	prefix := []runways.Runway{{Airport: keep}}

	got := set.Within(52.2, 52.4, 4.6, 4.9, prefix)
	if len(got) != 3 || got[0].Airport != keep {
		t.Fatalf("Within() = %+v, want %s followed by the two EHAM runways", got, keep)
	}

	got[1].Airport = edit

	if again := set.Within(52.2, 52.4, 4.6, 4.9, nil); again[0].Airport == edit || again[1].Airport == edit {
		t.Error("Within() shares its storage with the Set, want copies")
	}
}

// TestWithinAllocatesNothing checks Within never allocates once the slice has
// room. AllocsPerRun refuses to run beside parallel tests, so this one is
// sequential.
//
//nolint:paralleltest // AllocsPerRun panics in a parallel test.
func TestWithinAllocatesNothing(t *testing.T) {
	set := setOf(t, sample())
	scratch := make([]runways.Runway, 0, 16)

	allocations := testing.AllocsPerRun(100, func() {
		scratch = set.Within(52.2, 52.4, 4.6, 4.9, scratch[:0])
	})
	if allocations != 0 {
		t.Errorf("Within() allocated %v times per call with room in dst, want 0", allocations)
	}

	if len(scratch) != 2 {
		t.Errorf("Within() found %d runways, want 2", len(scratch))
	}
}

// TestNilSet checks a Set that was never loaded is empty rather than a panic.
func TestNilSet(t *testing.T) {
	t.Parallel()

	var set *runways.Set

	if set.Len() != 0 {
		t.Errorf("Len() = %d, want 0", set.Len())
	}

	prefix := []runways.Runway{{Airport: keep}}

	if got := set.Within(-90, 90, -180, 180, prefix); len(got) != 1 || got[0].Airport != keep {
		t.Errorf("Within() = %+v, want the slice it was given", got)
	}
}

// expectedFixture is what Build keeps of testdata/runways.csv. The rest of
// the file is there to be refused, one rule per row.
func expectedFixture() []runways.Runway {
	return []runways.Runway{
		runway("EHAM", "04", "22", 52.3004, 4.78348, 52.314, 4.80302, 0),
		runway("EHAM", "06", "24", 52.2879, 4.73402, 52.3046, 4.77752, 0),
		runway("EHAM", "09", "27", 52.3166, 4.74635, 52.3184, 4.79689, 0),
		runway("EHAM", "16", "34", 52.3, 4.7, 52.31, 4.71, 0),
		runway("EHAM", "18C", "36C", 52.3, 4.70001, 52.31, 4.70002, 198),
		runway("EHAM", "18R", "36L", 52.3293, 4.7312, 52.3033, 4.7461, 148),
		runway("K1A2", "10", "28", 40, -100, 40, -99.99, 100),
		runway("LOWR", "16", "34", 48.1, 16.5, 48.12, 16.5, 0),
		runway("US-0001", "03", "21", 0, 0, 0.01, 0.01, 50),
	}
}

// openFixture opens a testdata file for the life of the test.
func openFixture(t *testing.T, path string) *os.File {
	t.Helper()

	file, err := os.Open(path) //nolint:gosec // a fixture path named in this file.
	if err != nil {
		t.Fatalf("os.Open(%q) error = %v, want nil", path, err)
	}

	t.Cleanup(func() { _ = file.Close() })

	return file
}

// TestBuild runs the fixtures through Build and checks every rule's verdict at
// once.
func TestBuild(t *testing.T) {
	t.Parallel()

	got, err := runways.Build(openFixture(t, airportsFixture), openFixture(t, runwaysFixture))
	if err != nil {
		t.Fatalf("Build() error = %v, want nil", err)
	}

	if want := expectedFixture(); !slices.Equal(got, want) {
		t.Errorf("Build() = %+v, want %+v", got, want)
	}

	t.Run("what Build returns is what a decode returns", func(t *testing.T) {
		t.Parallel()

		decoded := everything(setOf(t, got))
		if !slices.Equal(decoded, got) {
			t.Errorf("Decode(Encode(Build())) = %+v, want %+v", decoded, got)
		}
	})
}

// TestBuildRefuses covers a CSV that cannot be read, on each of its two sides.
func TestBuildRefuses(t *testing.T) {
	t.Parallel()

	const (
		okAirports = airportHeader + `"EHAM","large_airport","EHAM","EHAM"` + "\n"
		okRunways  = runwayHeader
	)

	for _, testCase := range []struct {
		name      string
		airports  func(*testing.T) io.Reader
		runways   func(*testing.T) io.Reader
		want      error
		wantInMsg string
	}{
		{
			name:     "an airports file with no header",
			airports: reader(""), runways: reader(okRunways), want: runways.ErrEmpty, wantInMsg: "airports",
		},
		{
			name:     "a runways file with no header",
			airports: reader(okAirports), runways: reader(""), want: runways.ErrEmpty, wantInMsg: "runways",
		},
		{
			name:      "an airports file missing a column",
			airports:  fixture(missingColumnFixture),
			runways:   reader(okRunways),
			want:      runways.ErrColumn,
			wantInMsg: "gps_code",
		},
		{
			name:      "a runways file missing a column",
			airports:  reader(okAirports),
			runways:   fixture(missingColumnFixture),
			want:      runways.ErrColumn,
			wantInMsg: "airport_ident",
		},
		{
			name:      "an airports row of the wrong width",
			airports:  fixture(shortRowFixture),
			runways:   reader(okRunways),
			want:      csv.ErrFieldCount,
			wantInMsg: "airports",
		},
		{
			name:     "a runways row of the wrong width",
			airports: reader(okAirports), runways: reader(okRunways + `"EHAM",148` + "\n"),
			want: csv.ErrFieldCount, wantInMsg: "runways",
		},
		{
			name:     "an unterminated quote in the airports header",
			airports: reader(`"ident`), runways: reader(okRunways), want: csv.ErrQuote, wantInMsg: "header",
		},
		{
			name:     "an unterminated quote in a runways row",
			airports: reader(okAirports), runways: reader(okRunways + `"EHAM`), want: csv.ErrQuote, wantInMsg: "row",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := runways.Build(testCase.airports(t), testCase.runways(t))
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Build() error = %v, want errors.Is %v", err, testCase.want)
			}

			if !strings.Contains(err.Error(), testCase.wantInMsg) {
				t.Errorf("Build() error = %q, want it to mention %q", err.Error(), testCase.wantInMsg)
			}

			if got != nil {
				t.Errorf("Build() = %+v alongside an error, want nil", got)
			}
		})
	}
}

// reader gives a case an in-memory CSV.
func reader(text string) func(*testing.T) io.Reader {
	return func(*testing.T) io.Reader { return strings.NewReader(text) }
}

// fixture gives a case a testdata file.
func fixture(path string) func(*testing.T) io.Reader {
	return func(t *testing.T) io.Reader {
		t.Helper()

		return openFixture(t, path)
	}
}

// TestLoad checks the file the binary actually carries.
func TestLoad(t *testing.T) {
	t.Parallel()

	set, err := runways.Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want nil", err)
	}

	if set.Len() < 1000 {
		t.Errorf("Len() = %d, want more than 1000", set.Len())
	}

	if again, _ := runways.Load(); again != set {
		t.Error("second Load() returned another Set, want the same one")
	}

	t.Run("Schiphol has its six runways", func(t *testing.T) {
		t.Parallel()

		found := set.Within(52.25, 52.40, 4.65, 4.85, nil)
		slices.SortFunc(found, byIdent)

		idents := make([]string, 0, len(found))

		for _, runway := range found {
			idents = append(idents, runway.Airport+" "+runway.LowIdent+"/"+runway.HighIdent)
		}

		want := []string{
			"EHAM 04/22", "EHAM 06/24", "EHAM 09/27", "EHAM 18C/36C", "EHAM 18L/36R", "EHAM 18R/36L",
		}
		if !slices.Equal(idents, want) {
			t.Errorf("Within(Schiphol) = %v, want %v", idents, want)
		}
	})

	t.Run("every runway in the file passes the rules Decode applies", func(t *testing.T) {
		t.Parallel()

		var packed bytes.Buffer
		if err := runways.Encode(&packed, everything(set)); err != nil {
			t.Errorf("Encode(everything Load returned) error = %v, want nil", err)
		}
	})
}

// FuzzDecode feeds Decode arbitrary bytes. It must answer with an error or a
// Set and never panic, whatever the bytes claim about themselves.
func FuzzDecode(f *testing.F) {
	var valid bytes.Buffer
	if err := runways.Encode(&valid, sample()); err != nil {
		f.Fatalf("Encode() error = %v, want nil", err)
	}

	f.Add(valid.Bytes())
	f.Add(valid.Bytes()[:valid.Len()/2])
	f.Add([]byte{})
	f.Add([]byte("URWY"))

	f.Fuzz(func(_ *testing.T, data []byte) {
		set, err := runways.Decode(bytes.NewReader(data))
		if err == nil {
			_ = set.Within(-90, 90, -180, 180, nil)
		}
	})
}
