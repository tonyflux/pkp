package services

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/index"
)

func shortcutWindows(d *DriveService, s *accountSession, root string) (viewerCaller, viewerCaller) {
	main := viewerCaller{id: 1, name: "main"}
	browser := viewerCaller{id: 2, name: "viewer-folder"}
	d.menu = &MenuBarService{main: main}
	d.viewerWindows = map[uint]viewerWindow{browser.ID(): {
		account: s, epoch: s.sessionEpoch.Load(), state: ViewerWindowState{Entry: Entry{ID: root, Folder: true}},
	}}
	return main, browser
}

func TestShortcutBrowserBindsRequestsToWindowAndRoot(t *testing.T) {
	d, s := shortcutFixture(t, func(id string) drive.File {
		if id == "outside" || id == "root" {
			return drive.File{ID: id, Kind: drive.KindFolder, Name: id, UserID: "u"}
		}
		f := shortcutVideo(id)
		f.ParentID = "outside"
		return f
	})
	main, browser := shortcutWindows(d, s, "root")
	other := seedSession(t, d, "other@example.com")
	ctx, folderCtx := previewTestContext(main), previewTestContext(browser)
	queue := NewExternalOpenService()
	if queue.OpenFolderFile(ctx, "root", "file") == nil || queue.OpenFolderFile(folderCtx, "root", "../file") == nil {
		t.Fatal("untrusted sender or path entered the queue")
	}
	for range 2 {
		if err := queue.OpenFolderFile(folderCtx, "outside", "file"); err != nil {
			t.Fatal(err)
		}
	}
	pending := queue.Pending(t.Context(), 0)
	if len(pending) != 1 || pending[0].WindowID != browser.ID() || pending[0].ParentID != "outside" || pending[0].Value != "file" {
		t.Fatalf("duplicate or unbound delivery: %+v", pending)
	}
	if _, err := d.ShortcutChild(ctx, browser.ID(), "outside", "file"); err == nil {
		t.Fatal("followed an item outside the opening folder")
	}
	if _, err := d.ShortcutChildren(folderCtx, ListRequest{ParentID: "outside"}); err == nil {
		t.Fatal("listed an unrelated folder")
	}
	if _, err := d.ShortcutChild(folderCtx, browser.ID(), "root", "file"); !errors.Is(err, errShortcutInvalid) {
		t.Fatal("accepted another window as the coordinator")
	}
	d.viewerClosing(browser.ID())
	if _, err := d.ShortcutChild(ctx, browser.ID(), "root", "file"); !errors.Is(err, errShortcutInvalid) || !d.isCurrent(other) {
		t.Fatalf("closed sender fell back to the foreground account: %v", err)
	}
}

