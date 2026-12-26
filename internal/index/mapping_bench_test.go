package index

import (
	"fmt"
	"path/filepath"
	"testing"
)

// P0: can the OS sort a directory without paying for the UI's sort, count
// and full rows on every page? The cursor is valid only for one unchanged
// snapshot and one kind, never as file identity or a persistent page token.
func BenchmarkMappingPage(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "index.sqlite"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	const count, page = 10000, 100
	batch := make([]Row, page)
	for i := 0; i < count; i += page {
		for j := range batch {
			id := fmt.Sprintf("film-%05d", i+j)
			batch[j] = file(id, "movies", id+".mkv", 68<<30)
		}
		if err = s.Upsert(batch); err != nil {
			b.Fatal(err)
		}
	}
	for _, offset := range []int{0, count - page} {
		want := fmt.Sprintf("film-%05d", offset+page-1)
		b.Run(fmt.Sprintf("ui/%d", offset), func(b *testing.B) {
			q := Query{Scope: ScopeFolder, ParentID: "movies", Sort: "name", Asc: true, Offset: offset, Limit: page}
			for b.Loop() {
				items, total, err := s.Query(q)
				if err != nil || total != count || len(items) != page || items[page-1].ID != want {
					b.Fatalf("incomplete UI page: total=%d err=%v", total, err)
				}
			}
		})
		b.Run(fmt.Sprintf("metadata/%d", offset), func(b *testing.B) {
			// Ascending fixture rowids allow seeking to the previous page's end.
			const query = `SELECT rowid,id,name,size,modified_time FROM files
				WHERE parent_id=? AND trashed=0 AND kind='drive#file' AND rowid>?
				ORDER BY rowid LIMIT ?`
			for b.Loop() {
				rows, err := s.db.Query(query, "movies", offset, page)
				if err != nil {
					b.Fatal(err)
				}
				var cursor, size int64
				var id, name, modified string
				n := 0
				for rows.Next() {
					if err = rows.Scan(&cursor, &id, &name, &size, &modified); err != nil {
						rows.Close()
						b.Fatal(err)
					}
					n++
				}
				if rows.Err() != nil || n != page || id != want || size != 68<<30 {
					b.Fatalf("incomplete metadata page: n=%d last=%s err=%v", n, id, rows.Err())
				}
			}
		})
	}
}
