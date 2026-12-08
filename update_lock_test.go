package main

import (
	"errors"
	"fmt"
	"testing"

	"github.com/tonyflux/pkp/internal/update"
)

func TestAcquireUpdateInstallLockSuccess(t *testing.T) {
	released := false
	notified := 0
	recorded := 0
	release, ok, err := acquireUpdateInstallLock(
		func() (func(), error) { return func() { released = true }, nil },
		func() { notified++ },
		func(string, error) { recorded++ },
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !ok {
		t.Fatal("expected ok=true")
	}
	if release == nil {
		t.Fatal("expected non-nil release func")
	}
	if notified != 0 || recorded != 0 {
		t.Fatalf("unexpected side effects: notified=%d recorded=%d", notified, recorded)
	}
	release()
	if !released {
		t.Fatal("expected release func to run")
	}
}

func TestAcquireUpdateInstallLockInProgressDoesNotRecordCrash(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"direct", update.ErrInstallInProgress},
		{"wrapped", fmt.Errorf("%w: busy", update.ErrInstallInProgress)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notified := 0
			recorded := 0
			release, ok, err := acquireUpdateInstallLock(
				func() (func(), error) { return nil, tc.err },
				func() { notified++ },
				func(string, error) { recorded++ },
			)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if ok {
				t.Fatal("expected ok=false")
			}
			if release != nil {
				t.Fatal("expected nil release func")
			}
			if notified != 1 {
				t.Fatalf("notified=%d, want 1", notified)
			}
			if recorded != 0 {
				t.Fatalf("recorded=%d, want 0", recorded)
			}
		})
	}
}

func TestAcquireUpdateInstallLockUnexpectedErrorRecordsCrash(t *testing.T) {
	unexpected := errors.New("mutex open failed")
	notified := 0
	var gotStage string
	var gotErr error
	recorded := 0
	release, ok, err := acquireUpdateInstallLock(
		func() (func(), error) { return nil, unexpected },
		func() { notified++ },
		func(stage string, recErr error) {
			recorded++
			gotStage = stage
			gotErr = recErr
		},
	)
	if !errors.Is(err, unexpected) {
		t.Fatalf("err=%v, want %v", err, unexpected)
	}
	if ok {
		t.Fatal("expected ok=false")
	}
	if release != nil {
		t.Fatal("expected nil release func")
	}
	if notified != 0 {
		t.Fatalf("notified=%d, want 0", notified)
	}
	if recorded != 1 || gotStage != "update install lock" || !errors.Is(gotErr, unexpected) {
		t.Fatalf("recorded=(%d, %q, %v), want (1, %q, %v)", recorded, gotStage, gotErr, "update install lock", unexpected)
	}
}
