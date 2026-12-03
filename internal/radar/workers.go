package radar

import "github.com/hyperized/uScope/pkg/canvas"

// MaxDrawWorkers is the most goroutines WithDrawWorkers spreads a frame over.
// Past a handful the bands get too thin to pay for the replay, and a value
// this large is a typo rather than a machine.
const MaxDrawWorkers = 16

// WithDrawWorkers spreads each frame's drawing over n goroutines, the
// caller's included. The picture is byte for byte the one a single goroutine
// draws; what changes is that the frame takes less wall time and somewhat
// more CPU in all. One, the default, draws on the caller alone with no
// recorder in the way. A count outside 1 to MaxDrawWorkers leaves the
// default.
func WithDrawWorkers(n int) Option {
	return func(s *Scene) {
		if n >= 1 && n <= MaxDrawWorkers {
			s.drawWorkers = n
		}
	}
}

// WithDrawBands sets how many horizontal bands a frame is cut into when it
// is spread over more than one goroutine. A count under one leaves the
// default, canvas.DefaultBands.
func WithDrawBands(n int) Option {
	return func(s *Scene) {
		if n >= 1 {
			s.drawBands = n
		}
	}
}

// Close stops the goroutines WithDrawWorkers started. The scene still draws
// afterwards, on the caller alone. A scene with one worker has none, and
// Close does nothing; calling it twice does nothing the second time.
//
// Call it from the goroutine that calls Draw, or once no Draw is running.
// It waits for whatever the workers are painting and takes their storage
// back, so run beside a Draw it races with the frame.
func (s *Scene) Close() {
	if s.rec != nil {
		s.rec.Close()
	}
}

// handoff gives what the frame has recorded so far to the draw workers, who
// paint it while the scene goes on to the next part; see
// canvas.Recorder.Handoff. The picture does not depend on where it is
// called or how often. With one worker nothing is recorded and it does
// nothing.
func (s *Scene) handoff() {
	if s.rec != nil {
		s.rec.Handoff()
	}
}

// BandStats is what the last recorded frame held: commands, replays and the
// memory they took. It is the zero Stats with one worker, where nothing is
// recorded.
func (s *Scene) BandStats() canvas.Stats {
	if s.rec == nil {
		return canvas.Stats{}
	}

	return s.rec.Stats()
}
