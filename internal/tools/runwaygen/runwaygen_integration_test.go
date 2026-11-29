//go:build integration

package main

import (
	"bufio"
	"slices"
	"strings"
	"testing"

	"github.com/hyperized/uScope/pkg/runways"
)

// TestIntegrationRealDownload fetches the two real files through the real
// fetcher and checks they still carry what Build needs. It is what notices
// OurAirports renaming a column, which the fixtures cannot.
func TestIntegrationRealDownload(t *testing.T) {
	t.Parallel()

	from := newFetcher()

	for file, columns := range map[string][]string{
		airportsFile: {"ident", "type", "icao_code", "gps_code"},
		runwaysFile: {
			"airport_ident", "width_ft", "surface", "closed", "le_ident", "le_latitude_deg",
			"le_longitude_deg", "he_ident", "he_latitude_deg", "he_longitude_deg",
		},
	} {
		body, err := from.open(t.Context(), defaultBase, file)
		if err != nil {
			t.Fatalf("open(%s) error = %v, want nil", file, err)
		}

		header, err := bufio.NewReader(body).ReadString('\n')
		_ = body.Close()

		if err != nil {
			t.Fatalf("reading the %s header error = %v, want nil", file, err)
		}

		have := strings.Split(strings.ReplaceAll(strings.TrimSpace(header), `"`, ""), ",")
		for _, column := range columns {
			if !slices.Contains(have, column) {
				t.Errorf("%s header = %q, want the column %q", file, header, column)
			}
		}
	}

	list, err := buildRemote(t.Context(), from, defaultBase)
	if err != nil {
		t.Fatalf("buildRemote() error = %v, want nil", err)
	}

	if len(list) <= 1000 {
		t.Errorf("buildRemote() = %d runways, want more than 1000", len(list))
	}

	found := slices.ContainsFunc(list, func(runway runways.Runway) bool {
		return runway.Airport == "EHAM" && runway.LowIdent == "18R" && runway.HighIdent == "36L"
	})
	if !found {
		t.Error("buildRemote() has no EHAM 18R/36L, want one")
	}
}
