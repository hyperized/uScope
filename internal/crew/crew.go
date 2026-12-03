// Package crew shares numbered pieces of work out between the goroutine that
// asks for them and a few helper goroutines that live as long as the crew.
//
// The design choice worth knowing is how a helper waits. By default it parks
// as soon as there is nothing to take, and Run wakes it; Run never waits for
// a helper to wake before starting on the work itself, so a slow wake costs
// a helper's share of the work and never the caller's time. WithSpin lets a
// helper keep looking for a while before it parks, which starts the next
// piece of work sooner at the price of CPU spent looking. On a four-core
// board drawing a frame in bands beside a video encoder, a 50 microsecond
// spin measured as worth nothing either way, and on a machine with fewer
// processors than helpers a spinning helper holds a processor that the one
// doing the work needs, so the spin is off unless asked for.
package crew

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultSpin is how long a helper keeps looking for work after it last
// found some, unless WithSpin says otherwise: not at all.
const DefaultSpin = 0

// MaxCount is the most pieces one Run can share out. The counter the pieces
// are taken from shares a word with the count, sixteen bits each, and leaves
// headroom for every worker, the caller and MaxHelpers helpers, to look once
// past the end. One look more would carry the counter into the count, and
// the crew would hand out the pieces a second time.
const MaxCount = pieceMask - (MaxHelpers + 1)

// MaxHelpers is the most helpers New starts. Each helper may add one to the
// piece counter after the last piece is gone, and the counter has room for
// this many such looks past the count.
const MaxHelpers = 255

// countBits is the width of the count and of the next-piece counter in the
// state word.
const countBits = 16

// pieceMask picks the next-piece counter out of the state word.
const pieceMask = 1<<countBits - 1

// Crew is the handle on a set of helper goroutines.
//
// Run, Start and Finish are called from one goroutine, the caller's. Close
// may be called from any goroutine once Run has returned. Between a Start
// and its Finish it is safe too: the helpers leave when the pieces they
// hold are done, and Finish does whatever they left. A crew nobody holds is
// stopped by the garbage collector, so forgetting Close leaks nothing for
// long; a crew is held for as long as a Start waits for its Finish.
type Crew struct {
	team *team

	// started is true between a Start that offered pieces and its Finish.
	// Only the caller's goroutine reads or writes it.
	started bool
}

// team is what the helpers hold. It never points back at the Crew, so the
// Crew can be collected while they wait, and the cleanup then stops them.
type team struct {
	// state is the work on offer: the number of pieces in the upper sixteen
	// bits and the next piece to hand out in the lower. A piece is taken by
	// adding one; a result past the count means there is nothing left.
	state atomic.Uint64

	// busy counts helpers that may hold a piece. A helper raises it before
	// it tries to take one, so join waiting for zero cannot miss a helper
	// that took a piece after join's own last look.
	busy atomic.Int32

	// work is the function being shared out. It is written before state
	// offers pieces and read only by a worker that has taken one, so the
	// atomic on state orders the two.
	work func(worker, piece int)

	helpers []*helper
	spin    time.Duration
	closed  atomic.Bool
	stopped sync.Once
	exited  sync.WaitGroup
}

// beforeLook runs between a helper marking itself asleep and its last look
// for work. It does nothing except in the tests, which use it to wake the
// helper in exactly that gap.
//
//nolint:gochecknoglobals // a test seam, as newSource and osExit are elsewhere.
var beforeLook = func() {}

// helper is one goroutine's parking place.
type helper struct {
	// asleep is set by the helper just before it parks; whoever clears it
	// owes the helper one token on wake.
	asleep atomic.Bool
	wake   chan struct{}
}

// Option configures a Crew.
type Option func(*team)

// WithSpin sets how long a helper keeps looking for work after it last found
// some. Zero parks at once, which costs the least CPU and the most latency.
// A negative duration leaves the default.
func WithSpin(spin time.Duration) Option {
	return func(t *team) {
		if spin >= 0 {
			t.spin = spin
		}
	}
}

// New starts a crew with helpers goroutines besides the caller's own, at most
// MaxHelpers. Zero or fewer starts none, and Run then does all the work on
// the caller.
func New(helpers int, opts ...Option) *Crew {
	shared := &team{spin: DefaultSpin}

	for _, opt := range opts {
		opt(shared)
	}

	shared.helpers = make([]*helper, min(max(helpers, 0), MaxHelpers))

	for index := range shared.helpers {
		hand := &helper{wake: make(chan struct{}, 1)}
		shared.helpers[index] = hand
		shared.exited.Add(1)

		go shared.serve(hand, index+1)
	}

	handle := &Crew{team: shared}
	runtime.AddCleanup(handle, (*team).stop, shared)

	return handle
}

// Workers is how many goroutines Run shares work between, the caller's
// included.
func (c *Crew) Workers() int { return len(c.team.helpers) + 1 }

// Run calls work once for every piece from zero up to count, and returns
// when every call has returned.
//
// The pieces go to whichever worker asks first, so work must be safe to call
// for different pieces at once; worker is zero for the caller and one up to
// Workers()-1 for the helpers, and no two calls with the same worker number
// run at the same time, which is what lets work keep scratch per worker. The
// caller starts on the pieces at once and does them all itself if no helper
// turns up in time.
//
// A Start still waiting for its Finish is finished first. A count above
// MaxCount is a programming error and panics.
func (c *Crew) Run(count int, work func(worker, piece int)) {
	c.Finish()
	checkCount(count)

	if count <= 0 {
		return
	}

	if len(c.team.helpers) == 0 || count == 1 || c.team.closed.Load() {
		for piece := range count {
			work(0, piece)
		}

		return
	}

	c.team.offer(count, work)
	c.team.join()
}

