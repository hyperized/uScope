package crew

import (
	"testing"
	"time"
)

// TestWithSpinIgnoresNegative holds the option to its contract: a duration
// it cannot use leaves the default.
func TestWithSpinIgnoresNegative(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		spin time.Duration
		want time.Duration
	}{
		{spin: -time.Second, want: DefaultSpin},
		{spin: 0, want: 0},
		{spin: time.Millisecond, want: time.Millisecond},
	} {
		team := New(0, WithSpin(testCase.spin))
		if got := team.team.spin; got != testCase.want {
			t.Errorf("WithSpin(%v) left spin at %v, want %v", testCase.spin, got, testCase.want)
		}

		team.Close()
	}
}

// TestParkSeesWorkThatArrivedWhileFallingAsleep puts work on offer in the
// gap between a helper marking itself asleep and its last look, with nobody
// to send a token, and wants the helper to take the work instead of sleeping.
//
//nolint:paralleltest // rewrites the beforeLook seam.
func TestParkSeesWorkThatArrivedWhileFallingAsleep(t *testing.T) {
	shared := &team{}
	hand := &helper{wake: make(chan struct{}, 1)}

	beforeLook = func() { shared.state.Store(1 << countBits) }
	defer func() { beforeLook = func() {} }()

	if !shared.park(hand) {
		t.Fatal("park reported the crew closed")
	}

	if hand.asleep.Load() {
		t.Error("the helper is still marked asleep after taking the work")
	}
}

// TestParkTakesTheTokenWhenRouseWins has rouse run in that same gap, so the
// helper finds itself already woken and must swallow the token rouse sent,
// or the next park would return at once on a stale one.
//
//nolint:paralleltest // rewrites the beforeLook seam.
func TestParkTakesTheTokenWhenRouseWins(t *testing.T) {
	hand := &helper{wake: make(chan struct{}, 1)}
	shared := &team{helpers: []*helper{hand}}

	beforeLook = func() {
		shared.state.Store(1 << countBits)
		shared.rouse()
	}
	defer func() { beforeLook = func() {} }()

	if !shared.park(hand) {
		t.Fatal("park reported the crew closed")
	}

	if len(hand.wake) != 0 {
		t.Error("the token rouse sent is still waiting, so the next park would not sleep")
	}
}

// TestParkWakesOnClose holds a parked helper to report the crew closed.
//
//nolint:paralleltest // rewrites the beforeLook seam.
func TestParkWakesOnClose(t *testing.T) {
	hand := &helper{wake: make(chan struct{}, 1)}
	shared := &team{helpers: []*helper{hand}}

	beforeLook = func() { shared.closed.Store(true) }
	defer func() { beforeLook = func() {} }()

	if shared.park(hand) {
		t.Error("park after Close reported work")
	}
}

// TestRunAfterCloseIsSerial holds Run on a closed crew to the caller alone.
func TestRunAfterCloseIsSerial(t *testing.T) {
	t.Parallel()

	team := New(3)
	team.Close()

	team.Run(5, func(worker, _ int) {
		if worker != 0 {
			t.Errorf("worker %d ran on a closed crew", worker)
		}
	})
}

// TestCounterHasRoomForEveryLook takes every piece of the largest Run and
// then makes the one look past the end that each of the most workers a crew
// can have makes, and wants none of those looks to find a piece. When the
// headroom was one short, the last look carried into the count, and helpers
// in TestRunAtMaxCount ran pieces again after Run had dropped its work.
func TestCounterHasRoomForEveryLook(t *testing.T) {
	t.Parallel()

	var shared team

	shared.state.Store(uint64(MaxCount)<<countBits | MaxCount)

	for look := range MaxHelpers + 1 {
		state := shared.state.Add(1)
		if piece := int(state&pieceMask) - 1; piece < int(state>>countBits) {
			t.Fatalf("look %d past the end found piece %d", look, piece)
		}
	}
}

// TestAWakeWithNothingOnOfferTakesNoLook wakes a parked helper again and
// again while every piece is gone, and wants the piece counter left where
// it was.
//
// Rouse walks the helpers one at a time, so on a large crew the pieces can
// be gone before it reaches the last of them. A helper that had already
// looked past the end, parked, and was then reached by that same rouse used
// to take the wake on trust and look a second time. MaxCount leaves room for
// one look a worker, so at MaxCount with MaxHelpers the extra look carried
// into the count, offered pieces again, and a helper ran one after the
// caller had dropped its work. It showed as a nil call in two of about
// sixty race runs of this package on a loaded machine.
func TestAWakeWithNothingOnOfferTakesNoLook(t *testing.T) {
	t.Parallel()

	crew := New(1)
	defer crew.Close()

	shared, hand := crew.team, crew.team.helpers[0]

	// One piece, already taken.
	const gone = 1<<countBits | 1

	shared.state.Store(gone)

	for wake := range 200 {
		deadline := time.Now().Add(5 * time.Second)
		for !hand.asleep.Load() && time.Now().Before(deadline) {
			time.Sleep(50 * time.Microsecond)
		}

		if !hand.asleep.Load() {
			t.Fatalf("the helper did not park before wake %d", wake)
		}

		shared.rouse()
	}

	if got := shared.state.Load(); got != gone {
		t.Errorf("the helper looked %d times after wakes that offered nothing, want none", got-gone)
	}
}

// TestFinishJoinsOncePerOffer reads the state word to hold Finish to one
// look past the end for each Start. A Finish that forgot it had finished
// would look again every time it was called, and so would the Finish at
// the top of every Run and Start after it; MaxCount has room for one look
// a worker.
func TestFinishJoinsOncePerOffer(t *testing.T) {
	t.Parallel()

	const count = 3

	crew := New(0)
	defer crew.Close()

	crew.Start(count, func(int, int) {})

	if !crew.started {
		t.Fatal("Start left nothing for Finish to finish")
	}

	crew.Finish()

	// Every piece taken, and the caller's one look past them.
	const done = count<<countBits | (count + 1)

	if got := crew.team.state.Load(); got != done || crew.started {
		t.Fatalf("after Finish the state is %#x and started %v, want %#x and false", got, crew.started, done)
	}

	crew.Finish()
	crew.Start(0, func(int, int) {})

	if got := crew.team.state.Load(); got != done {
		t.Errorf("a Finish with nothing to finish looked for pieces: state %#x, want %#x", got, done)
	}
}
