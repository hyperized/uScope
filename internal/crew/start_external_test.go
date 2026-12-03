package crew_test

import (
	"fmt"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperized/uScope/internal/crew"
)

// tally is what a piece of work writes down so a test can hold a Start to
// Run's promises: every piece once, worker numbers in range, no two calls
// with one worker number at a time.
type tally struct {
	done   []atomic.Int32
	inside []atomic.Int32
	total  atomic.Int32

	clash, outside atomic.Bool
}

func newTally(team *crew.Crew, count int) *tally {
	return &tally{done: make([]atomic.Int32, max(count, 0)), inside: make([]atomic.Int32, team.Workers())}
}

func (l *tally) work(worker, piece int) {
	if worker < 0 || worker >= len(l.inside) {
		l.outside.Store(true)

		return
	}

	if l.inside[worker].Add(1) != 1 {
		l.clash.Store(true)
	}

	l.done[piece].Add(1)
	l.total.Add(1)
	l.inside[worker].Add(-1)
}

func (l *tally) check(t *testing.T) {
	t.Helper()

	if l.outside.Load() {
		t.Fatal("a worker number outside zero to Workers()-1")
	}

	if l.clash.Load() {
		t.Fatal("two calls with the same worker number ran at once")
	}

	for piece := range l.done {
		if got := l.done[piece].Load(); got != 1 {
			t.Fatalf("piece %d of %d done %d times, want once", piece, len(l.done), got)
		}
	}
}

// TestStartFinishDoesEveryPieceOnce runs many small jobs back to back
// through Start and Finish, with and without something for the caller to do
// in between, and holds them to what Run promises.
func TestStartFinishDoesEveryPieceOnce(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name    string
		helpers int
		spin    time.Duration
	}{
		{name: "no helpers", helpers: 0, spin: crew.DefaultSpin},
		{name: "one helper", helpers: 1, spin: crew.DefaultSpin},
		{name: "three helpers, no spin", helpers: 3, spin: 0},
		{name: "seven helpers, long spin", helpers: 7, spin: time.Millisecond},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			team := crew.New(testCase.helpers, crew.WithSpin(testCase.spin))
			defer team.Close()

			for round := range 300 {
				log := newTally(team, 1+round%70)
				team.Start(len(log.done), log.work)

				if round%3 == 0 {
					runtime.Gosched()
				}

				team.Finish()
				log.check(t)
			}
		})
	}
}

// TestStartLeavesTheWorkToTheHelpers holds Start to not doing the work
// itself: with helpers the pieces get done while the caller only waits, and
// without any nothing runs until Finish.
func TestStartLeavesTheWorkToTheHelpers(t *testing.T) {
	t.Parallel()

	const count = 9

	team := crew.New(2)
	defer team.Close()

	log := newTally(team, count)
	team.Start(count, log.work)

	deadline := time.Now().Add(5 * time.Second)
	for log.total.Load() != count && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	if got := log.total.Load(); got != count {
		t.Errorf("%d of %d pieces done by the helpers before Finish", got, count)
	}

	team.Finish()
	log.check(t)

	alone := crew.New(0)
	defer alone.Close()

	log = newTally(alone, count)
	alone.Start(count, log.work)

	if got := log.total.Load(); got != 0 {
		t.Errorf("Start with no helpers did %d pieces itself, want none before Finish", got)
	}

	alone.Finish()
	log.check(t)
}

// TestStartNothing holds a count of zero or less to calling nothing, in
// Start and in the Finish after it.
func TestStartNothing(t *testing.T) {
	t.Parallel()

	team := crew.New(2)
	defer team.Close()

	for _, count := range []int{0, -3} {
		team.Start(count, func(int, int) { t.Errorf("work called for a count of %d", count) })
		team.Finish()
	}
}

// TestFinishWithoutStart holds a Finish with nothing to finish, and a
// second Finish after the first, to doing nothing.
func TestFinishWithoutStart(t *testing.T) {
	t.Parallel()

	team := crew.New(2)
	defer team.Close()

	team.Finish()

	log := newTally(team, 5)
	team.Start(5, log.work)
	team.Finish()
	team.Finish()
	log.check(t)
}

// TestStartPanicsPastMaxCount holds the one programming error Start refuses.
func TestStartPanicsPastMaxCount(t *testing.T) {
	t.Parallel()

	team := crew.New(1)
	defer team.Close()

	defer func() {
		if recover() == nil {
			t.Error("Start(MaxCount+1) did not panic")
		}
	}()

	team.Start(crew.MaxCount+1, func(int, int) {})
}

