package index

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
)

func TestParentPathsAcrossBatchesAndBrokenLinks(t *testing.T) {
	s := openTemp(t)
	gone := folder("trash", "root", "Deleted")
	gone.Trashed = true
	folders := []Row{folder("root", "", "影视"), gone, folder("a", "b", "A"), folder("b", "a", "B"), folder("orphan", "missing", "Orphan")}
	page := []Row{{}, {ParentID: "a"}, {ParentID: "missing"}, {ParentID: "orphan"}, {ParentID: "trash"}}
	for i := range inBatch + 1 {
		id := fmt.Sprintf("series-%d", i)
		folders = append(folders, folder(id, "root", id))
		page = append(page, Row{ParentID: id})
	}
	upsert(t, s, folders...)
	got, err := s.ParentPaths(append(page, page[5]))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "missing", "orphan", "trash", "a", "series-0", fmt.Sprintf("series-%d", inBatch)} {
		want, err := s.Path(id)
		if err != nil || got[id] == nil || !slices.Equal(got[id], want) {
			t.Fatalf("path of %q: %v, want %v (%v)", id, got[id], want, err)
		}
	}
	upsert(t, s, folder("root", "", "Renamed"))
	fresh, err := s.ParentPaths(page)
	if err != nil || fresh["series-0"][0].Name != "Renamed" || got["series-0"][0].Name != "影视" {
		t.Fatalf("paths after rename: %v -> %v, %v", got["series-0"], fresh["series-0"], err)
	}
}

func TestLibraryTotalsFollowBothWriters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "library.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	check := func(after string, total int, want ...string) {
		t.Helper()
		rows, n, err := s.MediaLibraryPage(after, 1)
		if err != nil || n != total || !slices.Equal(ids(rows), want) {
			t.Fatalf("after %q: %v/%d, want %v/%d, %v", after, ids(rows), n, want, total, err)
		}
	}
	check("", 0)
	upsert(t, s, file("a", "", "A.mkv", 1), file("b", "", "B.mkv", 2))
	check("", 2, "a")
	check("a", 2, "b")
	gone := file("b", "", "B.mkv", 2)
	gone.Trashed = true
	upsert(t, other, gone)
	check("a", 1)
	if err := s.Delete([]string{"a"}); err != nil {
		t.Fatal(err)
	}
	check("", 0)
}

func TestBrowserSummaryFollowsWrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "files.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	check := func(total int, sum int64) {
		t.Helper()
		q := Query{Scope: ScopeFolder, ParentID: "p", Category: "video", Limit: 1}
		for _, offset := range []int{0, 1, 5} {
			q.Offset = offset
			rows, got, err := s.Query(q)
			if err != nil || got != total || len(rows) != min(1, max(total-offset, 0)) {
				t.Fatalf("page %d: %d rows, total %d; want total %d, err=%v", offset, len(rows), got, total, err)
			}
			sums, err := s.UsageByCategory()
			if err != nil || sums["video"] != sum {
				t.Fatalf("usage: %v, want video %d, err=%v", sums, sum, err)
			}
			sums["video"] = -1 // Modifying a result must not corrupt later reads.
		}
	}
	upsert(t, s, file("a", "p", "one", 10), file("b", "p", "two", 20))
	check(2, 30)
	dest := "q"
	if err := s.Patch("a", Patch{ParentID: &dest}); err != nil {
		t.Fatal(err)
	}
	check(1, 30)
	upsert(t, other, file("c", "p", "three", 30))
	check(2, 60)
	if err := s.Delete([]string{"b"}); err != nil {
		t.Fatal(err)
	}
	check(1, 40)
	if err := s.Clear(); err != nil {
		t.Fatal(err)
	}
	check(0, 0)
}

