package services

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/index"
)

func rootReader(d *DriveService, s *accountSession) cloudOp {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloudOp{d: d, s: s, user: s.rec.UserID, client: s.client, generation: s.cloudGeneration}
}

func TestCloudRootLargeDrive(t *testing.T) {
	for _, count := range []int{1000, 10000} {
		t.Run(strconv.Itoa(count), func(t *testing.T) {
			pages, byID := 0, 0
			d, s := timedPlaybackDrive(t, func(req *http.Request) (*http.Response, error) {
				w := httptest.NewRecorder()
				if shortcutLookupID(req) == "folder" {
					byID++
					io.WriteString(w, `{"files":[{"id":"folder","kind":"drive#folder","name":".pkp"}]}`)
					return w.Result(), nil
				}
				q := req.URL.Query()
				if q.Get("parent_id") != "" || strings.Contains(q.Get("filters"), `"name"`) {
					t.Fatalf("unsupported root query: %v", q)
				}
				pages++
				offset, _ := strconv.Atoi(q.Get("page_token"))
				limit, _ := strconv.Atoi(q.Get("limit"))
				if limit <= 0 || offset >= count {
					t.Fatal("invalid cursor", q)
				}
				io.WriteString(w, `{"files":[`)
				end := min(count, offset+limit)
				for i := offset; i < end; i++ {
					if i != offset {
						w.WriteString(",")
					}
					if i == count-1 {
						io.WriteString(w, `{"id":"folder","kind":"drive#folder","name":".pkp"}`)
					} else {
						fmt.Fprintf(w, `{"id":"f%d","kind":"drive#file","name":"%d"}`, i, i)
					}
				}
				io.WriteString(w, `]`)
				if end < count {
					fmt.Fprintf(w, `,"next_page_token":"%d"`, end)
				}
				io.WriteString(w, `}`)
				return w.Result(), nil
			})
			read := func() {
				op := rootReader(d, s)
				if got, err := op.rootFolder(t.Context(), false); err != nil || got != "folder" {
					t.Fatalf("root = %q %v", got, err)
				}
			}
			read()
			cold := pages + byID
			read()
			warm := pages + byID - cold
			t.Logf("%d entries: cold %d requests, subsequent read %d (%d by ID)", count, cold, warm, byID)
			if cold != count/drive.MaxListLimit || warm != 1 || byID != 1 {
				t.Fatal("repeated or incomplete directory walk")
			}
		})
	}
}

