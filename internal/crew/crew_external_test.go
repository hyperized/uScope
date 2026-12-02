package crew_test

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperized/uScope/internal/crew"
)

// TestRunDoesEveryPieceOnce runs many small jobs back to back, which is the
// shape of a frame's flushes, and wants each piece done exactly once, by a
// worker number in range, never by two calls with the same number at once.
func TestRunDoesEveryPieceOnce(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		helpers int
		spin    time.Duration
	}{
		{name: "no helpers", helpers: 0, spin: crew.DefaultSpin},
		{name: "three helpers, default spin", helpers: 3, spin: crew.DefaultSpin},
		{name: "three helpers, no spin", helpers: 3, spin: 0},
		{name: "seven helpers, long spin", helpers: 7, spin: time.Millisecond},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			team := crew.New(testCase.helpers, crew.WithSpin(testCase.spin))
			defer team.Close()

			if got, want := team.Workers(), testCase.helpers+1; got != want {
				t.Fatalf("Workers() = %d, want %d", got, want)
			}

			for round := range 300 {
				checkRun(t, team, 1+round%70)
			}
		})
	}
}

func checkRun(t *testing.T, team *crew.Crew, count int) {
	t.Helper()

	done := make([]atomic.Int32, count)
	inside := make([]atomic.Int32, team.Workers())

	var clash, outside atomic.Bool

	team.Run(count, func(worker, piece int) {
		if worker < 0 || worker >= len(inside) {
			outside.Store(true)

			return
		}

		if inside[worker].Add(1) != 1 {
			clash.Store(true)
		}

		done[piece].Add(1)
		inside[worker].Add(-1)
	})

	if outside.Load() {
		t.Fatal("a worker number outside zero to Workers()-1")
	}

	if clash.Load() {
		t.Fatal("two calls with the same worker number ran at once")
	}

	for piece := range done {
		if got := done[piece].Load(); got != 1 {
			t.Fatalf("piece %d of %d done %d times, want once", piece, count, got)
		}
	}
}

// TestRunNothing holds that a count of zero or less calls nothing.
func TestRunNothing(t *testing.T) {
	t.Parallel()

	team := crew.New(2)
	defer team.Close()

	for _, count := range []int{0, -3} {
		team.Run(count, func(int, int) { t.Errorf("work called for a count of %d", count) })
	}
}

// TestRunPanicsPastMaxCount holds the one programming error Run refuses.
func TestRunPanicsPastMaxCount(t *testing.T) {
	t.Parallel()

	team := crew.New(1)
	defer team.Close()

	defer func() {
		if recover() == nil {
			t.Error("Run(MaxCount+1) did not panic")
		}
	}()

	team.Run(crew.MaxCount+1, func(int, int) {})
}

// TestRunAtMaxCount holds the largest count to every piece once, which is
// where the counter's headroom is thinnest.
func TestRunAtMaxCount(t *testing.T) {
	t.Parallel()

	team := crew.New(crew.MaxHelpers + 10)
	defer team.Close()

	if got := team.Workers(); got != crew.MaxHelpers+1 {
		t.Fatalf("Workers() = %d with more helpers asked than MaxHelpers, want %d", got, crew.MaxHelpers+1)
	}

	checkRun(t, team, crew.MaxCount)
}

// TestCloseStopsHelpers holds Close to its word: the helpers are gone when it
// returns, and Run still works afterwards on the caller alone.
//
//nolint:paralleltest // counts the process's goroutines.
func TestCloseStopsHelpers(t *testing.T) {
	before := runtime.NumGoroutine()

	team := crew.New(4)
	checkRun(t, team, 40)
	team.Close()
	team.Close()

	if got := goroutinesAfter(before); got > before {
		t.Errorf("%d goroutines after Close, %d before New", got, before)
	}

	checkRun(t, team, 40)
}

// goroutinesAfter waits up to a second for the process to be back to at
// most want goroutines and returns how many it has. Close returns once each
// helper has run its last line, which can be a moment before the runtime
// stops counting it.
func goroutinesAfter(want int) int {
	deadline := time.Now().Add(time.Second)
	for runtime.NumGoroutine() > want && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	return runtime.NumGoroutine()
}

// TestCleanupStopsHelpers drops a crew without Close and wants its helpers
// gone once the collector has run the cleanup.
//
//nolint:paralleltest // counts the process's goroutines.
func TestCleanupStopsHelpers(t *testing.T) {
	before := runtime.NumGoroutine()

	func() {
		team := crew.New(4)
		checkRun(t, team, 40)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		runtime.GC() //nolint:revive // the cleanup under test only runs after a collection.
		time.Sleep(10 * time.Millisecond)
	}

	if got := runtime.NumGoroutine(); got > before {
		t.Errorf("%d goroutines after the crew was dropped, %d before New", got, before)
	}
}
