package runways

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
)

// The OurAirports column names Build reads. They are looked up by name in the
// header, so a reordering or an added column in the source changes nothing.
const (
	colIdent      = "ident"
	colType       = "type"
	colICAO       = "icao_code"
	colGPS        = "gps_code"
	colAirport    = "airport_ident"
	colWidth      = "width_ft"
	colSurface    = "surface"
	colClosed     = "closed"
	colLowIdent   = "le_ident"
	colLowLat     = "le_latitude_deg"
	colLowLon     = "le_longitude_deg"
	colHighIdent  = "he_ident"
	colHighLat    = "he_latitude_deg"
	colHighLon    = "he_longitude_deg"
	typeLarge     = "large_airport"
	typeMedium    = "medium_airport"
	notClosed     = "0"
	icaoLen       = 4
	surfaceSplits = "-/ ,"
)

// Build errors, as sentinels so the generator can say which file was wrong.
var (
	// ErrColumn means the CSV has no column of a name Build needs.
	ErrColumn = errors.New("runways: column missing from the csv")

	// ErrEmpty means a CSV with no header row at all.
	ErrEmpty = errors.New("runways: csv has no header")
)

// Build turns OurAirports' airports.csv and runways.csv into the runways to
// pack.
//
// A runway is kept when it belongs to a large or medium airport, is not
// closed, has a hard surface, has both ends on the map and both designators,
// and is not longer than the spans the format allows. The airport is named by
// its ICAO code, the identity the scope's airport marks use, falling back to
// its GPS code and then to OurAirports' own ident, and a runway at an airport
// with none of the three is dropped. See README.md for why each rule is there.
//
// Coordinates are rounded to the format's grid here, so what Build returns is
// what Decode returns after an Encode. The result is sorted and free of exact
// duplicates, so the same two files always give the same bytes.
func Build(airports, runways io.Reader) ([]Runway, error) {
	codes, err := airportCodes(airports)
	if err != nil {
		return nil, fmt.Errorf("airports: %w", err)
	}

	list, err := keptRunways(runways, codes)
	if err != nil {
		return nil, fmt.Errorf("runways: %w", err)
	}

	slices.SortFunc(list, compareRunways)

	return slices.Compact(list), nil
}

// table is a CSV whose columns are found by name.
type table struct {
	reader *csv.Reader
	cols   map[string]int
}

// row is one record of a table.
type row struct {
	fields []string
	cols   map[string]int
}

// get returns a column's value without the spaces around it.
func (r row) get(name string) string { return strings.TrimSpace(r.fields[r.cols[name]]) }

// openTable reads the header and finds every named column in it.
//
// Every later record must have as many fields as the header. The csv package
// would check that anyway once told the number, and a short line is the usual
// sign of a download cut off in the middle of a row.
func openTable(source io.Reader, names ...string) (*table, error) {
	reader := csv.NewReader(source)

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, ErrEmpty
	}

	if err != nil {
		return nil, fmt.Errorf("reading the header: %w", err)
	}

	reader.FieldsPerRecord = len(header)
	cols := make(map[string]int, len(names))

	for _, name := range names {
		index := slices.Index(header, name)
		if index < 0 {
			return nil, fmt.Errorf("%w: %q", ErrColumn, name)
		}

		cols[name] = index
	}

	return &table{reader: reader, cols: cols}, nil
}

// each calls visit on every record after the header.
func (t *table) each(visit func(row)) error {
	for {
		fields, err := t.reader.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}

		if err != nil {
			return fmt.Errorf("reading a row: %w", err)
		}

		visit(row{fields: fields, cols: t.cols})
	}
}

// airportCodes maps OurAirports' ident to the code a runway is filed under,
// for every large and medium airport that has one.
func airportCodes(source io.Reader) (map[string]string, error) {
	data, err := openTable(source, colIdent, colType, colICAO, colGPS)
	if err != nil {
		return nil, err
	}

	codes := make(map[string]string)

	err = data.each(func(record row) {
		if kind := record.get(colType); kind != typeLarge && kind != typeMedium {
			return
		}

		if code, ok := identity(record.get(colICAO), record.get(colGPS), record.get(colIdent)); ok {
			codes[record.get(colIdent)] = code
		}
	})
	if err != nil {
		return nil, err
	}

	return codes, nil
}