func TestCloudRootCoalescesDiscovery(t *testing.T) {
	for _, problem := range []string{"success", "cancel waiter", "cancel leader"} {
		t.Run(problem, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				release := make(chan struct{})
				d, s := timedPlaybackDrive(t, func(r *http.Request) (*http.Response, error) {
					calls++
					if calls == 1 || problem == "cancel leader" && calls == 2 {
						select {
						case <-release:
						case <-r.Context().Done():
							return nil, r.Context().Err()
						}
					}
					return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"files":[{"id":"folder","kind":"drive#folder","name":".pkp"}]}`))}, nil
				})
				read := func(ctx context.Context) <-chan error {
					done := make(chan error, 1)
					go func() {
						op := rootReader(d, s)
						id, err := op.rootFolder(ctx, false)
						if err == nil && id != "folder" {
							err = fmt.Errorf("wrong folder %q", id)
						}
						done <- err
					}()
					return done
				}
				ctxA, cancelA := context.WithCancel(t.Context())
				defer cancelA()
				ctxB, cancelB := context.WithCancel(t.Context())
				defer cancelB()
				a := read(ctxA)
				synctest.Wait()
				b, c := read(ctxB), read(t.Context())
				synctest.Wait()
				if calls != 1 {
					t.Fatalf("concurrent discovery issued %d requests", calls)
				}
				if problem == "cancel waiter" {
					cancelB()
					synctest.Wait()
				}
				if problem == "cancel leader" {
					cancelA()
					synctest.Wait()
				}
				close(release)
				if err := <-a; !errors.Is(err, ctxA.Err()) {
					t.Fatal("leader", err)
				}
				if err := <-b; !errors.Is(err, ctxB.Err()) {
					t.Fatal("waiter", err)
				}
				if err := <-c; err != nil {
					t.Fatal("other reader", err)
				}
				want := 1
				if problem == "cancel leader" {
					want = 2
				}
				if calls != want {
					t.Fatalf("got %d calls, want %d", calls, want)
				}
				time.Sleep(cloudRootLifetime + time.Second)
				if err := <-read(t.Context()); err != nil || calls != want+1 {
					t.Fatal("stale proof was not refreshed", err)
				}
			})
		})
	}
}

func TestCloudRootInvalidation(t *testing.T) {
	for _, problem := range []string{"moved", "renamed", "deleted", "duplicate", "index conflict", "relogin", "offline", "foreign"} {
		t.Run(problem, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server, _ := personalServer(t)
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if problem == "offline" && shortcutLookupID(r) == "folder" {
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				f.serveDrive(w, r)
			})
			d, key := personalDevice(t, f, server, t.TempDir())
			s := d.byKey(key)
			files := f.files["user-a"]
			root := drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder, UserID: "user-a"}
			files[root.ID] = root
			first := rootReader(d, s)
			ctx := t.Context()
			if got, err := first.rootFolder(ctx, false); err != nil || got != root.ID {
				t.Fatal(got, err)
			}
			replacement := root
			replacement.ID = "replacement"
			files[replacement.ID] = replacement
			want := replacement.ID
			var wantErr error
			switch problem {
			case "moved":
				root.ParentID = "elsewhere"
			case "renamed":
				root.Name = ".PKP"
			case "deleted":
				root.Trashed = true
			case "offline":
				want = ""
				wantErr = errLicenseRateLimited
			case "foreign":
				root.UserID = "user-b"
				want = ""
				wantErr = errCloudConflict
			case "duplicate":
				want = ""
				wantErr = errCloudConflict
			case "index conflict":
				idx := s.index()
				if err := idx.store.Upsert([]index.Row{toRow(root), toRow(replacement)}); err != nil {
					t.Fatal(err)
				}
				if err := idx.store.SetMeta(index.MetaFullAt, "ready"); err != nil {
					t.Fatal(err)
				}
				want = ""
				wantErr = errCloudConflict
			case "relogin":
				signIn(t, d, SignInRequest{Login: "a@example.com", Password: "pw-a"})
				if _, err := first.rootFolder(ctx, false); !errors.Is(err, errLicenseIdentity) {
					t.Fatal("old client reused", err)
				}
				want = ""
				wantErr = errCloudConflict
			}
			files[root.ID] = root
			op := rootReader(d, s)
			id, err := op.rootFolder(ctx, true)
			if problem == "duplicate" && err == nil {
				err = op.confirmRoot(ctx, id)
				id = ""
			}
			if id != want || !errors.Is(cloudRequestError(err, err), wantErr) || len(f.writes) != 0 {
				t.Fatalf("folder=%q, err=%v, writes=%v", id, err, f.writes)
			}
		})
	}
}

func TestCloudRootAccountIsolation(t *testing.T) {
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	d, first := personalDevice(t, f, server, t.TempDir())
	second := signIn(t, d, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	for _, key := range []string{first, second, first} {
		op := rootReader(d, d.byKey(key))
		id := "folder-" + op.user
		f.files[op.user][id] = drive.File{ID: id, Kind: drive.KindFolder, Name: ".pkp", UserID: op.user}
		got, err := op.rootFolder(t.Context(), false)
		if err != nil || got != id {
			t.Fatal("wrong account root", got, err)
		}
	}
}

func TestCloudDownloadsRequireCompleteContent(t *testing.T) {
	for _, tc := range []struct {
		name   string
		code   int
		header string
		size   int
		want   error
	}{
		{"full", 200, "", 5, nil}, {"complete 206", 206, "bytes 0-4/5", 5, nil},
		{"unknown size", 206, "bytes 0-4/5", 0, nil}, {"truncated 200", 200, "", 6, errCloudIncomplete},
		{"partial", 206, "bytes 0-4/10", 0, errCloudIncomplete}, {"offset", 206, "bytes 1-5/6", 0, errCloudIncomplete},
		{"bad end", 206, "bytes 0-5/5", 5, errCloudIncomplete}, {"short body", 206, "bytes 0-7/8", 0, errCloudIncomplete},
		{"missing", 206, "", 5, errCloudIncomplete}, {"unknown total", 206, "bytes 0-4/*", 0, errCloudIncomplete},
		{"metadata mismatch", 206, "bytes 0-4/5", 8, errCloudIncomplete}, {"invalid", 206, "bytes 0-4/5 extra", 0, errCloudIncomplete},
		{"duplicate", 206, "bytes 0-4/5", 5, errCloudIncomplete}, {"throttled", 429, "", 0, errLicenseRateLimited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newLicenseFixture(t)
			server, _ := personalServer(t)
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/doc" {
					f.serveDrive(w, r)
					return
				}
				if tc.header != "" {
					w.Header().Add("Content-Range", tc.header)
				}
				if tc.name == "duplicate" {
					w.Header().Add("Content-Range", tc.header)
				}
				w.WriteHeader(tc.code)
				io.WriteString(w, "hello")
			})
			d, key := personalDevice(t, f, server, t.TempDir())
			op := rootReader(d, d.byKey(key))
			got, err := op.download(t.Context(), &drive.File{Phase: drive.PhaseComplete, WebContentLink: f.api.URL + "/doc", Size: drive.Int64(tc.size)})
			if err != tc.want || err == nil && string(got) != "hello" || err != nil && got != nil {
				t.Fatalf("content=%q error=%v, expected %v", got, err, tc.want)
			}
		})
	}
}
