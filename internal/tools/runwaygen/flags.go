package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
)

const (
	// defaultBase is where OurAirports' data is published. The site's own
	// downloads redirect to the same files; this is the copy that serves them
	// directly.
	defaultBase   = "https://davidmegginson.github.io/ourairports-data"
	defaultOutput = "pkg/runways/runways.bin.gz"
)

var (
	// errEmptyPath is returned for a flag given as an empty string.
	errEmptyPath = errors.New(name + ": value must not be empty")

	// errOnePath is returned when only one of the two input paths is given,
	// since a half-local run would download the other and mix the two.
	errOnePath = errors.New(name + ": -airports and -runways go together")
)

// paths is the validated command line.
type paths struct {
	airports string
	runways  string
	base     string
	output   string
}

// parse declares the flags and validates what landed in them.
//
// ContinueOnError rather than ExitOnError, so a bad flag comes back as an
// error the caller turns into an exit code instead of flag calling os.Exit
// from underneath a test.
func parse(args []string, output io.Writer) (paths, error) {
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(output)

	chosen := paths{}
	set.StringVar(&chosen.airports, "airports", "",
		"OurAirports airports.csv to read; with -runways, nothing is downloaded")
	set.StringVar(&chosen.runways, "runways", "",
		"OurAirports runways.csv to read; with -airports, nothing is downloaded")
	set.StringVar(&chosen.base, "base", defaultBase,
		"https URL the two CSVs are downloaded from, when no paths are given")
	set.StringVar(&chosen.output, "out", defaultOutput,
		"packed runways file to write")

	if err := set.Parse(args); err != nil {
		return paths{}, fmt.Errorf("%s: parsing flags: %w", name, err)
	}

	return chosen, chosen.check()
}

// check refuses an empty -base or -out, and a lone input path. Those flags
// given as "" are somebody's unset shell variable, not a request to open a
// file named nothing.
func (p paths) check() error {
	if p.output == "" {
		return fmt.Errorf("%w: -out", errEmptyPath)
	}

	if p.base == "" {
		return fmt.Errorf("%w: -base", errEmptyPath)
	}

	if (p.airports == "") != (p.runways == "") {
		return errOnePath
	}

	return nil
}