// The upgrade must not make an existing offline library wait for a large
// index build, or discard its contents if maintenance is interrupted.
func TestBrowseUpgradeKeepsOfflinePages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "existing.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	upsert(t, s, folder("dir", "", "Directory"), file("a", "", "Film", 1))
	if err = s.SetMeta(MetaFullAt, "ready"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("DROP INDEX files_browse"); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	check := func(installed bool) {
		t.Helper()
		var hasIndex bool
		if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='files_browse')`).Scan(&hasIndex); err != nil || hasIndex != installed {
			t.Fatalf("index installed=%v, want %v, err=%v", hasIndex, installed, err)
		}
		rows, total, err := s.Query(Query{Scope: ScopeFolder, Limit: 1, Offset: 1})
		if err != nil || total != 2 || !sameIDs(ids(rows), "a") {
			t.Fatalf("offline page: %v, %d, %v", ids(rows), total, err)
		}
	}
	check(false)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.upgradeBrowse(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	check(false)
	offline := errors.New("offline")
	syncer := NewSyncer(s, &fakeLister{errs: map[string]error{"": offline}}, rowOf, nil, quiet())
	if err := syncer.Sync(t.Context()); !errors.Is(err, offline) {
		t.Fatalf("sync error lost: %v", err)
	}
	check(true)
}

func TestDeepPageKeepsFolderAndTieOrder(t *testing.T) {
	s := openTemp(t)
	upsert(t, s, file("c", "", "a", 3), folder("dir", "", "z"), file("d", "", "b", 4), file("a", "", "a", 3), file("b", "", "a", 3))
	for _, sort := range []string{"name", "size", "modified", "created"} {
		for _, asc := range []bool{false, true} {
			q := Query{Scope: ScopeFolder, Sort: sort, Asc: asc}
			all, _, err := s.Query(q)
			if err != nil || len(all) != 5 || all[0].ID != "dir" {
				t.Fatalf("%s, asc=%v: %v, %v", sort, asc, ids(all), err)
			}
			q.Offset, q.Limit = 3, 2
			page, total, err := s.Query(q)
			if err != nil || total != len(all) || !slices.Equal(page, all[3:]) {
				t.Fatalf("%s, asc=%v: %v, want %v, total %d, %v", sort, asc, ids(page), ids(all[3:]), total, err)
			}
		}
	}
}

func TestQueryLiteralSearchPages(t *testing.T) {
	s := openTemp(t)
	const needle = `É%_\猫`
	a, b := file("a", "", `pré%_\猫`, 5), file("b", "p", "PR"+needle, 5)
	a.ModifiedTime, b.ModifiedTime = "same", "same"
	a.CreatedTime, b.CreatedTime = "2026-01-03T03:00:00.1002+03:00", "2026-01-03T00:00:00.1003Z"
	archive := file("c", "", needle+".zip", 8)
	archive.Category = "archive"
	gone := file("t", "", needle, 10)
	gone.Trashed = true
	upsert(t, s, a, b, archive, gone, folder("p", "", needle), file("d", "", `É%a\猫`, 0), file("e", "", `É_\猫`, 0), file("f", "", `É%_猫`, 0))
	for _, tc := range []struct {
		scope    Scope
		category string
		sort     string
		want     []string
	}{
		{ScopeSearch, "", "size", []string{"p", "c", "a", "b"}},
		{ScopeFiles, "", "size", []string{"c", "a", "b"}},
		{ScopeSearch, "other", "name", []string{"p", "c"}},
		{ScopeFiles, "other", "name", []string{"c"}},
		{ScopeSearch, "video", "modified", []string{"a", "b"}},
		{ScopeFiles, "video", "created", []string{"b", "a"}},
		{ScopeSearch, "image", "created", []string{}},
	} {
		q := Query{Scope: tc.scope, Needle: " " + needle + " ", Category: tc.category, Sort: tc.sort, Limit: 1}
		for offset := -1; offset <= len(tc.want); offset++ {
			q.Offset = offset
			got, total, err := s.Query(q)
			start := max(0, offset)
			want := tc.want[start:min(start+1, len(tc.want))]
			if err != nil || total != len(tc.want) || !slices.Equal(ids(got), want) {
				t.Fatalf("%+v: got %v total=%d err=%v; want %v of %v", q, ids(got), total, err, want, tc.want)
			}
		}
	}
}

func TestQuerySearchPastEndAndShortTail(t *testing.T) {
	s := openTemp(t)
	upsert(t, s, folder("z", "", "hit"), folder("y", "", "hit"), folder("x", "", "hit"),
		folder("w", "", "hit"), file("a", "", "hit", 1), file("b", "", "hit", 1))
	q := Query{Scope: ScopeSearch, Needle: "hit", Sort: "name", Asc: true, Limit: 4}
	for _, tc := range []struct {
		offset int
		want   []string
	}{
		{8, nil}, // No page to read the uncached total from.
		{3, []string{"z", "a", "b"}},
		{2, []string{"y", "z", "a", "b"}},
	} {
		q.Offset = tc.offset
		rows, total, err := s.Query(q)
		if err != nil || total != 6 || !slices.Equal(ids(rows), tc.want) {
			t.Fatalf("offset %d: %v total=%d err=%v; want %v", q.Offset, ids(rows), total, err, tc.want)
		}
	}
}

func TestQueryEmptySearchFollowsRenames(t *testing.T) {
	path := filepath.Join(t.TempDir(), "files.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	upsert(t, s, file("a", "", "old", 1))
	q := Query{Scope: ScopeSearch, Needle: "NEW"}
	for _, name := range []string{"old", "new", "old"} {
		writer, want := s, 0
		if name == "new" {
			writer, want = other, 1
		}
		if err := writer.Patch("a", Patch{Name: &name}); err != nil {
			t.Fatal(err)
		}
		rows, total, err := s.Query(q)
		if err != nil || total != want || len(rows) != want || (want == 1 && rows[0].Name != name) {
			t.Fatalf("after rename to %q: %v total=%d err=%v", name, rows, total, err)
		}
	}
}

// Alternate distinct filters so the first-page cost includes an uncached total.
// A repeated deep page measures scrolling with the previous total available.
func BenchmarkBrowseQuery(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "files.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	const count, limit = 20000, 100
	rows := make([]Row, count)
	for i := range rows {
		id := fmt.Sprintf("file-%012d", i)
		name := fmt.Sprintf("电影 %05d - Season %02d - Episode %03d.mkv", i*7919%count, i%20, i%100)
		r := file(id, fmt.Sprint(i%2), name, int64(i))
		r.ModifiedTime = fmt.Sprintf("2026-01-%02dT%02d:%02d:00Z", 1+i%28, i%24, i%60)
		r.ThumbnailLink = "https://example.test/drive/thumbnails/" + id + "/preview?token=" + id
		rows[i] = r
	}
	if err := s.Upsert(rows); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct {
		label  string
		scope  Scope
		first  string
		second string
		total  int
	}{
		{"rare", ScopeSearch, "电影 0012", "电影 0034", 10},
		{"common", ScopeSearch, "season 0", "season 1", count / 2},
		{"dense", ScopeSearch, ".mkv", "episode", count},
		{"empty", ScopeSearch, "missing", "absent", 0},
		{"filesRare", ScopeFiles, "电影 0012", "电影 0034", 10},
		{"filesCommon", ScopeFiles, "season 0", "season 1", count / 2},
		{"folder", ScopeFolder, "0", "1", count / 2},
	} {
		for _, offset := range []int{0, max(limit, tc.total-limit)} {
			b.Run(fmt.Sprintf("%s/%d", tc.label, offset), func(b *testing.B) {
				q := Query{Scope: tc.scope, Sort: "modified", Offset: offset, Limit: limit}
				value := tc.first
				for b.Loop() {
					if tc.scope == ScopeFolder {
						q.ParentID = value
					} else {
						q.Needle = value
					}
					page, total, err := s.Query(q)
					if err != nil || total != tc.total || len(page) != min(limit, max(0, total-offset)) {
						b.Fatalf("rows=%d total=%d err=%v", len(page), total, err)
					}
					if offset == 0 && value == tc.first {
						value = tc.second
					} else {
						value = tc.first
					}
				}
			})
		}
	}
}

func BenchmarkUsageRepeated(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "files.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	rows := make([]Row, 10000)
	for i := range rows {
		rows[i] = file(fmt.Sprint(i), "", "movie", 1)
	}
	if err := s.Upsert(rows); err != nil {
		b.Fatal(err)
	}
	if _, err := s.UsageByCategory(); err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		sums, err := s.UsageByCategory()
		if err != nil || sums["video"] != int64(len(rows)) {
			b.Fatalf("usage: %v, %v", sums, err)
		}
	}
}
