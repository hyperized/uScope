package app_test

import (
	"bytes"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hyperized/uScope/internal/app"
	"github.com/hyperized/uScope/pkg/backend"
	"github.com/hyperized/uScope/pkg/canvas"
	"github.com/hyperized/uScope/pkg/rotate"
)

// closingDrawer is a scene with something to let go of when the run ends.
type closingDrawer struct {
	closed atomic.Int32
}

func (*closingDrawer) Draw(*canvas.Canvas, time.Duration) {}

func (d *closingDrawer) Close() { d.closed.Add(1) }

// TestRunClosesScenes holds Run to closing every scene that can be closed
// once it is done with them, the one not on screen included, and to leaving
// a scene without Close alone.
func TestRunClosesScenes(t *testing.T) {
	t.Parallel()

	shown, hidden := &closingDrawer{}, &closingDrawer{}
	blitter := newFakeBlitter(720, 1280, 16, 1440, "720x1280 16bpp stride=1440")

	cfg := app.Config{FBPath: fbPath, TestPattern: true, Rotation: rotate.Clockwise, Backend: backend.Framebuffer}

	var buf bytes.Buffer

	err := app.Run(t.Context(), cfg, &buf,
		app.WithFramebuffer(func(string) (app.Blitter, error) { return blitter, nil }),
		app.WithScenes(shown, newFakeDrawer(), hidden),
		app.WithConsoleSwitch((&switchSpy{}).switchMode),
		app.WithRawMode((&switchSpy{}).switchMode),
	)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if shown.closed.Load() != 1 || hidden.closed.Load() != 1 {
		t.Errorf("Close called %d and %d times on the two scenes, want once each",
			shown.closed.Load(), hidden.closed.Load())
	}
}
