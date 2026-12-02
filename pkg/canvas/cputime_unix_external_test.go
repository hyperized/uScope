//go:build unix

package canvas_test

import (
	"syscall"
	"time"
)

// processCPU is the CPU time every thread of the process has used so far,
// user and system together.
func processCPU() time.Duration {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0
	}

	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}
