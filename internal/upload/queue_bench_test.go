package upload

import (
	"strconv"
	"sync/atomic"
	"testing"
)

// Two active files among a batch of photos. With -cpu=8 each has four
// concurrent part readers reporting a cumulative count in 32 KiB steps.
func BenchmarkQueueProgress(b *testing.B) {
	q := New(nil, 2, nil)
	for i := range 512 {
		q.addJob(&job{Task: Task{ID: "u" + strconv.Itoa(i+1), State: StateQueued, Size: 8 << 20}})
	}
	active := q.order[:2]
	for _, j := range active {
		j.Size = 64 << 30
		q.setState(j, StateUploading)
	}
	var worker atomic.Uint32
	var sent [2]atomic.Int64
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		i := (worker.Add(1) - 1) % 2
		j := active[i]
		for pb.Next() {
			q.progress(j, sent[i].Add(32<<10))
		}
	})
}

// Files in one dropped tree reuse folders that already exist on the drive.
func BenchmarkQueueFolderFor(b *testing.B) {
	q := New(&fakeBackend{}, 2, nil)
	const parent = "PARENT0123456789abcdefgh"
	const dir = "Photos/2026/December/Family Trip/Originals"
	want, err := q.folderFor(b.Context(), parent, dir)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if id, err := q.folderFor(b.Context(), parent, dir); err != nil || id != want {
			b.Fatalf("cached folder = %q, %v; want %q", id, err, want)
		}
	}
}
