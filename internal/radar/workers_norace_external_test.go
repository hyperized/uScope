//go:build !race

package radar_test

// The identity test's frames: thirty at the odd size, which go once round
// the orbit four seconds apart, and six at the stream's size, twenty
// seconds apart, so both sizes see the camera from every side; and every
// pairing of worker and band counts at the odd size. A race build draws
// fewer, see workers_race_external_test.go.
const (
	smallFrames  = 30
	largeFrames  = 6
	everyPairing = true
)

// allocSize is what the allocation tests draw at: the odd size. A race
// build draws a smaller one, see workers_race_external_test.go.
//
//nolint:gochecknoglobals // a test constant that is a struct.
var allocSize = workerSizes[1]
