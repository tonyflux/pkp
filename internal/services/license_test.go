package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
)

type licenseFixture struct {
	api         *accountsAPI
	pub         ed25519.PublicKey
	priv        ed25519.PrivateKey
	now         time.Time
	mu          sync.Mutex
	files       map[string]map[string]drive.File
	data        map[string][]byte
	writes      []string
	apiCalls    []string
	verifyCode  int
	verifyErr   string
	activateErr string
	revoked     bool
	maxDevices  int
	devices     map[string]bool
	trashCalls  int
	failUpload  bool
	contentLink string
	requests    map[string]int
	vault       memoryVault
}

func newLicenseFixture(t *testing.T) (*licenseFixture, *httptest.Server) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	api := newAccountsAPI(t)
	api.add("a@example.com", "pw-a", "user-a")
	api.add("b@example.com", "pw-b", "user-b")
	lf := &licenseFixture{
		api:        api,
		pub:        pub,
		priv:       priv,
		now:        time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC),
		files:      map[string]map[string]drive.File{"user-a": {}, "user-b": {}},
		data:       map[string][]byte{},
		maxDevices: 2,
		devices:    map[string]bool{},
		requests:   map[string]int{},
	}
	api.Config.Handler = http.HandlerFunc(lf.serveDrive)
	licSrv := httptest.NewServer(http.HandlerFunc(lf.serveLicense))
	t.Cleanup(licSrv.Close)
	return lf, licSrv
}

func writeLicenseJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (f *licenseFixture) userForAuth(r *http.Request) string {
	login := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer a:")
	f.api.mu.Lock()
	user, dead := f.api.subs[login], f.api.dead[login]
	f.api.mu.Unlock()
	if dead {
		return ""
	}
	return user
}