func TestShortcutBrowseAndLiveQueue(t *testing.T) {
	var listed atomic.Int32
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if shortcutLookupID(r) == "two" {
			io.WriteString(w, `{"files":[{"id":"two","kind":"drive#file","name":"2.mkv","phase":"PHASE_TYPE_COMPLETE"}]}`)
			return
		}
		switch r.URL.Path {
		case "/drive/v1/files":
			q := r.URL.Query()
			if listed.Add(1) == 1 {
				if q.Get("order") != drive.OrderNameAsc || q.Get("thumbnail_size") != string(drive.ThumbnailMedium) {
					t.Errorf("missing folder order or thumbnails: %v", q)
				}
			} else if q.Get("thumbnail_size") != "" {
				t.Errorf("playlist requested thumbnails: %v", q)
			}
			if q.Get("parent_id") != "folder" || q.Get("usage") != "" {
				t.Errorf("not a metadata-only folder query: %v", q)
			}
			if q.Get("page_token") == "next" {
				io.WriteString(w, `{"files":[{"id":"ten","kind":"drive#file","name":"10.mkv","parent_id":"folder","phase":"PHASE_TYPE_COMPLETE"}]}`)
				return
			}
			io.WriteString(w, `{"next_page_token":"next","files":[
				{"id":"two","kind":"drive#file","name":"2.mkv","parent_id":"folder","phase":"PHASE_TYPE_COMPLETE","thumbnail_link":"https://thumbnail-drive.mypikpak.com/2.jpg"},
				{"id":"music","kind":"drive#file","name":"2.mp3","parent_id":"folder","phase":"PHASE_TYPE_COMPLETE"},
				{"id":"other","kind":"drive#file","name":"3.mkv","parent_id":"folder","user_id":"another","phase":"PHASE_TYPE_COMPLETE"},
				{"id":"moved","kind":"drive#file","name":"4.mkv","parent_id":"elsewhere","phase":"PHASE_TYPE_COMPLETE"},
				{"id":"nested","kind":"drive#file","name":"file.PKP","parent_id":"folder","phase":"PHASE_TYPE_COMPLETE"},
				{"id":"pending","kind":"drive#file","name":"5.mkv","parent_id":"folder","phase":"PHASE_TYPE_RUNNING"}]}`)
		default:
			http.NotFound(w, r)
		}
	})
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	s, _ := d.active()
	main, browser := shortcutWindows(d, s, "folder")
	page, err := d.ShortcutChildren(previewTestContext(browser), ListRequest{ParentID: "folder", Sort: "name", Asc: true})
	if err != nil || page.NextPageToken != "next" || len(page.Entries) != 2 || page.Entries[0].ID != "two" || page.Entries[1].ID != "music" || listed.Load() != 1 {
		t.Fatalf("folder: %+v %v", page, err)
	}
	if page.Entries[0].Thumbnail != "https://thumbnail-drive.mypikpak.com/2.jpg" || page.Entries[1].Thumbnail != "" {
		t.Fatalf("wrong thumbnail in folder listing: %+v", page.Entries)
	}
	if _, err := d.ShortcutChild(previewTestContext(main), browser.ID(), "folder", "two"); err == nil {
		t.Fatal("followed a file moved out of the selected directory")
	}
	list, err := d.ShortcutPlaylist(t.Context(), s.key, "folder", "video")
	if err != nil || len(list) != 2 || list[0].ID != "two" || list[1].ID != "ten" || listed.Load() != 3 {
		t.Fatalf("live queue: %+v %v", list, err)
	}
	if _, err := d.ShortcutPlaylist(t.Context(), "", "folder", "video"); err == nil {
		t.Fatal("implicit account")
	}
}

func TestShortcutFolderCoversUseOnlyOpeningAccount(t *testing.T) {
	d := newDriveService(t, func(w http.ResponseWriter, r *http.Request) {
		if authAndTokenRoutes(w, r) {
			return
		}
		if r.URL.Path != "/drive/v1/files" || r.URL.Query().Get("parent_id") != "root" {
			t.Errorf("unexpected nested listing: %s", r.URL)
		}
		io.WriteString(w, `{"files":[
			{"id":"a","parent_id":"root","kind":"drive#folder","name":"A"},
			{"id":"b","parent_id":"root","kind":"drive#folder","name":"B","thumbnail_link":"cloud"},
			{"id":"c","parent_id":"root","kind":"drive#folder","name":"C"}]}`)
	})
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	s, _ := d.active()
	_, browser := shortcutWindows(d, s, "root")
	first := indexedVideo("one", "a", "first.mp4", 1, "")
	first.ThumbnailLink = "opening"
	gone := indexedVideo("two", "c", "gone.mp4", 1, "")
	gone.ThumbnailLink, gone.Trashed = "deleted", true
	fillIndex(t, d, []index.Row{indexedFolder("a", "root", "A"), first, indexedFolder("c", "root", "C"), gone})
	seedSession(t, d, "other@example.com")
	first.ThumbnailLink = "foreground"
	fillIndex(t, d, []index.Row{indexedFolder("a", "root", "A"), first})
	page, err := d.ShortcutChildren(previewTestContext(browser), ListRequest{ParentID: "root"})
	if err != nil || len(page.Entries) != 3 || page.Entries[0].Thumbnail != "opening" || page.Entries[1].Thumbnail != "cloud" || page.Entries[2].Thumbnail != "" {
		t.Fatalf("wrong covers: %+v, %v", page, err)
	}
}

