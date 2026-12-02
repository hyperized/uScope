//go:build !unix

package canvas_test

import "time"

// processCPU is not measured off unix; the benchmarks report zero.
func processCPU() time.Duration { return 0 }