// identity picks the code a runway is filed under. The ICAO code comes first
// because it is what uAirwaves' airport list is keyed on, and the scope
// matches the two by it. The GPS code is next, which for many fields outside
// the ICAO system is the same four characters with a digit in them, and
// OurAirports' own ident is the last resort.
func identity(icao, gps, ident string) (string, bool) {
	switch {
	case charsOK(icao, icaoLen, icaoLen, isUpper):
		return icao, true
	case charsOK(gps, icaoLen, icaoLen, isUpperDigit):
		return gps, true
	case charsOK(ident, 1, maxAirportIdent, isAirportByte):
		return ident, true
	default:
		return "", false
	}
}

// keptRunways reads runways.csv and keeps what passes the filter.
func keptRunways(source io.Reader, codes map[string]string) ([]Runway, error) {
	data, err := openTable(source, colAirport, colWidth, colSurface, colClosed,
		colLowIdent, colLowLat, colLowLon, colHighIdent, colHighLat, colHighLon)
	if err != nil {
		return nil, err
	}

	var list []Runway

	err = data.each(func(r row) {
		if runway, ok := r.runway(codes); ok {
			list = append(list, runway)
		}
	})
	if err != nil {
		return nil, err
	}

	return list, nil
}

// runway applies the filter to one record.
func (r row) runway(codes map[string]string) (Runway, bool) {
	airport, known := codes[r.get(colAirport)]
	if !known || r.get(colClosed) != notClosed || !hardSurface(r.get(colSurface)) {
		return Runway{}, false
	}

	low, high := asciiUpper(r.get(colLowIdent)), asciiUpper(r.get(colHighIdent))
	if !charsOK(low, 1, maxDesignator, isUpperDigit) || !charsOK(high, 1, maxDesignator, isUpperDigit) {
		return Runway{}, false
	}

	grid, ok := r.ends()
	if !ok {
		return Runway{}, false
	}

	return Runway{
		Airport:   airport,
		LowIdent:  low,
		HighIdent: high,
		Low:       point(grid.lowLat, grid.lowLon),
		High:      point(grid.highLat, grid.highLon),
		WidthFt:   width(r.get(colWidth)),
	}, true
}

// ends reads the four coordinates onto the grid and applies the geometric
// rules.
func (r row) ends() (ends, bool) {
	var grid ends

	for _, field := range []struct {
		column string
		limit  float64
		into   *int64
	}{
		{colLowLat, maxLat, &grid.lowLat},
		{colLowLon, maxLon, &grid.lowLon},
		{colHighLat, maxLat, &grid.highLat},
		{colHighLon, maxLon, &grid.highLon},
	} {
		degrees, err := strconv.ParseFloat(r.get(field.column), 64)
		if err != nil || math.IsNaN(degrees) || math.Abs(degrees) > field.limit {
			return ends{}, false
		}

		*field.into = int64(math.Round(degrees * unit))
	}

	return grid, grid.valid()
}

// width reads a published width, and answers zero for anything that is not a
// believable one. OurAirports has blanks, decimals and the odd 9999.
func width(text string) int {
	feet, err := strconv.Atoi(text)
	if err != nil || feet < 1 || feet > maxWidthFt {
		return 0
	}

	return feet
}

// hardSurface reports whether the surface text names pavement.
//
// OurAirports' surface is free text: "ASP", "ASPH-G", "CONC/ASPH", "Asphalt",
// "PEM" for partly concrete, asphalt or bitumen-bound macadam, "COM" and "COP"
// for composites. The first word decides it, which is the surface the strip is
// mostly made of. Turf, gravel, dirt, water and the unknowns are left out: the
// scope draws the strips an airliner lands on, and the large and medium
// airports it keeps have no turf strip worth a line on the picture.
func hardSurface(text string) bool {
	words := strings.FieldsFunc(asciiUpper(strings.TrimSpace(text)), func(char rune) bool {
		return strings.ContainsRune(surfaceSplits, char)
	})
	if len(words) == 0 {
		return false
	}

	switch words[0] {
	case "ASP", "ASPH", "ASPHALT", "BIT", "BITUM", "BITUMEN", "CON", "CONC", "CONCRETE",
		"PEM", "MAC", "TAR", "PAVED", "COM", "COP":
		return true
	default:
		return false
	}
}
