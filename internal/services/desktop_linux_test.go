//go:build linux

package services

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/godbus/dbus/v5"
)

func TestLinuxFileURIPreservesSpecialCharacters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "照片 #1? 100%.mp4")
	uri, err := linuxFileURI(path)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" || parsed.Path != path || parsed.Fragment != "" || parsed.RawQuery != "" {
		t.Fatalf("file URI %q did not preserve local path: %v", uri, err)
	}
	if _, err := linuxFileURI(""); err == nil {
		t.Fatal("empty path became the working directory")
	}
}

func TestLinuxPortalResponseRequiresActualSuccess(t *testing.T) {
	results := map[string]dbus.Variant{}
	for _, tc := range []struct {
		name string
		body []any
		want string
	}{
		{"success", []any{uint32(0), results}, "opened"},
		{"cancelled", []any{uint32(1), results}, "failed"},
		{"failed", []any{uint32(2), results}, "failed"},
		{"unknown", []any{uint32(3), results}, "unknown"},
		{"wrong results type", []any{uint32(0), "invalid"}, "unknown"},
		{"wrong code type", []any{int32(0), results}, "unknown"},
		{"missing results", []any{uint32(0)}, "unknown"},
		{"empty", nil, "unknown"},
	} {
		if got := signInLaunchResult(linuxPortalResponse(tc.body)); got != tc.want {
			t.Errorf("%s: dispatch = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestGNOMEDesktopRequiresAnActualDesktopName(t *testing.T) {
	for _, desktop := range []string{"GNOME", "ubuntu:GNOME", "Unity"} {
		if !isGNOMEDesktop(desktop) {
			t.Errorf("GNOME activation unavailable for %q", desktop)
		}
	}
	for _, desktop := range []string{"KDE", "sway", "not-gnome", ""} {
		if isGNOMEDesktop(desktop) {
			t.Errorf("unrelated desktop %q selected GNOME activation", desktop)
		}
	}
}
