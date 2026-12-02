package main

import (
	"errors"
	"strconv"
	"testing"

	"github.com/hyperized/uScope/internal/radar"
)

// TestParseFlagsDrawWorkers checks --draw-workers defaults to one, takes
// every count in its range, and refuses anything outside it with its own
// sentinel.
func TestParseFlagsDrawWorkers(t *testing.T) {
	t.Parallel()

	cfg, err := parseFlags(nil)
	if err != nil {
		t.Fatalf("parseFlags(nil): %v", err)
	}

	if cfg.drawWorkers != 1 {
		t.Errorf("default drawWorkers = %d, want 1", cfg.drawWorkers)
	}

	for _, workers := range []int{1, 2, 4, radar.MaxDrawWorkers} {
		args := []string{"--draw-workers", strconv.Itoa(workers)}

		cfg, err := parseFlags(args)
		if err != nil {
			t.Fatalf("parseFlags(%v): %v", args, err)
		}

		if cfg.drawWorkers != workers {
			t.Errorf("parseFlags(%v) drawWorkers = %d, want %d", args, cfg.drawWorkers, workers)
		}
	}

	for _, workers := range []int{0, -1, radar.MaxDrawWorkers + 1, 1000} {
		args := []string{"--draw-workers", strconv.Itoa(workers)}

		if _, err := parseFlags(args); !errors.Is(err, errDrawWorkers) {
			t.Errorf("parseFlags(%v) error = %v, want errDrawWorkers", args, err)
		}
	}
}