// Start offers the pieces from zero up to count to the helpers and returns
// without waiting for them, so the caller can do something else while they
// work. Finish is what does the pieces nobody has taken and waits for the
// rest; until it returns, work may be running on the helpers, and nothing
// work reads may be changed.
//
// Start itself never calls work. With no helpers, or after Close, every
// piece waits for Finish and runs there on the caller. The promises Run
// makes about worker numbers hold here too.
//
// A Start still waiting for its Finish is finished first, so two Starts in
// a row cost the caller the wait the second one was meant to avoid. A count
// above MaxCount is a programming error and panics.
func (c *Crew) Start(count int, work func(worker, piece int)) {
	c.Finish()
	checkCount(count)

	if count <= 0 {
		return
	}

	c.started = true
	c.team.offer(count, work)
}

// Finish does whatever pieces of the last Start are still untaken, on the
// caller, and returns when every call to work has returned. Without a Start
// to finish it does nothing.
func (c *Crew) Finish() {
	if !c.started {
		return
	}

	c.started = false
	c.team.join()
}

// checkCount refuses a count the state word has no room for.
func checkCount(count int) {
	if count > MaxCount {
		panic("crew: more pieces asked for than MaxCount")
	}
}

// offer puts count pieces of work up for the helpers and wakes them.
func (t *team) offer(count int, work func(worker, piece int)) {
	t.work = work
	t.state.Store(uint64(count) << countBits) //nolint:gosec // count is at most MaxCount.
	t.rouse()
}

// join takes pieces on the caller until none are left and then waits for
// the helpers that hold one.
//
// Every worker looks past the end of the pieces at most once per offer. A
// helper starts taking only after await has seen a piece on offer, and
// once it has looked past the end there is none to see until the next
// offer. The caller's one look is here. That is the headroom MaxCount
// leaves, and why join runs once per offer and never twice.
func (t *team) join() {
	t.drain(0)

	// A helper still inside a piece finishes it shortly; parking here would
	// cost more than the wait. The loop yields now and then, so a helper
	// that was preempted inside its piece gets the processor back.
	for spins := 1; t.busy.Load() != 0; spins++ {
		if spins%yieldEvery == 0 {
			runtime.Gosched()
		}
	}

	// Dropped so a parked crew holds nothing of the caller's.
	t.work = nil
}

// Close stops the helpers and waits for them to return. Run still works
// afterwards, on the caller alone. Calling it again does nothing.
func (c *Crew) Close() {
	c.team.stop()
}

// stop is Close, and the cleanup New registers.
func (t *team) stop() {
	t.stopped.Do(func() {
		t.closed.Store(true)
		t.rouse()
		t.exited.Wait()
	})
}

// rouse wakes every parked helper.
func (t *team) rouse() {
	for _, hand := range t.helpers {
		if hand.asleep.CompareAndSwap(true, false) {
			hand.wake <- struct{}{}
		}
	}
}

// offered reports whether state has a piece left.
func offered(state uint64) bool {
	return state&pieceMask < state>>countBits
}

// drain takes pieces and does them until none are left.
func (t *team) drain(worker int) {
	for {
		state := t.state.Add(1)
		piece := int(state&pieceMask) - 1

		if piece >= int(state>>countBits) {
			return
		}

		t.work(worker, piece)
	}
}

// serve is one helper's life: wait for pieces, take them, wait again.
func (t *team) serve(hand *helper, worker int) {
	defer t.exited.Done()

	for t.await(hand) {
		t.busy.Add(1)
		t.drain(worker)
		t.busy.Add(-1)
	}
}

// await returns true when it has seen pieces on offer and false when the
// crew is closed. It looks for the spin and then parks, and looks again
// each time it is woken.
//
// The spin is a plain loop on the state word. Yielding to the scheduler on
// every turn, the obvious way to be polite, measured as most of a frame's
// CPU on macOS: each yield with idle processors about tries to wake a thread
// for them. The clock is read only every yieldEvery turns for the same
// reason.
func (t *team) await(hand *helper) bool {
	deadline := time.Now().Add(t.spin)

	for spins := 1; ; spins++ {
		if t.closed.Load() {
			return false
		}

		if offered(t.state.Load()) {
			return true
		}

		// A wake is not taken as word that there is work. Rouse walks the
		// helpers in turn, and the pieces can be gone before it reaches
		// one that has already looked past the end and parked; if that
		// helper drained on the strength of the wake it would look past
		// the end a second time, and MaxCount has room for one look each.
		// So the loop goes round and looks at the state instead.
		if spins%yieldEvery == 0 && time.Now().After(deadline) && !t.park(hand) {
			return false
		}
	}
}

// yieldEvery is how many turns of a spin go by between looks at the clock,
// and between yields while Run waits for helpers to finish.
const yieldEvery = 64

// park sleeps until Run or Close wakes the helper. The look after asleep is
// set closes the gap where work arrives between the last look and the sleep:
// either the helper sees it, or rouse sees asleep and sends a token.
func (t *team) park(hand *helper) bool {
	hand.asleep.Store(true)
	beforeLook()

	if t.closed.Load() || offered(t.state.Load()) {
		if !hand.asleep.CompareAndSwap(true, false) {
			// rouse got there first and has sent, or is sending, a token.
			<-hand.wake
		}

		return !t.closed.Load()
	}

	<-hand.wake

	return !t.closed.Load()
}