func TestShortcutIndexedQueueUsesOwner(t *testing.T) {
	d := aiSearchService(t, `{"events":[]}`, nil)
	t.Cleanup(func() { _ = d.ServiceShutdown() })
	s, _ := d.active()
	rows := []index.Row{indexedVideo("film", "series", "Episode 01.mkv", 68<<30, ""), indexedVideo("other", "elsewhere", "02.mkv", 0, "")}
	for _, id := range []string{"pending", "deleted", "music", "reference", "extension"} {
		r := indexedVideo(id, "series", id+".mkv", 1, "")
		switch id {
		case "pending":
			r.Phase = drive.PhasePending
		case "deleted":
			r.Trashed = true
		case "music":
			r.Category = "audio"
		case "reference":
			r.Name = "film.mkv.PKP. "
		case "extension":
			r.FileExtension = ".PKP"
		}
		rows = append(rows, r)
	}
	fillIndex(t, d, rows)
	other := seedSession(t, d, "second@example.com")
	list, err := d.ShortcutPlaylist(t.Context(), s.key, "series", "video")
	if err != nil || len(list) != 1 || list[0].ID != "film" || list[0].Size != 68<<30 || !d.isCurrent(other) {
		t.Fatalf("queue: %+v %v", list, err)
	}
}

func TestShortcutPlaybackNeverDownloadsOrFollowsMovedTrack(t *testing.T) {
	clip, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	media, hits := serveClip(t, clip)
	var moved atomic.Bool
	d, _ := playingDriveWith(t, func(w http.ResponseWriter, r *http.Request) bool {
		if shortcutLookupID(r) != "f1" {
			return false
		}
		io.WriteString(w, `{"files":[{"kind":"drive#file","id":"f1","name":"clip.mp4","phase":"PHASE_TYPE_COMPLETE"}]}`)
		return true
	}, func() string {
		video := videoJSON(media.URL+"/origin", media.URL+"/t480")
		if moved.Load() {
			return strings.Replace(video, `"id":"f1"`, `"id":"f1","parent_id":"elsewhere"`, 1)
		}
		return video
	})
	s, _ := d.active()
	dir := t.TempDir()
	name, err := exportOne(t.Context(), d, s.key, "f1", dir)
	if err != nil {
		t.Fatal(err)
	}
	other := seedSession(t, d, "another@example.com")
	target, err := d.ResolveShortcut(t.Context(), filepath.Join(dir, name))
	if err != nil || target.Account != s.key || hits("/origin")+hits("/t480") != 0 {
		t.Fatalf("before play: %+v %v", target, err)
	}
	if _, err := d.PlayShortcut(target.Account, target.Entry.ID, "", "video", 0, 1, false); err != nil {
		t.Fatal(err)
	}
	if !d.isCurrent(other) || len(d.Downloads()) != 0 {
		t.Fatal("changed browser or queued a download")
	}
	moved.Store(true)
	if _, err := d.PlayShortcut(s.key, "f1", "", "video", 0, 1, false); !errors.Is(err, errShortcutCloud) {
		t.Fatalf("stale queue: %v", err)
	}
}

func BenchmarkShortcutIndexedPlaylist(b *testing.B) {
	s, err := index.Open(filepath.Join(b.TempDir(), "library.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	items := make([]index.Row, 1000)
	for i := range items {
		id := fmt.Sprint(i)
		items[i] = indexedVideo(id, "f", id+".mp4", 128, "2026-01-01")
	}
	if err := s.Upsert(items); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		list, err := s.Playlist(b.Context(), "f", "video")
		if err != nil || len(list) != len(items) {
			b.Fatalf("playlist: %d %v", len(list), err)
		}
	}
}
