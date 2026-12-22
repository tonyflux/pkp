package foldersync

import (
	"strconv"
	"testing"
)

// Exercise durable writes, not just JSON encoding: one operation changes in a
// 256-file snapshot, with and without a new immutable baseline generation.
func BenchmarkSyncStore(b *testing.B) {
	for _, stage := range []string{"journal", "baseline"} {
		b.Run(stage, func(b *testing.B) {
			s := &snapshot{Local: map[string]Node{}, Cloud: map[string]Node{}, Complete: true}
			r := &runtimePair{record: pairRecord{Snapshot: s, Baseline: map[string]baseline{}}}
			r.record.Pair.ID = "pair"
			for i := range 256 {
				id := strconv.Itoa(i)
				path := "folder/film-" + id + ".bin"
				entry := tracked(file(path, id, "a"))
				s.Local[path], s.Cloud[path] = *entry.Local, *entry.Cloud
				r.record.Baseline[path] = entry
			}
			op := &operation{ID: "pending", Action: "download", Direction: "download", Path: "new.bin", Stage: "downloaded"}
			r.record.Operations = []*operation{op}
			m := Manager{opts: Options{Dir: b.TempDir()}, pairs: map[string]*runtimePair{"pair": r}}
			if err := m.saveBaselineLocked(r); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			next := "local-install-intent"
			for b.Loop() {
				op.Stage, next = next, op.Stage
				var err error
				if stage == "journal" {
					err = m.saveLocked()
				} else {
					err = m.saveBaselineLocked(r)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
