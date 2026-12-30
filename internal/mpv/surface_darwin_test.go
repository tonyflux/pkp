//go:build darwin && pkp_surface_test

package mpv

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func init() {
	if os.Getenv("PKP_TEST_VIDEO_SURFACE") == "1" {
		runtime.LockOSThread()
	}
}

func TestMain(m *testing.M) {
	if os.Getenv("PKP_TEST_VIDEO_SURFACE") != "1" {
		os.Exit(m.Run())
	}
	// init pins the Go startup goroutine to the process's AppKit thread.
	darwinSurfaceTestPrepare()
	result := make(chan int, 1)
	go func() {
		result <- m.Run()
		darwinSurfaceTestStop()
	}()
	darwinSurfaceTestRun()
	os.Exit(<-result)
}

func TestDarwinSurface(t *testing.T) {
	if os.Getenv("PKP_TEST_VIDEO_SURFACE") != "1" {
		t.Skip("set PKP_TEST_VIDEO_SURFACE=1 in a logged-in macOS desktop session")
	}
	c := New(Options{Logger: quiet(), Extra: map[string]string{
		"ao": "null", "hwdec": "no", "loop-file": "inf",
	}})
	if err := c.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		done := darwinSurfaceTestInvoke(func() { _ = c.Close() })
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("AppKit cleanup did not return")
		}
	})
	var attachErr error
	awaitDarwinSurfaceCall(t, darwinSurfaceTestInvoke(func() {
		attachErr = c.AttachSurface(darwinSurfaceTestWindow(0))
	}))
	if attachErr != nil {
		t.Fatal(attachErr)
	}
	if err := c.WaitSurfaceReady(); err != nil {
		t.Fatal(err)
	}
	if err := c.LoadFile(context.Background(), testClip, 0); err != nil {
		t.Fatal(err)
	}
	var rect = Rect{Width: 320, Height: 240, Visible: true}
	awaitDarwinSurfaceCall(t, darwinSurfaceTestInvoke(func() { c.SetSurfaceRect(rect) }))
	first := waitDarwinFrame(t, c, 0, darwinSurfaceTestWindowNumber(0))

	var moveErr error
	awaitDarwinSurfaceCall(t, darwinSurfaceTestInvoke(func() {
		moveErr = c.MoveSurface(darwinSurfaceTestWindow(1))
	}))
	if moveErr != nil {
		t.Fatal(moveErr)
	}
	awaitDarwinSurfaceCall(t, darwinSurfaceTestInvoke(func() { c.SetSurfaceRect(rect) }))
	waitDarwinFrame(t, c, first.Frames, darwinSurfaceTestWindowNumber(1))
	if err := c.SetProperty(context.Background(), "pause", true); err != nil {
		t.Fatal(err)
	}
	// A diagnostic request still samples the paused picture, independently
	// of screenshots.
	waitDarwinFrame(t, c, c.SurfaceStats().Frames, darwinSurfaceTestWindowNumber(1))
	ctx := context.Background()
	picture, err := c.Capture(ctx)
	if err != nil {
		t.Fatalf("capture after probing a paused picture: %v", err)
	}

	// Wait for real draws, without waking the layer via probe or capture.
	after := darwinSurfaceFrames()
	rect.Width, rect.Height = 160, 120
	c.SetSurfaceRect(rect)
	waitDarwinDraws(t, after+1)
	resized, err := c.Capture(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := resized.Bounds().Dx(), picture.Bounds().Dx()/2; got != want {
		t.Fatalf("paused capture width = %d, want %d", got, want)
	}

	rect.Visible = false
	c.SetSurfaceRect(rect)
	after = darwinSurfaceFrames()
	events := make(chan Event, 16)
	c.SetEventHandler(func(e Event) {
		select {
		case events <- e:
		default:
		}
	})
	if err := c.Command(ctx, "seek", 1, "absolute+exact"); err != nil {
		t.Fatal(err)
	}
	waitEvent(t, events, func(e Event) bool { return e.Name == EventPlaybackRestart }, 3*time.Second)
	c.SetEventHandler(nil)
	if got := darwinSurfaceFrames(); got != after {
		t.Fatalf("hidden seek painted %d frames", got-after)
	}
	rect.Visible = true
	c.SetSurfaceRect(rect)
	waitDarwinDraws(t, after+1)
	after = darwinSurfaceFrames()
	if err := c.Command(ctx, "seek", 0, "absolute+exact"); err != nil {
		t.Fatal(err)
	}
	waitDarwinDraws(t, after+1)
	after = darwinSurfaceFrames()
	if err := c.SetProperty(ctx, "pause", false); err != nil {
		t.Fatal(err)
	}
	waitDarwinDraws(t, after+3)

	var closeErr error
	awaitDarwinSurfaceCall(t, darwinSurfaceTestInvoke(func() { closeErr = c.Close() }))
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if c.SurfaceStats().Attached {
		t.Fatal("surface remained attached after UI-thread close")
	}
	if err := c.WaitSurfaceReady(); err != ErrNotRunning {
		t.Fatalf("surface readiness after close: %v", err)
	}
}

func waitDarwinDraws(t *testing.T, target uint64) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for darwinSurfaceFrames() < target {
		if time.Now().After(deadline) {
			t.Fatalf("expected %d rendered frames, got %d", target, darwinSurfaceFrames())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func awaitDarwinSurfaceCall(t *testing.T, done <-chan struct{}) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("AppKit surface operation did not return")
	}
}

func waitDarwinFrame(t *testing.T, c *Client, after uint64, window int64) SurfaceStats {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	windowText := fmt.Sprintf("window=%d ", window)
	for time.Now().Before(deadline) {
		stats := c.SurfaceStats()
		// Both probes land on the clip's bright colour bars. Don't count
		// the layer's blank bootstrap draw as the first decoded frame.
		top, bottom := stats.TopPixel, stats.BottomPixel
		if stats.Attached && stats.Frames > after && strings.Contains(stats.Diagnostic, windowText) &&
			max(top[0], top[1], top[2]) > 100 && max(bottom[0], bottom[1], bottom[2]) > 100 {
			return stats
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("surface did not draw in window %d: %+v", window, c.SurfaceStats())
	return SurfaceStats{}
}