// TestStartAtMaxCount holds the largest count on the largest crew to every
// piece once, which is where the counter's headroom is thinnest, and then
// goes on offering it for a second. One round rarely has a helper park
// and then be woken with the pieces already gone, which is what once
// carried the counter into the count; a second of rounds failed seven
// times in eight with that fault put back.
func TestStartAtMaxCount(t *testing.T) {
	t.Parallel()

	team := crew.New(crew.MaxHelpers)
	defer team.Close()

	log := newTally(team, crew.MaxCount)
	team.Start(crew.MaxCount, log.work)
	team.Finish()
	log.check(t)

	// A count per worker, each on a cache line of its own, so the pieces go
	// as fast as they can be taken: the quicker they are gone, the likelier
	// a helper is woken to find none.
	done := make([]struct {
		pieces int64
		_      [120]byte
	}, team.Workers())
	count := func(worker, _ int) { done[worker].pieces++ }
	rounds := int64(0)

	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); rounds++ {
		team.Start(crew.MaxCount, count)
		team.Finish()
	}

	total := int64(0)
	for index := range done {
		total += done[index].pieces
	}

	if want := rounds * crew.MaxCount; total != want {
		t.Errorf("%d pieces done in %d rounds at MaxCount, want %d", total, rounds, want)
	}
}

// TestStartFinishesTheStartBefore holds a Start, and a Run, that come while
// an earlier Start is unfinished to finishing it first: the earlier pieces
// are all done before any of the later ones runs.
func TestStartFinishesTheStartBefore(t *testing.T) {
	t.Parallel()

	const count = 40

	for _, helpers := range []int{0, 3} {
		team := crew.New(helpers)

		for round := range 200 {
			first, early := newTally(team, count), atomic.Bool{}
			second := func(int, int) {
				if first.total.Load() != count {
					early.Store(true)
				}
			}

			team.Start(count, first.work)

			if round%2 == 0 {
				team.Start(count, second)
				team.Finish()
			} else {
				team.Run(count, second)
			}

			first.check(t)

			if early.Load() {
				t.Fatalf("%d helpers: a later piece ran before the earlier Start was finished", helpers)
			}
		}

		team.Close()
	}
}

// TestCloseWithAStartUnfinished closes a crew between a Start and its
// Finish: the helpers have to go, and Finish still has to see every piece
// done exactly once.
//
//nolint:paralleltest // counts the process's goroutines.
func TestCloseWithAStartUnfinished(t *testing.T) {
	before := runtime.NumGoroutine()

	for range 50 {
		team := crew.New(4)
		log := newTally(team, 60)

		team.Start(60, log.work)
		team.Close()
		team.Finish()
		log.check(t)
	}

	if got := goroutinesAfter(before); got > before {
		t.Errorf("%d goroutines after Close with a Start unfinished, %d before New", got, before)
	}
}

// TestStartNeverStalls is TestRunNeverStalls for Start and Finish, where a
// lost wake-up would leave the caller doing everything and a miscounted
// helper would leave Finish waiting for ever.
//
//nolint:paralleltest // sets GOMAXPROCS.
func TestStartNeverStalls(t *testing.T) {
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(0))

	const runs = 2000

	for _, procs := range []int{1, 2, 3} {
		runtime.GOMAXPROCS(procs)

		for _, helpers := range []int{1, 3, 7} {
			t.Run(fmt.Sprintf("procs%d/helpers%d", procs, helpers), func(t *testing.T) {
				team := crew.New(helpers)
				defer team.Close()

				watched(t, func(progress *atomic.Int64) {
					for round := range runs {
						checkStartSum(t, team, 1+round%(helpers+4))
						progress.Add(1)
					}
				})
			})
		}
	}
}

// checkStartSum starts count pieces, finishes them, and wants each done
// once, by its sum.
func checkStartSum(t *testing.T, team *crew.Crew, count int) {
	t.Helper()

	var sum atomic.Int64

	team.Start(count, func(_, piece int) { sum.Add(int64(piece) + 1) })
	team.Finish()

	if got, want := sum.Load(), int64(count*(count+1)/2); got != want {
		t.Fatalf("Start(%d) did pieces summing to %d, want %d", count, got, want)
	}
}
