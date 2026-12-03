package canvas

import "math/bits"

// scratchSize is how far a canvas's fill scratch has grown, slice by slice,
// with the per-layer slices of FillLayersZoned's sweeps taken at their
// largest.
type scratchSize struct {
	edges, active, crossings, spare, tops int
	zoneEdges, zoneActive, zoneCrossings  int
	covered, merged                       int

	sweeps                                              int
	sweepEdges, sweepActive, sweepCrossings, sweepSpans int
}

// scratchSize reads the capacities of c's fill scratch.
func (c *Canvas) scratchSize() scratchSize {
	size := scratchSize{
		edges: cap(c.edges), active: cap(c.active), crossings: cap(c.crossings),
		spare: cap(c.spare), tops: cap(c.tops),
		zoneEdges: cap(c.zoneEdges), zoneActive: cap(c.zoneActive), zoneCrossings: cap(c.zoneCrossings),
		covered: cap(c.covered), merged: cap(c.merged), sweeps: cap(c.sweeps),
	}

	for _, sweep := range c.sweeps[:cap(c.sweeps)] {
		size.sweepEdges = max(size.sweepEdges, cap(sweep.edges))
		size.sweepActive = max(size.sweepActive, cap(sweep.active))
		size.sweepCrossings = max(size.sweepCrossings, cap(sweep.crossings))
		size.sweepSpans = max(size.sweepSpans, cap(sweep.spans))
	}

	return size
}

// widen takes the larger of each field.
func (s *scratchSize) widen(other scratchSize) {
	s.edges, s.active, s.crossings = max(s.edges, other.edges), max(s.active, other.active),
		max(s.crossings, other.crossings)
	s.spare, s.tops = max(s.spare, other.spare), max(s.tops, other.tops)
	s.zoneEdges, s.zoneActive = max(s.zoneEdges, other.zoneEdges), max(s.zoneActive, other.zoneActive)
	s.zoneCrossings = max(s.zoneCrossings, other.zoneCrossings)
	s.covered, s.merged = max(s.covered, other.covered), max(s.merged, other.merged)
	s.sweeps = max(s.sweeps, other.sweeps)
	s.sweepEdges, s.sweepActive = max(s.sweepEdges, other.sweepEdges), max(s.sweepActive, other.sweepActive)
	s.sweepCrossings, s.sweepSpans = max(s.sweepCrossings, other.sweepCrossings), max(s.sweepSpans, other.sweepSpans)
}

// reserveScratch grows every slice of c's fill scratch that is smaller than
// want, and leaves the rest alone, so it allocates nothing once c's scratch
// has reached want.
func (c *Canvas) reserveScratch(want scratchSize) {
	c.edges, c.active = reserve(c.edges, want.edges), reserve(c.active, want.active)
	c.crossings, c.spare = reserve(c.crossings, want.crossings), reserve(c.spare, want.spare)
	c.tops = reserve(c.tops, want.tops)
	c.zoneEdges, c.zoneActive = reserve(c.zoneEdges, want.zoneEdges), reserve(c.zoneActive, want.zoneActive)
	c.zoneCrossings = reserve(c.zoneCrossings, want.zoneCrossings)
	c.covered, c.merged = reserve(c.covered, want.covered), reserve(c.merged, want.merged)
	c.sweeps = reserve(c.sweeps, want.sweeps)

	sweeps := c.sweeps[:want.sweeps]
	for index := range sweeps {
		sweep := &sweeps[index]
		sweep.edges, sweep.active = reserve(sweep.edges, want.sweepEdges), reserve(sweep.active, want.sweepActive)
		sweep.crossings = reserve(sweep.crossings, want.sweepCrossings)
		sweep.spans = reserve(sweep.spans, want.sweepSpans)
	}
}

// reserve is s, empty, with room for at least n.
//
// It makes a new slice of n rounded up to a power of two, rather than
// growing s the way append does. Append's overshoot depends on the
// capacity it starts from, so read back as the next high-water mark it
// would have the bands doubling one another on every replay; a power of two
// rounds to itself. The headroom also means the bands grow again only when
// the largest of them passes the next power of two, so the growth an orbit
// brings dies out instead of trickling on.
func reserve[T any](s []T, n int) []T {
	if cap(s) >= n {
		return s[:0]
	}

	return make([]T, 0, roomFor(n))
}

// roomFor is n rounded up to a power of two: room to grow into, and a size
// that rounds to itself, so reading it back as the next high-water mark
// asks for nothing more.
func roomFor(n int) int {
	return 1 << bits.Len(uint(n-1)) //nolint:gosec // n is at least one here.
}

// evenScratch grows every band's scratch, and its list in the index of the
// page just replayed, to the largest any band has needed. Only that page's
// lists are read or touched, and it must be empty: the other page may hold
// commands the caller has recorded since, and it is evened to its own
// largest list when its turn comes, so a page that only ever holds the
// smaller parts of a frame stays small.
//
// Each band grows its own scratch to the largest fill it has replayed. As a
// camera turns, the heaviest rows move from band to band, and every band
// would discover the largest size for itself, one allocation at a time,
// over a whole orbit and more. Measured on a busy orbiting frame at four
// workers, that was some seventy allocations an orbit after the first,
// every one of them a band catching up with a size another band had already
// reached. Evening the bands after each replay turns that into one round of
// growth each time the largest band passes a power of two. Measured on a
// 2560x1440 orbit at four workers, allocations stopped after the third
// orbit of different angles, where without it they went on at a few an
// orbit. It
// costs a pass over the bands' capacities per replay, nothing once they are
// even, and memory: every band holds the largest band's scratch.
func (r *Recorder) evenScratch(played *page) {
	var (
		want                      scratchSize
		list, rings, layers, refs int
	)

	for band := range r.count {
		worker := r.scratch[band]
		want.widen(worker.canv.scratchSize())

		list = max(list, cap(played.lists[band]))
		rings, layers = max(rings, cap(worker.rings)), max(layers, cap(worker.layers))
		refs = max(refs, cap(worker.refs))
	}

	for band := range r.count {
		worker := r.scratch[band]
		worker.canv.reserveScratch(want)

		played.lists[band] = reserve(played.lists[band], list)
		worker.rings, worker.layers, worker.refs = reserve(worker.rings, rings), reserve(worker.layers, layers),
			reserve(worker.refs, refs)
	}
}
