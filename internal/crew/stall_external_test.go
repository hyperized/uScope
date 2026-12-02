package crew_test

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperized/uScope/internal/crew"
)

// stallAfter is how long a Run may go without returning before the watchdog
// calls it a stall. A Run here does a handful of trivial pieces, so even
// under the race detector on one processor it returns in microseconds.
const stallAfter = time.Second

// TestRunNeverStalls drives thousands of short runs through crews of one to
// seven helpers, with fewer pieces than helpers, as many, and more, on one,
// two and three processors, with the spin off, at its default and long.
// Scarce processors are where a lost wake-up or a caller waiting on a
// helper that never gets to run would show, so a watchdog fails the test,
// with every goroutine's stack, if any Run takes longer than stallAfter.
//
//nolint:paralleltest // sets GOMAXPROCS.
func TestRunNeverStalls(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))

	const runs = 2000

	for _, procs := range []int{1, 2, 3} {
		runtime.GOMAXPROCS(procs)

		for _, spin := range []time.Duration{0, crew.DefaultSpin, 5 * time.Millisecond} {
			for _, helpers := range []int{1, 2, 3, 7} {
				t.Run(fmt.Sprintf("procs%d/spin%v/helpers%d", procs, spin, helpers), func(t *testing.T) {
					team := crew.New(helpers, crew.WithSpin(spin))
					defer team.Close()

					watched(t, func(progress *atomic.Int64) {
						for round := range runs {
							checkSum(t, team, 1+round%(helpers+4))
							progress.Add(1)
						}
					})
				})
			}
		}
	}
}

// checkSum runs count pieces and wants each done once, by its sum.
func checkSum(t *testing.T, team *crew.Crew, count int) {
	t.Helper()

	var sum atomic.Int64

	team.Run(count, func(_, piece int) { sum.Add(int64(piece) + 1) })

	if got, want := sum.Load(), int64(count*(count+1)/2); got != want {
		t.Fatalf("Run(%d) did pieces summing to %d, want %d", count, got, want)
	}
}

// watched runs body, which counts its progress, and panics with every
// goroutine's stack if the count stands still for stallAfter.
func watched(t *testing.T, body func(progress *atomic.Int64)) {
	t.Helper()

	var progress atomic.Int64

	done := make(chan struct{})
	defer close(done)

	go func() {
		last, since := int64(-1), time.Now()

		for {
			select {
			case <-done:
				return
			case <-time.After(stallAfter / 10):
			}

			if now := progress.Load(); now != last {
				last, since = now, time.Now()

				continue
			}

			if time.Since(since) > stallAfter {
				stacks := make([]byte, 1<<20)
				panic(fmt.Sprintf("crew: Run stalled after %d runs\n%s", last, stacks[:runtime.Stack(stacks, true)]))
			}
		}
	}()

	body(&progress)
}