func (f *licenseFixture) serveDrive(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.requests[r.Method+" "+r.URL.Path]++
	f.mu.Unlock()
	if strings.HasPrefix(r.URL.Path, "/cloud-content/") {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := strings.TrimPrefix(r.URL.Path, "/cloud-content/")
		_, _ = w.Write(f.data[id])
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
	user := f.userForAuth(r)
	if user == "" {
		f.api.serve(w, r)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()

	if r.Method == http.MethodPost && r.URL.Path == "/drive/v1/files:batchTrash" {
		f.trashCalls++
		var body struct {
			IDs []string `json:"ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, id := range body.IDs {
			delete(f.files[user], id)
			delete(f.data, id)
		}
		writeLicenseJSON(w, map[string]any{"task_id": ""})
		return
	}
	if r.URL.Path == "/drive/v1/files" && r.Method == http.MethodGet {
		q := r.URL.Query()
		parent := q.Get("parent_id")
		var filters drive.Filters
		if json.Unmarshal([]byte(q.Get("filters")), &filters) != nil || filters["name"] != nil || filters["trashed"]["eq"] != false {
			// A business error need not arrive as HTTP 400.
			writeLicenseJSON(w, map[string]string{"error": "file_invalid_file_filters"})
			return
		}
		page := drive.FileList{Files: []drive.File{}}
		id := shortcutLookupID(r)
		for _, file := range f.files[user] {
			if (file.ParentID == parent || id == file.ID) && !file.Trashed {
				page.Files = append(page.Files, file)
			}
		}
		sort.Slice(page.Files, func(i, j int) bool { return page.Files[i].ID < page.Files[j].ID })
		writeLicenseJSON(w, page)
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
		if f.failUpload && body.Kind == drive.KindFile {
			http.Error(w, "upload failed", http.StatusServiceUnavailable)
			return
		}
		if body.Kind == drive.KindFolder {
			file := drive.File{ID: "folder", Name: body.Name, ParentID: body.ParentID, Kind: body.Kind, UserID: user}
			f.files[user][file.ID] = file
			writeLicenseJSON(w, map[string]any{"file": file})
			return
		}
		id := fmt.Sprintf("temp-%d", len(f.writes))
		file := drive.File{ID: id, Name: body.Name, ParentID: body.ParentID, Kind: body.Kind, UserID: user, Phase: drive.PhaseRunning}
		f.files[user][id] = file
		grant := drive.OSSCredentials{Endpoint: f.api.URL, Bucket: "bucket", Key: id, AccessKeyID: "test", AccessKeySecret: "secret", SecurityToken: "sts"}
		writeLicenseJSON(w, map[string]any{"file": file, "upload_type": "UPLOAD_TYPE_RESUMABLE", "resumable": map[string]any{"provider": "PROVIDER_ALIYUN", "params": grant}})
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
		if strings.HasPrefix(id, "temp-") && f.data[id] != nil {
			file.Phase = drive.PhaseComplete
			f.files[user][id] = file
		}
		if r.URL.Query().Get("usage") == string(drive.UsageFetch) {
			file.WebContentLink = f.api.URL + "/cloud-content/" + id
			if f.contentLink != "" {
				file.WebContentLink = f.contentLink
			}
		}
		writeLicenseJSON(w, file)
		return
	}
	if r.Method == http.MethodPatch {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.writes = append(f.writes, "rename:"+id)
		for _, other := range f.files[user] {
			if other.ParentID == file.ParentID && other.Name == body.Name && other.ID != id {
				w.WriteHeader(http.StatusBadRequest)
				writeLicenseJSON(w, map[string]string{"error": "file_duplicated_name"})
				return
			}
		}
		file.Name = body.Name
		f.files[user][id] = file
		writeLicenseJSON(w, file)
		return
	}
	http.Error(w, "unexpected mutation", http.StatusBadRequest)
}

// Put the real root listing after a case-sensitive near match, including
// on a new drive where the second page will be empty.
func (f *licenseFixture) paginateRoot() {
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.Method == http.MethodGet && r.URL.Path == "/drive/v1/files" && q.Get("parent_id") == "" && q.Get("page_token") == "" {
			writeLicenseJSON(w, drive.FileList{Files: []drive.File{{ID: "other", Kind: drive.KindFile, Name: ".PKP"}}, NextPageToken: "more"})
			return
		}
		f.serveDrive(w, r)
	})
}

func (f *licenseFixture) signDoc(userID, roamToken string, issuedAt, expiresAt time.Time, features []string) LicenseDocument {
	doc := LicenseDocument{
		Version:      1,
		LicenseID:    "lic_0123456789abcdef01234567",
		PikPakUserID: userID,
		Tier:         "pro",
		Features:     features,
		IssuedAt:     issuedAt.UTC().Format(time.RFC3339),
		ExpiresAt:    expiresAt.UTC().Format(time.RFC3339),
		RoamToken:    roamToken,
	}
	return f.signLicense(doc)
}

func (f *licenseFixture) signLicense(doc LicenseDocument) LicenseDocument {
	payload, err := canonicalLicensePayload(doc)
	if err != nil {
		panic(err)
	}
	doc.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(f.priv, payload))
	return doc
}

func (f *licenseFixture) seedCloudLicense(userID string, doc LicenseDocument) string {
	raw, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	for id, file := range f.files[userID] {
		if file.Name == "license.json" {
			delete(f.files[userID], id)
			delete(f.data, id)
		}
	}
	f.files[userID]["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder, UserID: userID}
	// The content endpoint addresses bytes by file ID, not by signed-in user.
	id := "lic-" + userID
	f.files[userID][id] = drive.File{ID: id, ParentID: "folder", Name: "license.json", Kind: drive.KindFile, UserID: userID, Phase: drive.PhaseComplete}
	f.data[id] = raw
	return id
}

func (f *licenseFixture) serveLicense(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apiCalls = append(f.apiCalls, r.URL.Path)

	switch r.URL.Path {
	case "/v1/license/activate":
		var req struct {
			Code         string `json:"code"`
			PikPakUserID string `json:"pikpakUserId"`
			DeviceID     string `json:"deviceId"`
		}
		_ = json.Unmarshal(body, &req)
		if f.activateErr != "" {
			status := http.StatusForbidden
			if f.activateErr == "rate_limited" {
				status = http.StatusTooManyRequests
			}
			w.WriteHeader(status)
			writeLicenseJSON(w, licenseAPIError{Error: f.activateErr, Message: f.activateErr})
			return
		}
		if req.Code != "PKP-VALID-CODE-1234" {
			w.WriteHeader(http.StatusNotFound)
			writeLicenseJSON(w, licenseAPIError{Error: "invalid_code", Message: "invalid"})
			return
		}
		f.devices[req.DeviceID] = true
		doc := f.signDoc(req.PikPakUserID, "pkp_roam_"+strings.Repeat("a", 64), f.now.Add(-time.Hour), f.now.Add(24*time.Hour), []string{"sync", "custom"})
		writeLicenseJSON(w, licenseActivateResponse{License: doc, DeviceCount: len(f.devices), MaxDevices: f.maxDevices})
	case "/v1/license/verify":
		var req struct {
			LicenseID    string `json:"licenseId"`
			PikPakUserID string `json:"pikpakUserId"`
			RoamToken    string `json:"roamToken"`
			DeviceID     string `json:"deviceId"`
		}
		_ = json.Unmarshal(body, &req)
		if f.verifyCode >= 400 {
			w.WriteHeader(f.verifyCode)
			errCode := "unavailable"
			if f.verifyCode == http.StatusTooManyRequests {
				errCode = "rate_limited"
			}
			writeLicenseJSON(w, licenseAPIError{Error: errCode, Message: errCode})
			return
		}
		if f.revoked {
			w.WriteHeader(http.StatusForbidden)
			writeLicenseJSON(w, licenseAPIError{Error: "license_revoked", Message: "revoked"})
			return
		}
		if f.verifyErr != "" {
			w.WriteHeader(http.StatusForbidden)
			writeLicenseJSON(w, licenseAPIError{Error: f.verifyErr, Message: f.verifyErr})
			return
		}
		if !f.devices[req.DeviceID] && len(f.devices) >= f.maxDevices {
			w.WriteHeader(http.StatusForbidden)
			writeLicenseJSON(w, licenseAPIError{Error: "device_limit", Message: "limit"})
			return
		}
		f.devices[req.DeviceID] = true
		writeLicenseJSON(w, licenseVerifyResponse{
			Valid:       new(true),
			Tier:        "pro",
			Features:    []string{"custom", "sync"},
			ExpiresAt:   f.now.Add(24 * time.Hour).UTC().Format(time.RFC3339),
			DeviceCount: len(f.devices),
			MaxDevices:  f.maxDevices,
		})
	default:
		http.NotFound(w, r)
	}
}

func startLicenseService(t *testing.T, f *licenseFixture, licURL string, pub ed25519.PublicKey) (*DriveService, string, string) {
	t.Helper()
	svc := NewDriveService(DriveOptions{
		ConfigDir:        t.TempDir(),
		APIBaseURL:       f.api.URL,
		AuthBaseURL:      f.api.URL,
		NoIndexSync:      true,
		Passwords:        &memoryVault{},
		Logger:           quiet(),
		LicenseAPIURL:    licURL,
		LicensePublicKey: pub,
		LicenseHTTP:      &http.Client{Timeout: 5 * time.Second},
	}, nil)
	svc.licenseNow = func() time.Time { return f.now }
	if err := svc.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil && !errors.Is(err, drive.ErrNoCredentials) {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !svc.shuttingDown() {
			_ = svc.ServiceShutdown()
		}
	})
	a := signIn(t, svc, SignInRequest{Login: "a@example.com", Password: "pw-a"}).Account.ID
	b := signIn(t, svc, SignInRequest{Login: "b@example.com", Password: "pw-b"}).Account.ID
	for _, s := range svc.sessions() {
		s.pkpWG.Wait()
	}
	return svc, a, b
}

func TestLicenseAvailability(t *testing.T) {
	f, server := newLicenseFixture(t)
	for _, tc := range []struct {
		url  string
		key  ed25519.PublicKey
		want bool
	}{
		{server.URL, nil, false},
		{server.URL, f.pub[:1], false},
		{"", f.pub, false},
		{"http://insecure.example.test", f.pub, false},
		{"https://api.example.test?secret=private", f.pub, false},
		{server.URL, f.pub, true},
	} {
		d := NewDriveService(DriveOptions{ConfigDir: t.TempDir(), LicenseAPIURL: tc.url, LicensePublicKey: tc.key}, nil)
		if d.Status().LicenseConfigured != tc.want {
			t.Errorf("unexpected license availability with endpoint=%t, key length=%d", tc.url != "", len(tc.key))
		}
	}
}

func TestLicenseFreeUserHasZeroCloudWrites(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svc, a, _ := startLicenseService(t, f, licSrv.URL, f.pub)

	st, err := svc.CheckLicense(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if st.Active || st.UserID != "user-a" || len(f.writes) != 0 || len(f.files["user-a"]) != 0 {
		t.Fatalf("unexpected free-user license check side effect: status=%+v writes=%v files=%v", st, f.writes, f.files["user-a"])
	}
}

func TestLicenseActivateWithCloudRoamingAndSecondDeviceRecovery(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svc1, a1, b1 := startLicenseService(t, f, licSrv.URL, f.pub)

	st, err := svc1.ActivateLicense(context.Background(), a1, "PKP-VALID-CODE-1234", true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || !st.CloudSaved || st.Source != "cloud" || st.VerifiedMode != "online" || st.UserID != "user-a" || st.Tier != "pro" || st.DeviceCount != 1 {
		t.Fatalf("activated status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(svc1.configDir, "license-"+a1+".json")); err != nil {
		t.Fatalf("local cache missing: %v", err)
	}

	// Account B cannot use A's license and has zero cloud writes.
	stB, err := svc1.CheckLicense(context.Background(), b1)
	if err != nil || stB.Active || len(f.files["user-b"]) != 0 {
		t.Fatalf("account B check = %+v, %v", stB, err)
	}

	// Second clean device signs into PikPak account A and recovers Pro seamlessly from /.pkp/license.json.
	svc2, a2, _ := startLicenseService(t, f, licSrv.URL, f.pub)
	roamed, err := svc2.CheckLicense(context.Background(), a2)
	if err != nil {
		t.Fatal(err)
	}
	if !roamed.Active || !roamed.CloudSaved || roamed.Source != "cloud" || roamed.VerifiedMode != "online" || roamed.DeviceCount != 2 {
		t.Fatalf("roamed status = %+v", roamed)
	}

	// Removing account A cleans up its local license cache without touching cloud /.pkp/license.json.
	if _, err := svc1.RemoveAccount(a1); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(svc1.configDir, "license-"+a1+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("local license cache survived RemoveAccount: %v", err)
	}
	if len(f.files["user-a"]) == 0 {
		t.Fatal("RemoveAccount touched cloud files")
	}
}

func TestLicenseRateLimitAndPartialCloudSyncRecovery(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svc, a, _ := startLicenseService(t, f, licSrv.URL, f.pub)

	// 429 on ActivateLicense maps to errLicenseRateLimited.
	f.mu.Lock()
	f.activateErr = "rate_limited"
	f.mu.Unlock()
	if _, err := svc.ActivateLicense(context.Background(), a, "PKP-VALID-CODE-1234", true); !errors.Is(err, errLicenseRateLimited) {
		t.Fatalf("429 activate err = %v, want %v", err, errLicenseRateLimited)
	}

	// Activate with cloud upload failure still persists local activation and reports CloudError.
	f.mu.Lock()
	f.activateErr = ""
	f.failUpload = true
	f.mu.Unlock()
	partial, err := svc.ActivateLicense(context.Background(), a, "PKP-VALID-CODE-1234", true)
	if err != nil {
		t.Fatalf("partial activate returned error instead of local activation: %v", err)
	}
	if !partial.Active || partial.CloudSaved || partial.Source != "local" || partial.CloudError == "" {
		t.Fatalf("unexpected partial status: %+v", partial)
	}

	// CheckLicense falls back to offline verification on 429 (never errLicenseInvalid).
	f.mu.Lock()
	f.verifyCode = http.StatusTooManyRequests
	f.mu.Unlock()
	offline429, err := svc.CheckLicense(context.Background(), a)
	if err != nil || !offline429.Active || offline429.VerifiedMode != "offline" {
		t.Fatalf("429 check = %+v, %v", offline429, err)
	}

	// SyncLicenseToCloud uploads once PikPak recovers.
	f.mu.Lock()
	f.verifyCode = 0
	f.failUpload = false
	f.mu.Unlock()
	synced, err := svc.SyncLicenseToCloud(context.Background(), a)
	if err != nil || !synced.Active || !synced.CloudSaved || synced.Source != "cloud" || synced.CloudError != "" {
		t.Fatalf("sync license = %+v, %v", synced, err)
	}

	// Stale expired cloud license falls back to valid newer local license.
	staleCloud := f.signDoc("user-a", "pkp_roam_"+strings.Repeat("f", 64), f.now.Add(-48*time.Hour), f.now.Add(-time.Hour), []string{"custom"})
	f.seedCloudLicense("user-a", staleCloud)
	recovered, err := svc.CheckLicense(context.Background(), a)
	if err != nil || !recovered.Active || recovered.Source != "local" || recovered.CloudError == "" {
		t.Fatalf("stale cloud fallback = %+v, %v", recovered, err)
	}
}

func TestLicenseActivationUploadCancellation(t *testing.T) {
	f, srv := newLicenseFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f.files["user-a"]["folder"] = drive.File{ID: "folder", Name: ".pkp", Kind: drive.KindFolder}
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/drive/v1/files" && ctx.Err() == nil {
			f.serveDrive(httptest.NewRecorder(), r)
			cancel()
			<-r.Context().Done()
			return
		}
		f.serveDrive(w, r)
	})
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	st, err := d.ActivateLicense(ctx, key, "PKP-VALID-CODE-1234", true)
	if err != nil || !st.Active || st.CloudSaved || st.Source != "local" || st.CloudError != licenseError(context.Canceled).Error() {
		t.Fatalf("canceled upload lost local activation: %+v, %v", st, err)
	}
	st, err = d.SyncLicenseToCloud(t.Context(), key)
	if err != nil || !st.Active || !st.CloudSaved || st.CloudError != "" {
		t.Fatalf("could not publish saved activation without another code: %+v, %v", st, err)
	}

	// The same cancellation must not hide a concurrent account change.
	s := d.byKey(key)
	op := cloudOp{d: d, s: s, client: s.client, user: "user-a", generation: s.cloudGeneration + 1}
	if got, err := op.syncLicense(ctx, LicenseDocument{}, st); got.Active || !errors.Is(err, errLicenseIdentity) {
		t.Fatalf("cancellation hid a stale session: %+v, %v", got, err)
	}
}

func TestLicensePublicErrorsHideTransportDetails(t *testing.T) {
	f, srv := newLicenseFixture(t)
	d, key, _ := startLicenseService(t, f, srv.URL, f.pub)
	// An invalid path escape makes net/http include the full URL in its error.
	f.mu.Lock()
	f.contentLink = f.api.URL + "/%zz?signature=secret"
	f.mu.Unlock()
	st, err := d.ActivateLicense(t.Context(), key, "PKP-VALID-CODE-1234", true)
	if err != nil || !st.Active || st.CloudSaved || st.CloudError != errCloudRequest.Error() {
		t.Fatalf("activation read-back = %+v, %v", st, err)
	}
	st, err = d.SyncLicenseToCloud(t.Context(), key)
	if err != nil || !st.Active || st.CloudSaved || st.Source != "local" || st.CloudError != errCloudRequest.Error() {
		t.Fatalf("manual sync = %+v, %v", st, err)
	}
	f.mu.Lock()
	f.seedCloudLicense("user-a", f.signDoc("user-a", "new", f.now, f.now.Add(time.Hour), nil))
	f.mu.Unlock()
	if st, err = d.CheckLicense(t.Context(), key); err != nil || !st.Active || st.CloudError != errCloudRequest.Error() {
		t.Fatalf("local fallback = %+v, %v", st, err)
	}
	d.removeLocalLicense(key)
	if st, err = d.CheckLicense(t.Context(), key); st.Active || err != errCloudRequest {
		t.Fatalf("cloud-only check = %+v, %v", st, err)
	}
	d.licenseAPI = srv.URL + "/%zz?signature=secret"
	if st, err = d.ActivateLicense(t.Context(), key, "unused", false); st.Active || err != errLicenseUnconfirmed {
		t.Fatalf("activation request = %+v, %v", st, err)
	}
}

func TestLicenseErrorPreservesSafeCategories(t *testing.T) {
	secret := errors.New("OSS: signed URL, sts=secret")
	for _, tc := range []struct{ cause, want error }{
		{errLicenseUnconfirmed, errLicenseUnconfirmed},
		{errCloudConflict, errCloudConflict},
		{&drive.APIError{Status: 200, Name: "file_invalid_file_filters"}, errCloudRequest},
		{licenseDenial("license_revoked"), errLicenseRevoked},
		{&drive.APIError{Status: 429, Description: "secret"}, errLicenseRateLimited},
		{&drive.APIError{Status: 401, Description: "secret"}, errLicenseIdentity},
		{drive.ErrPasswordRequired, drive.ErrPasswordRequired},
		{drive.ErrNoCredentials, drive.ErrNoCredentials},
		{context.Canceled, context.Canceled},
		{context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		err := licenseError(errors.Join(tc.cause, secret))
		if !errors.Is(err, tc.want) || errors.Is(err, secret) || strings.Contains(err.Error(), "secret") || sessionEnded(err) != sessionEnded(tc.cause) {
			t.Errorf("unsafe error or lost category: %v (want %v)", err, tc.want)
		}
	}
}

func TestLicenseLocalOnlyOfflineFallbackAndRevocation(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svc, a, _ := startLicenseService(t, f, licSrv.URL, f.pub)

	st, err := svc.ActivateLicense(context.Background(), a, "PKP-VALID-CODE-1234", false)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || st.CloudSaved || st.Source != "local" || len(f.writes) != 0 {
		t.Fatalf("local-only activation unexpected: %+v writes=%v", st, f.writes)
	}

	f.mu.Lock()
	f.verifyCode = http.StatusServiceUnavailable
	f.mu.Unlock()
	offline, err := svc.CheckLicense(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	if !offline.Active || offline.VerifiedMode != "offline" || offline.Source != "local" {
		t.Fatalf("offline fallback = %+v", offline)
	}

	f.mu.Lock()
	f.verifyCode = 0
	f.revoked = true
	f.mu.Unlock()
	if _, err := svc.CheckLicense(context.Background(), a); !errors.Is(err, errLicenseRevoked) {
		t.Fatalf("revoked error = %v, want %v", err, errLicenseRevoked)
	}
	if _, err := os.Stat(filepath.Join(svc.configDir, "license-"+a+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("revoked local license cache was not cleared: %v", err)
	}
}

func TestLicenseValidationRejectsTamperedWrongUserExpiredAndMissingKey(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svcNoKey, a0, _ := startLicenseService(t, f, licSrv.URL, nil)
	if _, err := svcNoKey.ActivateLicense(context.Background(), a0, "PKP-VALID-CODE-1234", false); !errors.Is(err, errLicenseNotConfigured) {
		t.Fatalf("missing key activate = %v, want %v", err, errLicenseNotConfigured)
	}

	svc, a, _ := startLicenseService(t, f, licSrv.URL, f.pub)

	validDoc := f.signDoc("user-a", "pkp_roam_"+strings.Repeat("b", 64), f.now.Add(-time.Hour), f.now.Add(24*time.Hour), []string{"custom"})
	tampered := validDoc
	tampered.Tier = "enterprise"
	f.seedCloudLicense("user-a", tampered)
	if _, err := svc.CheckLicense(context.Background(), a); !errors.Is(err, errLicenseInvalid) {
		t.Fatalf("tampered check = %v, want %v", err, errLicenseInvalid)
	}

	otherDoc := f.signDoc("user-b", "pkp_roam_"+strings.Repeat("c", 64), f.now.Add(-time.Hour), f.now.Add(24*time.Hour), []string{"custom"})
	f.seedCloudLicense("user-a", otherDoc)
	if _, err := svc.CheckLicense(context.Background(), a); !errors.Is(err, errLicenseOwner) {
		t.Fatalf("wrong owner check = %v, want %v", err, errLicenseOwner)
	}

	expiredDoc := f.signDoc("user-a", "pkp_roam_"+strings.Repeat("d", 64), f.now.Add(-48*time.Hour), f.now.Add(-time.Hour), []string{"custom"})
	f.seedCloudLicense("user-a", expiredDoc)
	if _, err := svc.CheckLicense(context.Background(), a); !errors.Is(err, errLicenseExpired) {
		t.Fatalf("expired check = %v, want %v", err, errLicenseExpired)
	}
}

func TestLicenseActivateReplacesExistingCloudLicense(t *testing.T) {
	f, licSrv := newLicenseFixture(t)
	svc, a, _ := startLicenseService(t, f, licSrv.URL, f.pub)

	oldDoc := f.signDoc("user-a", "pkp_roam_"+strings.Repeat("e", 64), f.now.Add(-2*time.Hour), f.now.Add(time.Hour), []string{"custom"})
	f.seedCloudLicense("user-a", oldDoc)

	st, err := svc.ActivateLicense(context.Background(), a, "PKP-VALID-CODE-1234", true)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Active || !st.CloudSaved || f.trashCalls != 1 {
		t.Fatalf("replace status=%+v trashCalls=%d", st, f.trashCalls)
	}
	var canonical []byte
	for _, file := range f.files["user-a"] {
		if file.Name == "license.json" {
			canonical = f.data[file.ID]
		}
	}
	if bytes.Contains(canonical, []byte(oldDoc.RoamToken)) {
		t.Fatal("old license.json was not replaced")
	}
}

func TestLicenseDeterministicCrossLanguageVector(t *testing.T) {
	seed := bytes.Repeat([]byte{0x42}, ed25519.SeedSize)
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	doc := LicenseDocument{
		Version:      1,
		LicenseID:    "lic_0123456789abcdef01234567",
		PikPakUserID: "user-vec-1",
		Tier:         "pro",
		Features:     []string{"sync", "custom"},
		IssuedAt:     "2026-12-17T00:00:00Z",
		ExpiresAt:    "2027-12-17T00:00:00Z",
		RoamToken:    "pkp_roam_" + strings.Repeat("a", 64),
	}
	payload, err := canonicalLicensePayload(doc)
	if err != nil {
		t.Fatal(err)
	}
	doc.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, payload))
	if err := verifyLicenseDocument(doc, "user-vec-1", pub, time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatalf("vector verification failed: %v", err)
	}
}
