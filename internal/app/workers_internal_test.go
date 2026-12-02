package app

import (
	"testing"

	"github.com/hyperized/uAirwaves/pkg/scope"
	"github.com/hyperized/uScope/internal/radar"
	"github.com/hyperized/uScope/internal/source"
	"github.com/hyperized/uScope/pkg/canvas"
)

// TestDrawWorkersReachTheRadar holds --draw-workers to arriving at the
// radar scene: a runner given two workers builds a radar that records its
// frames, and one given none builds one that does not.
func TestDrawWorkersReachTheRadar(t *testing.T) {
	t.Parallel()

	for _, testCase := range []struct {
		name     string
		opts     []Option
		recorded bool
	}{
		{name: "two workers", opts: []Option{WithDrawWorkers(2)}, recorded: true},
		{name: "the default"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			run := newRunner(append(testCase.opts, WithSource(source.Empty{}), WithScopeRange(scope.New()))...)

			scenes, err := run.loadScenes()
			if err != nil {
				t.Fatalf("loadScenes: %v", err)
			}

			defer closeScenes(scenes)

			scene, ok := scenes[Radar].(*radar.Scene)
			if !ok {
				t.Fatalf("scene %d is %T, want *radar.Scene", Radar, scenes[Radar])
			}

			canv, err := canvas.New(64, 48)
			if err != nil {
				t.Fatalf("canvas.New: %v", err)
			}

			scene.Draw(canv, 0)

			if got := scene.BandStats().Commands > 0; got != testCase.recorded {
				t.Errorf("the radar recorded its frame: %v, want %v", got, testCase.recorded)
			}
		})
	}
}
