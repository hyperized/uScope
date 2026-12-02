package main

import (
	"errors"
	"flag"
	"fmt"

	"github.com/hyperized/uScope/internal/radar"
)

// The --draw-workers range. One draws as uScope always has; the ceiling is
// the radar's own.
const (
	defaultDrawWorkers = 1
	minDrawWorkers     = 1
	maxDrawWorkers     = radar.MaxDrawWorkers
)

// errDrawWorkers refuses a --draw-workers count outside its range.
var errDrawWorkers = errors.New(appName + ": --draw-workers out of range")

// bindDrawWorkers registers --draw-workers.
func bindDrawWorkers(set *flag.FlagSet, raw *int) {
	set.IntVar(raw, "draw-workers", defaultDrawWorkers,
		fmt.Sprintf("draw each frame on this many cores, %d to %d; the picture is the same, "+
			"each frame takes less time and a little more CPU in all", minDrawWorkers, maxDrawWorkers))
}

// checkDrawWorkers range-checks --draw-workers.
func checkDrawWorkers(workers int) error {
	if workers < minDrawWorkers || workers > maxDrawWorkers {
		return fmt.Errorf("%w: got %d, want %d to %d", errDrawWorkers, workers, minDrawWorkers, maxDrawWorkers)
	}

	return nil
}
