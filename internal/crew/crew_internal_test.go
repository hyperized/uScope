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
