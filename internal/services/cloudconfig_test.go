package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

type cloudConfigFixture struct {
	api                              *accountsAPI
	mu                               sync.Mutex
	files                            map[string]map[string]drive.File
	data                             map[string][]byte
	writes                           []string
	phases                           []string
	folderMode, slotMode, renameMode string
	cdnStatus                        int
	cdnData                          []byte
	cdnShort                         bool
	cdnAuthorization                 bool
	onList                           func(user, parent, token string) *drive.FileList
	before                           func(http.ResponseWriter, *http.Request) bool
}

func newCloudConfigFixture(t *testing.T) (*cloudConfigFixture, *DriveService, string, string) {
	t.Helper()
	api := newAccountsAPI(t)
	api.add("a@example.com", "pw-a", "user-a")
	api.add("b@example.com", "pw-b", "user-b")
	f := &cloudConfigFixture{api: api, files: map[string]map[string]drive.File{"user-a": {}, "user-b": {}}, data: map[string][]byte{}}
	api.Config.Handler = http.HandlerFunc(f.serve)
	svc := startAccounts(t, t.TempDir(), api, &memoryVault{})
	a := signIn(t, svc, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	b := signIn(t, svc, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	return f, svc, a, b
}

func (f *cloudConfigFixture) seed(data []byte) {
	f.files["user-a"]["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder, UserID: "user-a"}
	if data != nil {
		f.files["user-a"]["canonical"] = drive.File{ID: "canonical", ParentID: "folder", Name: "account.json", Kind: drive.KindFile, UserID: "user-a", Phase: drive.PhaseComplete}
		f.data["canonical"] = data
	}
}

func (f *cloudConfigFixture) serve(w http.ResponseWriter, r *http.Request) {
	if f.before != nil && f.before(w, r) {
		return
	}
	if strings.HasPrefix(r.URL.Path, "/cloud-content/") {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.cdnAuthorization = f.cdnAuthorization || r.Header.Get("Authorization") != ""
		if f.cdnStatus != 0 {
			w.WriteHeader(f.cdnStatus)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, "/cloud-content/")
		data := f.data[id]
		if f.cdnData != nil {
			data = f.cdnData
		}
		if f.cdnShort {
			w.Header().Set("Content-Length", strconv.Itoa(len(data)+10))
		}
		_, _ = w.Write(data)
		if f.renameMode == "race-before-publish" && strings.HasPrefix(id, "temp-") {
			file := f.files["user-a"][id]
			file.ID, file.Name = "canonical", "account.json"
			f.files["user-a"][file.ID], f.data[file.ID] = file, bytes.Clone(data)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, "/bucket/") && r.Method == http.MethodPut {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := strings.TrimPrefix(r.URL.Path, "/bucket/")
		data, _ := io.ReadAll(r.Body)
		f.data[id] = data
		f.writes = append(f.writes, "oss:"+id)
		w.Header().Set("ETag", `"stored"`)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/drive/v1/files") {
		f.api.serve(w, r)
		return
	}
	login := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer a:")
	f.api.mu.Lock()
	user, dead := f.api.subs[login], f.api.dead[login]
	f.api.mu.Unlock()
	if user == "" || dead {
		f.api.serve(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	encode := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.URL.Path == "/drive/v1/files" && r.Method == http.MethodGet {
		q := r.URL.Query()
		parent, token := q.Get("parent_id"), q.Get("page_token")
		if f.onList != nil {
			if page := f.onList(user, parent, token); page != nil {
				encode(page)
				return
			}
		}
		var filters drive.Filters
		_ = json.Unmarshal([]byte(q.Get("filters")), &filters)
		page := drive.FileList{Files: []drive.File{}}
		for _, file := range f.files[user] {
			if file.ParentID != parent || file.Trashed {
				continue
			}
			if value, ok := filters["phase"]["eq"]; ok && value != file.Phase {
				continue
			}
			if value, ok := filters["kind"]["eq"]; ok && value != file.Kind {
				continue
			}
			page.Files = append(page.Files, file)
		}
		sort.Slice(page.Files, func(i, j int) bool { return page.Files[i].ID < page.Files[j].ID })
		encode(page)
		return
	}
	if r.URL.Path == "/drive/v1/files" && r.Method == http.MethodPost {
		var body struct {
			Name     string `json:"name"`
			ParentID string `json:"parent_id"`
			Kind     string `json:"kind"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, user+":"+body.Kind+":"+body.Name)
		if body.Kind == drive.KindFolder {
			file := drive.File{ID: "folder", Name: body.Name, ParentID: body.ParentID, Kind: body.Kind, UserID: user}
			if f.folderMode == "numbered" {
				file.Name = ".pkp(1)"
			}
			if f.folderMode != "lost-without-write" {
				f.files[user][file.ID] = file
			}
			if strings.HasPrefix(f.folderMode, "lost") {
				_, _ = io.WriteString(w, "response lost")
			} else {
				encode(map[string]any{"file": file})
			}
			return
		}
		id := fmt.Sprintf("temp-%d", len(f.writes))
		file := drive.File{ID: id, Name: body.Name, ParentID: body.ParentID, Kind: body.Kind, UserID: user, Phase: drive.PhaseRunning}
		if f.slotMode == "wrong-owner" {
			file.UserID = "user-b"
		}
		f.files[user][id] = file
		if f.slotMode == "lost" || f.slotMode == "lost-with-canonical" {
			if f.slotMode == "lost-with-canonical" {
				f.seed([]byte(`{"version":1,"pikpakUserId":"user-a"}`))
			}
			_, _ = io.WriteString(w, "response lost")
			return
		}
		grant := drive.OSSCredentials{Endpoint: f.api.URL, Bucket: "bucket", Key: id, AccessKeyID: "test", AccessKeySecret: "secret", SecurityToken: "sts"}
		if f.slotMode == "missing-grant" {
			grant.SecurityToken = ""
		}
		encode(map[string]any{"file": file, "upload_type": "UPLOAD_TYPE_RESUMABLE", "resumable": map[string]any{"provider": "PROVIDER_ALIYUN", "params": grant}})
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")
	file, ok := f.files[user][id]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":"file_not_found"}`)
		return
	}
	if r.Method == http.MethodGet {
		if strings.HasPrefix(id, "temp-") && r.URL.Query().Get("usage") == "" {
			file.Phase = drive.PhaseComplete
			if len(f.phases) != 0 {
				file.Phase = f.phases[0]
				if len(f.phases) > 1 {
					f.phases = f.phases[1:]
				}
			}
			f.files[user][id] = file
		}
		if r.URL.Query().Get("usage") == string(drive.UsageFetch) {
			file.WebContentLink = f.api.URL + "/cloud-content/" + id
		}
		encode(file)
		return
	}
	if r.Method == http.MethodPatch {
		f.writes = append(f.writes, "rename:"+id)
		file.Name = "account.json"
		if f.renameMode == "numbered" {
			file.Name += "(1)"
		}
		if f.renameMode != "lost-without-write" {
			f.files[user][id] = file
		}
		if f.renameMode == "duplicate" {
			copy := file
			copy.ID = "competitor"
			f.files[user][copy.ID], f.data[copy.ID] = copy, bytes.Clone(f.data[id])
		}
		if strings.HasPrefix(f.renameMode, "lost") {
			_, _ = io.WriteString(w, "response lost")
		} else {
			encode(file)
		}
		return
	}
	http.Error(w, "unexpected mutation", http.StatusBadRequest)
}

func TestCloudConfigReadAndExplicitAccountInitialization(t *testing.T) {
	f, svc, a, b := newCloudConfigFixture(t)
	if svc.Status().AccountID != b || len(f.writes) != 0 {
		t.Fatal("sign-in wrote cloud metadata or did not select B")
	}
	status, err := svc.CloudConfig(context.Background(), a)
	if err != nil || status.Initialized || status.AccountID != a || status.UserID != "user-a" || len(f.writes) != 0 {
		t.Fatalf("read-only status=%+v writes=%v err=%v", status, f.writes, err)
	}
	status, err = svc.InitializeCloudConfig(context.Background(), a)
	if err != nil || !status.Initialized || status.AccountID != a || status.UserID != "user-a" {
		t.Fatalf("initialize A while B current: %+v %v", status, err)
	}
	if svc.Status().AccountID != b || len(f.files["user-b"]) != 0 || len(svc.byKey(a).queue().List()) != 0 {
		t.Fatal("initialization crossed accounts or entered the user upload queue")
	}
	want := []byte(`{"version":1,"pikpakUserId":"user-a"}`)
	for id, file := range f.files["user-a"] {
		if file.Kind == drive.KindFile {
			if file.Name != "account.json" || file.ParentID != "folder" || !bytes.Equal(f.data[id], want) {
				t.Fatalf("wrong canonical file: %+v bytes=%q", file, f.data[id])
			}
		}
	}
	if !regexp.MustCompile(`^user-a:drive#file:\.account-[0-9a-f]{32}\.tmp$`).MatchString(f.writes[1]) {
		t.Fatalf("unsafe staging filename: %v", f.writes)
	}
	writes := append([]string(nil), f.writes...)
	other := startAccounts(t, t.TempDir(), f.api, &memoryVault{})
	otherID := signIn(t, other, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	for _, initialize := range []bool{false, true} {
		status, err = other.cloudConfig(context.Background(), otherID, initialize)
		if err != nil || !status.Initialized || status.UserID != "user-a" || !reflect.DeepEqual(writes, f.writes) {
			t.Fatalf("other device rewrote metadata: %+v %v writes=%v", status, err, f.writes)
		}
	}
	if f.cdnAuthorization {
		t.Fatal("account Authorization leaked to CDN")
	}
	delete(f.files["user-a"], "temp-2")
	status, err = svc.CloudConfig(context.Background(), a)
	if err != nil || status.Initialized || !reflect.DeepEqual(writes, f.writes) {
		t.Fatalf("deleted config was recreated by a check: %+v %v", status, err)
	}
}

func TestCloudConfigExistingDocumentsAreNeverRewritten(t *testing.T) {
	valid := `{"version":1,"pikpakUserId":"user-a","future":{"keep":true}}`
	for _, tc := range []struct {
		name, body string
		want       error
	}{
		{"unknown-fields", valid, nil},
		{"limit", valid + strings.Repeat(" ", cloudConfigLimit-len(valid)), nil},
		{"oversize", valid + strings.Repeat(" ", cloudConfigLimit+1-len(valid)), errCloudConfigInvalid},
		{"empty", "", errCloudConfigInvalid},
		{"malformed", "{", errCloudConfigInvalid},
		{"trailing", valid + " not-json", errCloudConfigInvalid},
		{"second-document", valid + "{}", errCloudConfigInvalid},
		{"missing-version", `{"pikpakUserId":"user-a"}`, errCloudConfigInvalid},
		{"missing-user", `{"version":1}`, errCloudConfigInvalid},
		{"null", "null", errCloudConfigInvalid},
		{"version", `{"version":2,"pikpakUserId":"user-a"}`, errCloudConfigInvalid},
		{"other-user", `{"version":1,"pikpakUserId":"user-b"}`, errCloudConfigOwner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, svc, a, _ := newCloudConfigFixture(t)
			f.seed([]byte(tc.body))
			for _, initialize := range []bool{false, true} {
				status, err := svc.cloudConfig(context.Background(), a, initialize)
				if !errors.Is(err, tc.want) || status.Initialized != (tc.want == nil) || len(f.writes) != 0 || string(f.data["canonical"]) != tc.body {
					t.Fatalf("initialize=%v status=%+v err=%v writes=%v", initialize, status, err, f.writes)
				}
			}
		})
	}
}

func TestCloudConfigPaginationAndConflicts(t *testing.T) {
	for _, scenario := range []string{"later-page", "repeat-token", "duplicate-folder", "file-at-root", "duplicate-file", "folder-at-file", "running", "error", "wrong-parent", "missing-id", "trashed", "foreign-owner"} {
		t.Run(scenario, func(t *testing.T) {
			f, svc, a, _ := newCloudConfigFixture(t)
			f.seed([]byte(`{"version":1,"pikpakUserId":"user-a"}`))
			want := errCloudConfigConflict
			switch scenario {
			case "later-page", "repeat-token":
				f.onList = func(user, parent, token string) *drive.FileList {
					if user != "user-a" {
						return nil
					}
					if token == "" {
						return &drive.FileList{Files: []drive.File{{ID: "unrelated", Name: "keep"}}, NextPageToken: "empty"}
					}
					if token == "empty" {
						return &drive.FileList{NextPageToken: "last"}
					}
					if scenario == "repeat-token" {
						return &drive.FileList{NextPageToken: "empty"}
					}
					id := "canonical"
					if parent == "" {
						id = "folder"
					}
					return &drive.FileList{Files: []drive.File{f.files[user][id]}}
				}
				if scenario == "later-page" {
					want = nil
				}
			case "duplicate-folder":
				file := f.files["user-a"]["folder"]
				file.ID = "second"
				f.files["user-a"][file.ID] = file
			case "file-at-root":
				file := f.files["user-a"]["folder"]
				file.Kind = drive.KindFile
				f.files["user-a"][file.ID] = file
			case "duplicate-file":
				file := f.files["user-a"]["canonical"]
				file.ID = "second"
				f.files["user-a"][file.ID] = file
			case "folder-at-file":
				file := f.files["user-a"]["canonical"]
				file.Kind = drive.KindFolder
				f.files["user-a"][file.ID] = file
			case "running", "error":
				file := f.files["user-a"]["canonical"]
				file.Phase = drive.PhaseRunning
				if scenario == "error" {
					file.Phase = drive.PhaseError
				}
				f.files["user-a"][file.ID] = file
				want = errCloudConfigUnconfirmed
			default:
				f.onList = func(user, parent, token string) *drive.FileList {
					if parent != "" {
						return nil
					}
					file := f.files[user]["folder"]
					switch scenario {
					case "wrong-parent":
						file.ParentID = "elsewhere"
					case "missing-id":
						file.ID = ""
					case "trashed":
						file.Trashed = true
					case "foreign-owner":
						file.UserID = "user-b"
					}
					return &drive.FileList{Files: []drive.File{file}}
				}
				if scenario == "foreign-owner" {
					want = errCloudConfigOwner
				}
			}
			status, err := svc.InitializeCloudConfig(context.Background(), a)
			if !errors.Is(err, want) || status.Initialized != (want == nil) || len(f.writes) != 0 {
				t.Fatalf("status=%+v err=%v writes=%v", status, err, f.writes)
			}
		})
	}
}

func TestCloudConfigIncompleteDownloads(t *testing.T) {
	for _, scenario := range []string{"partial", "status", "no-link"} {
		t.Run(scenario, func(t *testing.T) {
			f, svc, a, _ := newCloudConfigFixture(t)
			f.seed([]byte(`{"version":1,"pikpakUserId":"user-a"}`))
			switch scenario {
			case "partial":
				f.cdnShort = true
			case "status":
				f.cdnStatus = http.StatusPartialContent
			case "no-link":
				f.before = func(w http.ResponseWriter, r *http.Request) bool {
					if strings.HasSuffix(r.URL.Path, "/canonical") {
						_ = json.NewEncoder(w).Encode(f.files["user-a"]["canonical"])
						return true
					}
					return false
				}
			}
			status, err := svc.InitializeCloudConfig(context.Background(), a)
			if !errors.Is(err, errCloudConfigUnconfirmed) || status.Initialized || len(f.writes) != 0 || svc.Status().NeedsPassword {
				t.Fatalf("status=%+v err=%v writes=%v", status, err, f.writes)
			}
		})
	}
}

func TestCloudConfigMutationAmbiguityAndRaces(t *testing.T) {
	for _, tc := range []struct {
		stage, mode string
		want        error
		writes      int
	}{
		{"folder", "lost", nil, 4},
		{"folder", "lost-without-write", errCloudConfigUnconfirmed, 1},
		{"folder", "numbered", errCloudConfigUnconfirmed, 1},
		{"slot", "lost", errCloudConfigUnconfirmed, 2},
		{"slot", "lost-with-canonical", nil, 2},
		{"slot", "wrong-owner", errCloudConfigOwner, 2},
		{"slot", "missing-grant", errCloudConfigUnconfirmed, 2},
		{"rename", "lost", nil, 4},
		{"rename", "lost-without-write", errCloudConfigUnconfirmed, 4},
		{"rename", "numbered", errCloudConfigUnconfirmed, 4},
		{"rename", "duplicate", errCloudConfigConflict, 4},
		{"rename", "race-before-publish", nil, 3},
	} {
		t.Run(tc.stage+"-"+tc.mode, func(t *testing.T) {
			f, svc, a, b := newCloudConfigFixture(t)
			switch tc.stage {
			case "folder":
				f.folderMode = tc.mode
			case "slot":
				f.slotMode = tc.mode
			case "rename":
				f.renameMode = tc.mode
			}
			status, err := svc.InitializeCloudConfig(context.Background(), a)
			if !errors.Is(err, tc.want) || status.Initialized != (tc.want == nil) || len(f.writes) != tc.writes {
				t.Fatalf("status=%+v err=%v writes=%v (want %d)", status, err, f.writes, tc.writes)
			}
			if svc.byKey(a).view(false).NeedsPassword || svc.Status().AccountID != b || len(f.files["user-b"]) != 0 {
				t.Fatal("configuration error affected normal account operations")
			}
			if _, err := svc.Tasks(b, ""); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCloudConfigProcessingCompletionAndCancellation(t *testing.T) {
	for _, scenario := range []string{"complete", "error", "cancel", "deadline", "different-bytes"} {
		t.Run(scenario, func(t *testing.T) {
			f, svc, a, _ := newCloudConfigFixture(t)
			old := taskPoll
			taskPoll = time.Millisecond
			t.Cleanup(func() { taskPoll = old })
			f.phases = []string{drive.PhaseRunning, drive.PhaseComplete}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var want error
			switch scenario {
			case "error":
				f.phases = []string{drive.PhaseRunning, drive.PhaseError}
				want = errCloudConfigUnconfirmed
			case "cancel":
				f.phases = []string{drive.PhaseRunning}
				want = context.Canceled
			case "deadline":
				var deadlineCancel context.CancelFunc
				ctx, deadlineCancel = context.WithTimeout(ctx, 100*time.Millisecond)
				defer deadlineCancel()
				f.phases = []string{drive.PhaseRunning}
				want = context.DeadlineExceeded
			case "different-bytes":
				f.cdnData = []byte(`{"version":1,"pikpakUserId":"user-b"}`)
				want = errCloudConfigInvalid
			}
			polls := 0
			f.before = func(w http.ResponseWriter, r *http.Request) bool {
				if strings.Contains(r.URL.Path, "/temp-") && r.Method == http.MethodGet && r.URL.Query().Get("usage") == "" {
					polls++
					if scenario == "cancel" {
						cancel()
					}
				}
				return false
			}
			status, err := svc.InitializeCloudConfig(ctx, a)
			if !errors.Is(err, want) || status.Initialized != (want == nil) || polls == 0 {
				t.Fatalf("status=%+v err=%v polls=%d writes=%v", status, err, polls, f.writes)
			}
			if want != nil {
				for _, write := range f.writes {
					if strings.HasPrefix(write, "rename:") {
						t.Fatalf("published unconfirmed bytes: %v", f.writes)
					}
				}
			}
		})
	}
}

func TestCloudConfigAccountLifetimeAndSerialization(t *testing.T) {
	for _, scenario := range []string{"switch", "remove", "expire", "relogin", "identity", "concurrent"} {
		t.Run(scenario, func(t *testing.T) {
			f, svc, a, b := newCloudConfigFixture(t)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			f.before = func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/drive/v1/files" && r.Method == http.MethodGet && r.Header.Get("Authorization") == "Bearer a:a@example.com" {
					once.Do(func() { close(entered); <-release })
				}
				return false
			}
			type result struct {
				status CloudConfigStatus
				err    error
			}
			done := make(chan result, 2)
			go func() { s, err := svc.InitializeCloudConfig(context.Background(), a); done <- result{s, err} }()
			<-entered
			var want error
			switch scenario {
			case "switch":
				if _, err := svc.SwitchAccount(b); err != nil {
					t.Fatal(err)
				}
			case "remove":
				if _, err := svc.RemoveAccount(a); err != nil {
					t.Fatal(err)
				}
				want = errNoSuchAccount
			case "expire":
				svc.expire(svc.byKey(a), svc.byKey(a).client)
				want = drive.ErrPasswordRequired
			case "relogin":
				signIn(t, svc, SignInRequest{Login: "a@example.com", Password: "pw-a"})
				want = errCloudConfigIdentity
			case "identity":
				s := svc.byKey(a)
				s.mu.Lock()
				s.rec.UserID = "changed"
				s.mu.Unlock()
				want = errCloudConfigIdentity
			case "concurrent":
				go func() { s, err := svc.InitializeCloudConfig(context.Background(), a); done <- result{s, err} }()
			}
			close(release)
			got := <-done
			if !errors.Is(got.err, want) || got.status.Initialized != (want == nil) {
				t.Fatalf("late result: %+v %v writes=%v", got.status, got.err, f.writes)
			}
			if scenario == "concurrent" {
				second := <-done
				if second.err != nil || !second.status.Initialized || len(f.writes) != 4 {
					t.Fatalf("concurrent create duplicated: %+v %v writes=%v", second.status, second.err, f.writes)
				}
			}
			if want != nil && len(f.writes) != 0 {
				t.Fatalf("stale request started writes: %v", f.writes)
			}
		})
	}
}

func TestCloudConfigRequiresExplicitStableIdentity(t *testing.T) {
	_, svc, a, _ := newCloudConfigFixture(t)
	for _, operation := range []func(context.Context, string) (CloudConfigStatus, error){svc.CloudConfig, svc.InitializeCloudConfig} {
		if _, err := operation(context.Background(), ""); !errors.Is(err, errCloudConfigAccount) {
			t.Fatalf("empty account: %v", err)
		}
		if _, err := operation(context.Background(), "missing"); !errors.Is(err, errNoSuchAccount) {
			t.Fatalf("unknown account: %v", err)
		}
	}
	s := svc.byKey(a)
	for _, user := range []string{"", "not-the-token-user"} {
		s.mu.Lock()
		s.rec.UserID = user
		s.mu.Unlock()
		if _, err := svc.CloudConfig(context.Background(), a); !errors.Is(err, errCloudConfigIdentity) {
			t.Fatalf("user %q accepted: %v", user, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.CloudConfig(ctx, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}
