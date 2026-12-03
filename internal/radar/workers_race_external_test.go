//go:build race

package radar_test

import "image"

// Under -race -cover every pixel a band worker touches bumps coverage
// counters the other workers bump too, so a recorded frame costs several
// times a serial one. Thirty frames at nine pairings in every view made
// TestDrawWorkersMatchSerial 146 of the package's 275 seconds on an M2 Pro.
// So a race build draws ten frames round the orbit at the odd size and
// three pairings there; every view, theme, worker count and band count is
// still drawn, and the build without the race detector keeps the full set.
const (
	smallFrames  = 10
	largeFrames  = 6
	everyPairing = false
)

// allocSize is what the allocation tests draw at. A recorded frame's
// allocations do not depend on its size, and under -race -cover every pixel
// a band worker touches bumps shared coverage counters, so a race build
// draws a quarter of the odd size.
//
//nolint:gochecknoglobals // a test constant that is a struct.
var allocSize = image.Pt(321, 241)
