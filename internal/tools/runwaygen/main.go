// Command runwaygen packs OurAirports' runways into the file pkg/runways
// embeds.
//
// It is deliberately thin. Reading the CSVs, filtering them and encoding the
// result all live in pkg/runways, where they are tested; this is the flags,
// the download and the line of output that says what came out. It is the only
// code in the repository that talks to the network, and it talks to one host.
//
// Run it through `make runway-data`. See pkg/runways/README.md for the
// provenance and the licence.
package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"

	"github.com/hyperized/uScope/pkg/runways"
)

const (
	name = "runwaygen"

	exitOK      = 0
	exitFailure = 1
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)

		os.Exit(exitFailure)
	}

	os.Exit(exitOK)
}

// run reads or downloads the two CSVs, builds the runways and writes the
// packed file.
//
// It takes its arguments and its output stream rather than reading os.Args
// and printing, which is what lets a test drive the whole generator over a
// fixture in testdata.
func run(args []string, stdout io.Writer) error {
	chosen, err := parse(args, stdout)
	if err != nil {
		return err
	}

	return generate(context.Background(), chosen, newFetcher(), stdout)
}

// generate is run after the flags: it takes the fetcher so a test can point
// it at a local server.
func generate(ctx context.Context, chosen paths, from *fetcher, stdout io.Writer) error {
	var (
		list []runways.Runway
		err  error
	)

	if chosen.airports != "" {
		list, err = buildFiles(chosen.airports, chosen.runways)
	} else {
		list, err = buildRemote(ctx, from, chosen.base)
	}

	if err != nil {
		return err
	}

	return write(chosen.output, list, stdout)
}

// buildFiles builds from two CSVs already on disk.
func buildFiles(airportsPath, runwaysPath string) ([]runways.Runway, error) {
	airports, err := os.Open(airportsPath) //nolint:gosec // operator-supplied input path.
	if err != nil {
		return nil, fmt.Errorf("%s: opening the airports: %w", name, err)
	}

	defer func() { _ = airports.Close() }()

	runwayFile, err := os.Open(runwaysPath) //nolint:gosec // operator-supplied input path.
	if err != nil {
		return nil, fmt.Errorf("%s: opening the runways: %w", name, err)
	}

	defer func() { _ = runwayFile.Close() }()

	list, err := runways.Build(airports, runwayFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	return list, nil
}

// buildRemote builds straight off the two downloads, without a copy on disk.
// Build reads the airports to the end before it touches the runways, so the
// second connection waits a few seconds, well inside the client's timeout.
func buildRemote(ctx context.Context, from *fetcher, base string) ([]runways.Runway, error) {
	airports, err := from.open(ctx, base, airportsFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	defer func() { _ = airports.Close() }()

	runwayBody, err := from.open(ctx, base, runwaysFile)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	defer func() { _ = runwayBody.Close() }()

	list, err := runways.Build(airports, runwayBody)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}

	return list, nil
}

// write packs the runways into the file and reports the tally.
//
// The file is created rather than written in place through a temporary and a
// rename: this is a generator run by hand into a working tree, so a failed
// run leaving a short file is a `git checkout` away from fixed.
func write(path string, list []runways.Runway, stdout io.Writer) error {
	// The path is whatever the operator passed to -out. Picking it is the
	// point of that flag.
	file, err := os.Create(path) //nolint:gosec // operator-supplied output path.
	if err != nil {
		return fmt.Errorf("%s: creating %s: %w", name, path, err)
	}

	return encode(file, path, list, stdout)
}

// encode packs the runways into an open sink, closes it, and reports the tally
// on stdout.
//
// The file is packed into memory first so the byte count is known and so the
// sink sees one write. It is split from write so a test can hand it a sink
// that fails: write opens a real file from a path, and there is no path that
// succeeds at os.Create and then refuses the write that follows.
func encode(out io.WriteCloser, path string, list []runways.Runway, stdout io.Writer) error {
	var packed bytes.Buffer

	if err := runways.Encode(&packed, list); err != nil {
		_ = out.Close()

		return fmt.Errorf("%s: encoding %s: %w", name, path, err)
	}

	if _, err := out.Write(packed.Bytes()); err != nil {
		_ = out.Close()

		return fmt.Errorf("%s: writing %s: %w", name, path, err)
	}

	if err := out.Close(); err != nil {
		return fmt.Errorf("%s: closing %s: %w", name, path, err)
	}

	_, _ = fmt.Fprintf(stdout, "wrote %s: %d runways at %d airports, %d bytes\n",
		path, len(list), airportCount(list), packed.Len())

	return nil
}

// airportCount is how many distinct airports the runways belong to.
func airportCount(list []runways.Runway) int {
	seen := make(map[string]struct{}, len(list))
	for index := range list {
		seen[list[index].Airport] = struct{}{}
	}

	return len(seen)
}
