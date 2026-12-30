//go:build darwin && !server

package main

import (
	"net/url"
	"path/filepath"
	"testing"

	"github.com/tonyflux/pkp/internal/services"
)

func TestFinderLaunchDocuments(t *testing.T) {
	dir := t.TempDir()
	shortcut := filepath.Join(dir, "[231025] パリピ孔明 EIKO #1 100%.pkp")
	torrent := filepath.Join(dir, "电影.torrent")
	docs := make(launchDocuments)
	for _, path := range []string{shortcut, torrent, shortcut} {
		docs.add((&url.URL{Scheme: "file", Path: path}).String())
	}
	docs.add("file://remote-host/share/ignored.pkp")
	s := services.NewExternalOpenService()
	s.OpenArgs(docs.appendTo([]string{"pkp", "relative.pkp"}), dir)
	got := s.Pending(t.Context(), 0)
	if len(got) != 3 || got[0].Value != filepath.Join(dir, "relative.pkp") ||
		got[1].Kind != "shortcut" || got[1].Value != shortcut || got[2].Kind != "torrent" || got[2].Value != torrent {
		t.Fatalf("unexpected launch order, duplicates or non-local documents: %+v", got)
	}
}
