package services

import (
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestShortcutRefreshSkipsNonDesktop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r desktopRefresher
		r.request("Desktop/Movies", "Desktop", func() {
			t.Error("export to a subfolder refreshed the desktop")
		})
	})
}

func TestShortcutRefreshCoalescesWhileBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var r desktopRefresher
		var calls atomic.Int32
		release := make(chan struct{})
		refresh := func() {
			calls.Add(1)
			<-release
		}
		r.request("desktop", "Desktop", refresh)
		synctest.Wait()
		for range 16 {
			go r.request("Desktop", "Desktop", refresh)
		}
		synctest.Wait()
		if n := calls.Load(); n != 1 {
			t.Errorf("started %d refreshes while blocked, want 1", n)
		}
		close(release)
		synctest.Wait()
		if n := calls.Load(); n != 2 {
			t.Fatalf("got %d refreshes, want initial plus one follow-up", n)
		}
		r.request("Desktop", "Desktop", refresh)
		synctest.Wait()
		if n := calls.Load(); n != 3 {
			t.Errorf("later batch did not start a fresh refresh: %d calls", n)
		}
	})
}
