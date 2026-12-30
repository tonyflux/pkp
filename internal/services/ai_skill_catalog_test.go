package services

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func catalogTestZip(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, data := range entries {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func catalogTestGitHubTree(t *testing.T, archive []byte, req *http.Request) ([]byte, bool) {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		t.Fatal(err)
	}
	tree := []catalogTreeEntry{}
	parts := strings.SplitN(strings.TrimPrefix(req.URL.Path, "/"), "/", 4)
	for _, f := range z.File {
		_, name, ok := strings.Cut(f.Name, "/")
		if !ok || name == "" {
			continue
		}
		if req.URL.Host == "raw.githubusercontent.com" && len(parts) == 4 && parts[3] == name {
			r, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			b, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			return b, true
		}
		tree = append(tree, catalogTreeEntry{Path: name, Mode: "100644", Type: "blob", SHA: strings.Repeat("b", 40), Size: int64(f.UncompressedSize64)})
	}
	if strings.Contains(req.URL.Path, "/git/trees/") {
		b, err := json.Marshal(struct {
			Tree      []catalogTreeEntry `json:"tree"`
			Truncated bool               `json:"truncated"`
		}{Tree: tree})
		if err != nil {
			t.Fatal(err)
		}
		return b, true
	}
	return nil, false
}

func TestCatalogTarDecodedBoundAndCancellation(t *testing.T) {
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "hidden", Typeflag: 'Z', Size: catalogArchiveLimit + 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.CopyN(tw, zeroCatalogReader{}, catalogArchiveLimit+1); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := catalogTar(context.Background(), b.Bytes()); err == nil {
		t.Fatal("accepted oversized hidden tar payload")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := catalogTar(ctx, b.Bytes()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

type zeroCatalogReader struct{}

func (zeroCatalogReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestCatalogDialAddressesFallback(t *testing.T) {
	ips := []netip.Addr{netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1")}
	var attempted []string
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		attempted = append(attempted, address)
		if len(attempted) == 1 {
			return nil, errors.New("unreachable")
		}
		return a, nil
	}
	conn, err := catalogDialAddresses(context.Background(), "tcp", "443", ips, dial)
	if err != nil || conn != a || strings.Join(attempted, ",") != "8.8.8.8:443,1.1.1.1:443" {
		t.Fatalf("fallback: %v %v", attempted, err)
	}
	attempted = nil
	if _, err := catalogDialAddresses(context.Background(), "tcp", "443", append(ips, netip.MustParseAddr("127.0.0.1")), dial); err == nil || len(attempted) != 0 {
		t.Fatal("dialed before validating every address")
	}
	var deadlines []time.Duration
	dial = func(ctx context.Context, _, _ string) (net.Conn, error) {
		deadline, ok := ctx.Deadline()
		if !ok {
			t.Fatal("address attempt lacks a deadline")
		}
		deadlines = append(deadlines, time.Until(deadline))
		if len(deadlines) == 1 {
			return nil, context.DeadlineExceeded
		}
		return a, nil
	}
	if _, err := catalogDialAddresses(context.Background(), "tcp", "443", ips, dial); err != nil || len(deadlines) != 2 {
		t.Fatalf("deadline fallback: %v, %v", deadlines, err)
	}
	for _, remaining := range deadlines {
		if remaining <= 0 || remaining > 5*time.Second {
			t.Fatalf("unexpected address deadline: %v", remaining)
		}
	}
}

func TestCatalogGitHubLargeRepository(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	skill := "---\nname: sample\ndescription: test\n---\nbody"
	entries := make([]catalogTreeEntry, 0, 2002)
	for i := range 2000 {
		entries = append(entries, catalogTreeEntry{Path: fmt.Sprintf("other/%d", i), Mode: "100644", Type: "blob", SHA: sha, Size: catalogArchiveLimit})
	}
	entries = append(entries, catalogTreeEntry{Path: "legacy/SKILL.md", Mode: "100644", Type: "blob", SHA: sha, Size: int64(len(skill))}, catalogTreeEntry{Path: "LICENSE", Mode: "100644", Type: "blob", SHA: sha, Size: 7})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch {
			case req.URL.Path == "/repos/owner/repo":
				body = []byte(`{"default_branch":"main"}`)
			case req.URL.Path == "/repos/owner/repo/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			case strings.Contains(req.URL.Path, "/git/trees/"):
				body, _ = json.Marshal(struct {
					Tree      []catalogTreeEntry `json:"tree"`
					Truncated bool               `json:"truncated"`
				}{Tree: entries})
			case req.URL.Host == "raw.githubusercontent.com" && strings.HasSuffix(req.URL.Path, "/legacy/SKILL.md"):
				body = []byte(skill)
			case req.URL.Host == "raw.githubusercontent.com" && strings.HasSuffix(req.URL.Path, "/LICENSE"):
				body = []byte("license")
			default:
				return nil, fmt.Errorf("unexpected request %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	files, license, source, revision, err := catalogGitHub(context.Background(), "owner/repo", "sample")
	if err != nil || string(files["SKILL.md"]) != skill || license != "license" || revision != sha || !strings.HasSuffix(source, "/legacy") {
		t.Fatalf("lookup: %v %q %q %q", err, license, source, revision)
	}
	if !application.System.IsServer() {
		d := &DriveService{}
		got, err := d.AISkillCatalogSource("large-source", "owner/repo")
		if err != nil || len(got) != 1 || got[0].Name != "sample" {
			t.Fatalf("large discovery: %#v %v", got, err)
		}
	}
}

func TestCatalogGitHubTruncatedTree(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	child := strings.Repeat("b", 40)
	skill := "---\nname: sample\ndescription: test\n---\nbody"
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body string
			switch {
			case req.URL.Path == "/repos/owner/repo":
				body = `{"default_branch":"main"}`
			case req.URL.Path == "/repos/owner/repo/git/ref/heads/main":
				body = `{"object":{"type":"commit","sha":"` + sha + `"}}`
			case req.URL.Path == "/repos/owner/repo/git/trees/"+sha && req.URL.RawQuery != "":
				body = `{"tree":[],"truncated":true}`
			case req.URL.Path == "/repos/owner/repo/git/trees/"+sha:
				body = `{"tree":[{"path":"legacy","mode":"040000","type":"tree","sha":"` + child + `"}]}`
			case req.URL.Path == "/repos/owner/repo/git/trees/"+child:
				body = fmt.Sprintf(`{"tree":[{"path":"SKILL.md","mode":"100644","type":"blob","sha":"%s","size":%d}]}`, sha, len(skill))
			case req.URL.Host == "raw.githubusercontent.com":
				body = skill
			default:
				return nil, fmt.Errorf("unexpected request %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	files, _, _, revision, err := catalogGitHub(context.Background(), "owner/repo", "sample")
	if err != nil || revision != sha || string(files["SKILL.md"]) != skill {
		t.Fatalf("truncated fallback: %v %q", err, revision)
	}
}

func TestCatalogGitHubNamedLargeCatalog(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	skill := "---\nname: sample\ndescription: test\n---\nbody"
	entries := make([]catalogTreeEntry, 0, 3001)
	for i := range 3000 {
		entries = append(entries, catalogTreeEntry{Path: fmt.Sprintf("other/%d/SKILL.md", i), Mode: "100644", Type: "blob", SHA: sha, Size: int64(len(skill))})
	}
	entries = append(entries, catalogTreeEntry{Path: "skills/sample/SKILL.md", Mode: "100644", Type: "blob", SHA: sha, Size: int64(len(skill))})
	var rawRequests atomic.Int32
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch {
			case req.URL.Path == "/repos/owner/repo":
				body = []byte(`{"default_branch":"main"}`)
			case req.URL.Path == "/repos/owner/repo/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			case strings.Contains(req.URL.Path, "/git/trees/"):
				body, _ = json.Marshal(struct {
					Tree []catalogTreeEntry `json:"tree"`
				}{entries})
			case req.URL.Host == "raw.githubusercontent.com" && strings.HasSuffix(req.URL.Path, "/skills/sample/SKILL.md"):
				rawRequests.Add(1)
				body = []byte(skill)
			default:
				return nil, fmt.Errorf("unexpected request %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	files, _, _, revision, err := catalogGitHub(context.Background(), "owner/repo", "sample")
	if err != nil || revision != sha || string(files["SKILL.md"]) != skill || rawRequests.Load() != 1 {
		t.Fatalf("named lookup: %v, revision %q, requests %d", err, revision, rawRequests.Load())
	}
}

func TestCatalogGitHubRevisionBranchRef(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"object":{"type":"commit","sha":"` + sha + `"}}`, true},
		{`{"object":{"type":"tree","sha":"` + sha + `"}}`, false},
		{`{"object":{"type":"commit","sha":"bad"}}`, false},
	} {
		client := &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			body := `{"default_branch":"release/feature"}`
			if req.URL.Path != "/repos/owner/repo" {
				if req.URL.Path != "/repos/owner/repo/git/ref/heads/release/feature" {
					return nil, fmt.Errorf("unexpected request %s", req.URL)
				}
				body = tc.body
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
		got, err := catalogGitHubRevision(context.Background(), client, "owner/repo")
		if (err == nil) != tc.valid || (tc.valid && got != sha) {
			t.Fatalf("revision %q: %q, %v", tc.body, got, err)
		}
	}
}

func TestCatalogGitHubInheritedLicenseInstall(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	skill := "---\nname: sample\ndescription: test\n---\nbody"
	archive := catalogTestZip(t, map[string]string{"repo/skills/sample/SKILL.md": skill, "repo/skills/LICENSE.txt": "inherited license", "repo/LICENSE": "root license"})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.Path {
			case "/repos/owner/repo":
				body = []byte(`{"default_branch":"main"}`)
			case "/repos/owner/repo/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			default:
				var ok bool
				body, ok = catalogTestGitHubTree(t, archive, req)
				if !ok {
					return nil, fmt.Errorf("unexpected request %s", req.URL)
				}
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	d := &DriveService{configDir: t.TempDir()}
	if _, err := d.AISkillsSettings(); err != nil {
		t.Fatal(err)
	}
	otherRoot := t.TempDir()
	writeSkillTestFile(t, otherRoot, "sample/SKILL.md", skill)
	if _, err := d.SetAISkillsPath(otherRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetAISkillEnabled("sample", false); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetAISkillsPath(filepath.Join(d.configDir, "skills")); err != nil {
		t.Fatal(err)
	}
	preview, err := d.AISkillCatalogPreview("license-preview", "owner/repo", "sample", "github")
	if err != nil || preview.License != "inherited license" || preview.TargetStatus != "available" {
		t.Fatalf("preview: %#v, %v", preview, err)
	}
	archive = catalogTestZip(t, map[string]string{"repo/skills/sample/SKILL.md": skill, "repo/skills/LICENSE.txt": "changed"})
	installedConfig, err := d.AISkillCatalogInstall(preview.Token)
	if err != nil || len(installedConfig.Skills) != 1 || !installedConfig.Skills[0].Enabled {
		t.Fatalf("install inherited another root's disabled state: %+v, %v", installedConfig, err)
	}
	got, err := os.ReadFile(filepath.Join(d.configDir, "skills", "sample", "LICENSE.txt"))
	if err != nil || string(got) != "inherited license" {
		t.Fatalf("installed license: %q, %v", got, err)
	}
	preview, err = d.AISkillCatalogPreview("collision-preview", "owner/repo", "sample", "github")
	if err != nil || preview.TargetStatus != "exists" || preview.TargetSkillName != "sample" {
		t.Fatalf("collision preview: %#v, %v", preview, err)
	}
}

func TestCatalogRequiresConfiguredRoot(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	skill := "---\nname: sample\ndescription: test\n---\ncontent"
	archive := catalogTestZip(t, map[string]string{"repo/sample/SKILL.md": skill})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.Path {
			case "/repos/owner/repo":
				body = []byte(`{"default_branch":"main"}`)
			case "/repos/owner/repo/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			default:
				var ok bool
				body, ok = catalogTestGitHubTree(t, archive, req)
				if !ok {
					return nil, fmt.Errorf("unexpected request %s", req.URL)
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	d := &DriveService{configDir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(d.configDir, aiSkillsConfigFile), []byte(`{"path":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	preview, err := d.AISkillCatalogPreview("default-from-empty", "owner/repo", "sample", "github")
	if err != nil || preview.TargetStatus != "available" {
		t.Fatalf("preview with legacy empty path: %#v, %v", preview, err)
	}
	if config, err := d.AISkillsSettings(); err != nil || config.Path != filepath.Join(d.configDir, "skills") {
		t.Fatalf("default root not initialized: %#v, %v", config, err)
	}
}

func TestCatalogSourceValidation(t *testing.T) {
	for _, tc := range []struct{ source, want string }{{"anthropics/skills", "github"}, {"open.feishu.cn", "site"}, {"127.0.0.1", ""}, {"localhost", ""}, {"example.com:443", ""}, {"evil.com/path", ""}, {"../repo", ""}, {"UPPER.COM", ""}} {
		if got := catalogOrigin(tc.source); got != tc.want {
			t.Errorf("%q: got %q want %q", tc.source, got, tc.want)
		}
	}
	for _, s := range []string{"127.0.0.1", "::ffff:127.0.0.1", "10.0.0.1", "198.18.0.1", "100.64.0.1", "::1", "fec0::", "feff:ffff:ffff:ffff:ffff:ffff:ffff:ffff"} {
		if catalogPublicIP(netip.MustParseAddr(s)) {
			t.Errorf("accepted %s", s)
		}
	}
	if !catalogPublicIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("rejected public address")
	}
}
func TestCatalogArchiveValidation(t *testing.T) {
	skill := "---\nname: sample\ndescription: test skill\n---\nInstructions"
	b := catalogTestZip(t, map[string]string{"repo/other-name/SKILL.md": skill, "repo/other-name/scripts/run.sh": "hello", "repo/LICENSE": "license text"})
	files, err := catalogZip(b)
	if err != nil {
		t.Fatal(err)
	}
	selected, license, err := catalogSelect(files, "sample", true)
	if err != nil {
		t.Fatal(err)
	}
	if string(selected["scripts/run.sh"]) != "hello" || license != "license text" {
		t.Fatal("selected content or license lost")
	}
	collision, err := catalogZip(catalogTestZip(t, map[string]string{
		"repo/other-name/SKILL.md":               skill,
		"repo/other-name/license/readme":         "local file",
		"repo/other-name/LICENSE.inherited/note": "other file",
		"repo/LICENSE":                           "inherited license",
	}))
	if err != nil {
		t.Fatal(err)
	}
	selected, license, err = catalogSelect(collision, "sample", true)
	if err != nil || license != "inherited license" || string(selected["LICENSE.inherited-2"]) != license || string(selected["license/readme"]) != "local file" {
		t.Fatalf("license collision: %q, %#v, %v", license, selected, err)
	}
	for _, name := range []string{"../escape", "/absolute", "repo/../../escape", "repo/bad\\path"} {
		if _, err := catalogZip(catalogTestZip(t, map[string]string{name: "bad"})); err == nil {
			t.Errorf("accepted %q", name)
		}
	}
	if _, err := catalogZip(catalogTestZip(t, map[string]string{"repo/FILE": "a", "repo/file": "b"})); err == nil {
		t.Fatal("accepted duplicate path")
	}
	files = append(files, catalogArchiveFile{name: "repo/other-name/link", mode: os.ModeSymlink})
	if _, _, err := catalogSelect(files, "sample", true); err == nil {
		t.Fatal("accepted link inside skill")
	}
}

func TestCatalogTarPaths(t *testing.T) {
	archive := func(names ...string) []byte {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		w := tar.NewWriter(gz)
		for _, name := range names {
			typ := byte(tar.TypeReg)
			if strings.HasSuffix(name, "/") || name == "." {
				typ = tar.TypeDir
			}
			if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: typ, Mode: 0600}); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	files, err := catalogTar(context.Background(), archive("./", "./SKILL.md", "./scripts/", "./scripts/run"))
	if err != nil || len(files) != 3 || files[0].name != "SKILL.md" || files[2].name != "scripts/run" {
		t.Fatalf("normalized tar: %#v, %v", files, err)
	}
	for _, names := range [][]string{{"../escape"}, {"./../escape"}, {"/"}, {"a/../escape"}, {"./file", "file"}, {"./", "."}} {
		if _, err := catalogTar(context.Background(), archive(names...)); err == nil {
			t.Errorf("accepted tar paths %q", names)
		}
	}
}
func TestCatalogSiteArchiveGlobalPAX(t *testing.T) {
	skill := "---\nname: sample\ndescription: test\n---\ncontent"
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "commit"}}); err != nil {
		t.Fatal(err)
	}
	if err := tw.WriteHeader(&tar.Header{Name: "SKILL.md", Mode: 0600, Size: int64(len(skill))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, skill); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/agent-skills/index.json":
			fmt.Fprintf(w, `{"$schema":%q,"skills":[{"name":"sample","type":"archive","url":"sample.tar.gz","digest":"sha256:%x"}]}`, catalogSchema, sum)
		case "/.well-known/agent-skills/sample.tar.gz":
			_, _ = w.Write(archive.Bytes())
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	files, _, _, _, err := catalogSiteUsing(context.Background(), server.Client(), server.URL, "sample")
	if err != nil || len(files) != 1 || string(files["SKILL.md"]) != skill {
		t.Fatalf("global PAX archive: %#v, %v", files, err)
	}
}

func TestCatalogSelectCRLFLicense(t *testing.T) {
	for _, ending := range []string{"\r\n---\r\ncontent", "\r\n---"} {
		skill := "---\r\nname: sample\r\ndescription: test\r\nlicense: MIT" + ending
		for _, github := range []bool{false, true} {
			files, license, err := catalogSelect([]catalogArchiveFile{{name: "SKILL.md", data: []byte(skill)}}, "sample", github)
			if err != nil || license != "MIT" || string(files["SKILL.md"]) != skill {
				t.Errorf("github=%v ending=%q: license %q, files %#v, err %v", github, ending, license, files, err)
			}
		}
	}
}

func TestCatalogDiscoverFrontmatterDelimiter(t *testing.T) {
	for _, ending := range []string{"\n---\ncontent", "\n---"} {
		data := "---\nname: sample\ndescription: \"first\n---second\"\nlicense: MIT" + ending
		files := []catalogArchiveFile{{name: "SKILL.md", data: []byte(data)}}
		entries, err := catalogDiscover(context.Background(), files, "owner/repo")
		_, license, selectErr := catalogSelect(files, "sample", true)
		if err != nil || len(entries) != 1 || entries[0].Name != "sample" || selectErr != nil || license != "MIT" {
			t.Errorf("ending %q: %#v, %v, license %q, %v", ending, entries, err, license, selectErr)
		}
	}
}

func TestCatalogDiscoverCancellationAndDuplicateNestedName(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := catalogDiscover(ctx, nil, "owner/repo"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled discovery: %v", err)
	}
	data := []byte("---\nname: sample\ndescription: test\n---\ncontent")
	files := []catalogArchiveFile{{name: "SKILL.md", data: data}, {name: "nested/SKILL.md", data: data}}
	if _, err := catalogDiscover(context.Background(), files, "owner/repo"); err == nil || !strings.Contains(err.Error(), "multiple matching skills") {
		t.Fatalf("ambiguous nested skill: %v", err)
	}
}

func TestCatalogDiscoverNestedAfterSibling(t *testing.T) {
	files := []catalogArchiveFile{
		{name: "a/SKILL.md", data: []byte("---\nname: parent\ndescription: test\n---\n")},
		{name: "a-/SKILL.md", data: []byte("---\nname: sibling\ndescription: test\n---\n")},
		{name: "a/child/SKILL.md", data: []byte("---\nname: child\ndescription: test\n---\n")},
	}
	entries, err := catalogDiscover(context.Background(), files, "owner/repo")
	if err != nil || len(entries) != 2 || entries[0].Name != "parent" || entries[1].Name != "sibling" {
		t.Fatalf("nested discovery: %#v, %v", entries, err)
	}
}

func TestCatalogDiscoverRootBeforePunctuationDirectories(t *testing.T) {
	root := []byte("---\nname: sample\ndescription: test\n---\n")
	other := []byte("---\nname: other\ndescription: test\n---\n")
	for _, dir := range []string{"-examples", "!examples"} {
		files := []catalogArchiveFile{{name: dir + "/SKILL.md", data: other}, {name: "SKILL.md", data: root}}
		entries, err := catalogDiscover(context.Background(), files, "owner/repo")
		if err != nil || len(entries) != 1 || entries[0].Name != "sample" {
			t.Fatalf("%s: %#v, %v", dir, entries, err)
		}
		files[0].data = root
		if _, err := catalogDiscover(context.Background(), files, "owner/repo"); err == nil || !strings.Contains(err.Error(), "multiple matching skills") {
			t.Fatalf("%s duplicate: %v", dir, err)
		}
	}
}

func TestCatalogSiteURL(t *testing.T) {
	base := mustCatalogURL(t, "https://example.com/.well-known/agent-skills/index.json")
	for _, s := range []string{"http://example.com/a", "https://other.example/a", "//127.0.0.1/a", "https://example.com:443/a"} {
		if _, err := catalogSiteURL(base, s); err == nil {
			t.Errorf("accepted %q", s)
		}
	}
	if _, err := catalogSiteURL(base, "sample/SKILL.md"); err != nil {
		t.Fatal(err)
	}
}
func mustCatalogURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
func TestCatalogTargetStatusAndNoOverwrite(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	for _, kind := range []string{"directory", "file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			configDir := t.TempDir()
			skills := filepath.Join(configDir, "skills")
			if err := os.Mkdir(skills, 0700); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(skills, "sample")
			var err error
			switch kind {
			case "directory":
				err = os.Mkdir(target, 0700)
			case "file":
				err = os.WriteFile(target, []byte("original"), 0600)
			case "symlink":
				err = os.Symlink("missing", target)
				if err != nil {
					t.Skipf("symlink unavailable: %v", err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			root, err := catalogOpenRoot(skills)
			if err != nil {
				t.Fatal(err)
			}
			if got := catalogTargetStatus(root, "sample"); got != "exists" {
				t.Fatalf("status = %q", got)
			}
			wantName := ""
			if kind == "directory" {
				wantName = "sample"
			}
			if got := catalogTargetSkillName(root, "sample"); got != wantName {
				t.Fatalf("target skill name = %q, want %q", got, wantName)
			}
			if kind == "directory" && catalogTargetStatus(root, "SAMPLE") == "exists" {
				if got := catalogTargetSkillName(root, "SAMPLE"); got != "sample" {
					t.Fatalf("case variant skill name = %q", got)
				}
			}
			if got := catalogTargetStatus(root, "SAMPLE"); got != "exists" && got != "available" {
				t.Fatalf("case variant status = %q", got)
			} else if _, err := root.Lstat("SAMPLE"); (err == nil) != (got == "exists") {
				t.Fatalf("case variant disagrees with filesystem: status %q, error %v", got, err)
			}
			if got := catalogTargetStatus(root, "absent"); got != "available" {
				t.Fatalf("absent status = %q", got)
			}
			root.Close()
			if got := catalogTargetStatus(root, "sample"); got != "unknown" {
				t.Fatalf("closed root status = %q", got)
			}
			d := &DriveService{configDir: configDir}
			if err := d.setSkillsPathLocked(skills); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(skills)
			if err != nil {
				t.Fatal(err)
			}
			token := "collision-" + kind
			stage := &catalogStage{root: skills, configured: skills, identity: info, files: map[string][]byte{"SKILL.md": []byte("new")}, preview: AISkillCatalogPreview{Name: "sample"}}
			catalogStages.put(token, stagedSkill[catalogStage]{d, stage}, time.Now())
			if _, err := d.AISkillCatalogInstall(token); err == nil {
				t.Fatal("overwrote existing target")
			}
			after, err := os.Lstat(target)
			if err != nil || (kind == "directory" && !after.IsDir()) || (kind == "file" && !after.Mode().IsRegular()) || (kind == "symlink" && after.Mode()&os.ModeSymlink == 0) {
				t.Fatalf("target changed: %v, %v", after, err)
			}
			if kind == "file" {
				data, err := os.ReadFile(target)
				if err != nil || string(data) != "original" {
					t.Fatalf("file changed: %q, %v", data, err)
				}
			}
		})
	}
}

func TestCatalogInstallPinnedAndNoOverwrite(t *testing.T) {
	root := t.TempDir()
	d := &DriveService{configDir: root}
	skills := filepath.Join(root, "skills")
	if err := os.Mkdir(skills, 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.setSkillsPathLocked(skills); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(skills)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("---\nname: sample\ndescription: test skill\n---\noriginal")
	stage := &catalogStage{root: skills, configured: skills, identity: info, files: map[string][]byte{"SKILL.md": data, "references/guide.md": []byte("guide")}, preview: AISkillCatalogPreview{Name: "sample", Source: "owner/repo", Revision: "revision"}}
	catalogStages.put("test-install-token", stagedSkill[catalogStage]{d, stage}, time.Now())
	result, err := d.AISkillCatalogInstall("test-install-token")
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Skills) != 1 {
		t.Fatalf("unexpected skills: %+v", result)
	}
	if result.Skills[0].Source != "owner/repo" || result.Skills[0].Revision != "revision" || result.Skills[0].Change != "unchanged" {
		t.Fatalf("unexpected provenance: %+v", result.Skills[0])
	}
	if err := os.WriteFile(filepath.Join(skills, "sample", "references", "guide.md"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	changed, err := d.AIInspectSkills()
	if err != nil || changed.Skills[0].Change != "changed" {
		t.Fatalf("changed reference: %+v, %v", changed, err)
	}
	if err := os.Symlink("guide.md", filepath.Join(skills, "sample", "references", "link")); err != nil {
		t.Fatal(err)
	}
	unknown, err := d.AIInspectSkills()
	if err != nil || unknown.Skills[0].Change != "unknown" {
		t.Fatalf("unverifiable reference: %+v, %v", unknown, err)
	}
	got, err := os.ReadFile(filepath.Join(skills, "sample", "SKILL.md"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal("installed bytes differ")
	}
	catalogStages.put("test-overwrite-token", stagedSkill[catalogStage]{d, stage}, time.Now())
	if _, err = d.AISkillCatalogInstall("test-overwrite-token"); err == nil {
		t.Fatal("overwrote existing skill")
	}
	got, _ = os.ReadFile(filepath.Join(skills, "sample", "SKILL.md"))
	if !bytes.Equal(got, data) {
		t.Fatal("existing skill changed")
	}
	if err := os.Rename(filepath.Join(skills, "sample"), filepath.Join(skills, "old")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(skills, "sample"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skills, "sample", "SKILL.md"), data, 0600); err != nil {
		t.Fatal(err)
	}
	replaced, err := d.AIInspectSkills()
	if err != nil {
		t.Fatal(err)
	}
	for _, skill := range replaced.Skills {
		if skill.Name == "sample" && (skill.Source != "owner/repo" || skill.Change != "changed") {
			t.Fatalf("recreated skill should compare to location history: %+v", skill)
		}
	}
}
func TestCatalogChangedRoot(t *testing.T) {
	root := t.TempDir()
	d := &DriveService{configDir: root}
	skills := filepath.Join(root, "skills")
	if err := os.Mkdir(skills, 0700); err != nil {
		t.Fatal(err)
	}
	if err := d.setSkillsPathLocked(skills); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(skills)
	stage := &catalogStage{root: skills, configured: skills, identity: info, files: map[string][]byte{"SKILL.md": []byte("x")}, preview: AISkillCatalogPreview{Name: "sample"}}
	if err := os.Rename(skills, skills+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(skills, 0700); err != nil {
		t.Fatal(err)
	}
	catalogStages.put("test-root-token", stagedSkill[catalogStage]{d, stage}, time.Now())
	if _, err := d.AISkillCatalogInstall("test-root-token"); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected changed root, got %v", err)
	}
}
func TestCatalogCancelledFetch(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := catalogFetch(ctx, catalogClient(), "https://skills.sh/api/search?q=test", 1024); err == nil {
		t.Fatal("cancelled request succeeded")
	}
}

func TestCatalogSiteManifests(t *testing.T) {
	skill := "---\nname: sample\ndescription: test skill\n---\ncontent"
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			var paths []string
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				switch r.URL.Path {
				case "/.well-known/agent-skills/index.json":
					if legacy {
						http.NotFound(w, r)
						return
					}
					sum := sha256.Sum256([]byte(skill))
					fmt.Fprintf(w, `{"$schema":%q,"skills":[{"name":"sample","type":"skill-md","url":"sample/SKILL.md","digest":"sha256:%x"}]}`, catalogSchema, sum)
				case "/.well-known/skills/index.json":
					fmt.Fprint(w, `{"skills":[{"name":"sample","files":["SKILL.md"]}]}`)
				case "/.well-known/skills/sample/SKILL.md", "/.well-known/agent-skills/sample/SKILL.md":
					fmt.Fprint(w, skill)
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			files, _, _, _, err := catalogSiteUsing(context.Background(), server.Client(), server.URL, "sample")
			if err != nil {
				t.Fatal(err)
			}
			if string(files["SKILL.md"]) != skill {
				t.Fatal("wrong skill bytes")
			}
			if legacy && (len(paths) < 2 || paths[1] != "/.well-known/skills/index.json") {
				t.Fatalf("wrong fallback: %v", paths)
			}
		})
	}
}

func TestCatalogSitePrefixedZIP(t *testing.T) {
	skill := "---\nname: sample\ndescription: test skill\n---\ncontent"
	archive := append([]byte("self-extracting prefix"), catalogTestZip(t, map[string]string{"SKILL.md": skill})...)
	sum := sha256.Sum256(archive)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/agent-skills/index.json":
			fmt.Fprintf(w, `{"$schema":%q,"skills":[{"name":"sample","type":"archive","url":"sample.zip","digest":"sha256:%x"}]}`, catalogSchema, sum)
		case "/.well-known/agent-skills/sample.zip":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	files, _, _, revision, err := catalogSiteUsing(context.Background(), server.Client(), server.URL, "sample")
	if err != nil || string(files["SKILL.md"]) != skill || revision != fmt.Sprintf("sha256:%x", sum) {
		t.Fatalf("prefixed archive: %#v, %q, %v", files, revision, err)
	}
}

type catalogRoundTripper func(*http.Request) (*http.Response, error)

func (f catalogRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestCatalogSearchFiltersAndErrors(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()
	body := `{"skills":[{"source":"anthropics/skills","skillId":"frontend-design","installs":10},{"source":"open.feishu.cn","skillId":"lark-doc","installs":4},{"source":"127.0.0.1","skillId":"bad","installs":1},{"source":"owner/repo","skillId":"../bad","installs":1}]}`
	status := http.StatusOK
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			if req.URL.Host != "www.skills.sh" || req.URL.Path != "/api/search" || req.URL.Query().Get("q") != "user query" {
				t.Fatalf("unexpected request: %s", req.URL)
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	d := &DriveService{}
	got, err := d.AISkillCatalogSearch("search-test", "user query")
	if err != nil || len(got) != 2 || got[0].Origin != "github" || got[1].Origin != "site" {
		t.Fatalf("search: %#v %v", got, err)
	}
	body = `{}`
	if _, err := d.AISkillCatalogSearch("search-test", "user query"); err == nil {
		t.Fatal("invalid response treated as empty results")
	}
	status = http.StatusTooManyRequests
	if _, err := d.AISkillCatalogSearch("search-test", "user query"); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("rate limit not reported: %v", err)
	}
}

func TestCatalogParseSource(t *testing.T) {
	for _, tc := range []struct{ input, source, name, origin string }{
		{"owner/repo", "owner/repo", "", "github"},
		{"owner_name/repo.name@skill", "owner_name/repo.name", "skill", "github"},
		{"a/repo", "a/repo", "", "github"},
		{"owner-name/repo", "owner-name/repo", "", "github"},
		{"owner/foo..bar", "owner/foo..bar", "", "github"},
		{"owner/repo.", "owner/repo.", "", "github"},
		{"owner/repo@skill", "owner/repo", "skill", "github"},
		{"https://github.com/owner/repo", "owner/repo", "", "github"},
		{"https://github.com/owner/repo.git/", "owner/repo", "", "github"},
		{"https://skills.sh/owner/repo/skill", "owner/repo", "skill", "github"},
		{"https://www.skills.sh/site/Example.com/skill", "example.com", "skill", "site"},
	} {
		source, name, origin, err := catalogParseSource(tc.input)
		if err != nil || source != tc.source || name != tc.name || origin != tc.origin {
			t.Errorf("%q: %q %q %q %v", tc.input, source, name, origin, err)
		}
	}
	for _, input := range []string{
		"", " owner/repo", "owner/repo@", "owner/repo@a@b", "owner/..", "owner/repo@../bad",
		"evil.com/path", "-owner/repo", "owner-/repo", ".owner/repo", "owner./repo",
		"owner/.", "owner/.git", "https://github.com/owner/.git",
		"http://github.com/owner/repo", "https://user@github.com/owner/repo", "https://github.com:443/owner/repo",
		"https://github.com:/owner/repo", "https://github.com/owner/repo?", "https://github.com/owner/repo#",
		"https://github.com/owner/repo?x=1", "https://github.com/owner/repo#x", "https://github.com/owner/%2e%2e",
		"https://github.com/owner/../repo", "https://github.com.evil.com/owner/repo", "https://skills.sh/site/127.0.0.1/skill",
		"https://skills.sh/site/localhost/skill", "https://skills.sh/site/example.com/../skill", "https://skills.sh/owner/repo/",
		"https://skills.sh/site/host.internal/skill", "https://skills.sh/site/host.local/skill",
	} {
		if _, _, _, err := catalogParseSource(input); err == nil {
			t.Errorf("accepted %q", input)
		}
	}
}

func TestCatalogSourceGitHubDiscovery(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	skill := func(name string) string { return "---\nname: " + name + "\ndescription: test\n---\ntext" }
	archive := catalogTestZip(t, map[string]string{
		"repo/one #?%/SKILL.md":        skill("alpha"),
		"repo/one #?%/nested/SKILL.md": skill("nested"),
		"repo/two/SKILL.md":            skill("beta"),
		"repo/invalid/SKILL.md":        "not a skill",
	})
	var requests []string
	var requestMu sync.Mutex
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			requestMu.Lock()
			requests = append(requests, req.URL.String())
			requestMu.Unlock()
			var body []byte
			switch req.URL.String() {
			case "https://api.github.com/repos/owner/repo":
				body = []byte(`{"default_branch":"main"}`)
			case "https://api.github.com/repos/owner/repo/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			case "https://codeload.github.com/owner/repo/zip/" + sha:
				body = archive
			default:
				var ok bool
				body, ok = catalogTestGitHubTree(t, archive, req)
				if !ok {
					return nil, fmt.Errorf("unexpected request: %s", req.URL)
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	d := &DriveService{configDir: t.TempDir()}
	entries, err := d.AISkillCatalogSource("source", "owner/repo")
	if err != nil || len(entries) != 2 || entries[0].Name != "alpha" || entries[1].Name != "beta" || entries[0].Source != "owner/repo" || entries[0].Origin != "github" {
		t.Fatalf("discovery: %#v, %v, requests %v", entries, err, requests)
	}
	for _, entry := range entries {
		preview, err := d.AISkillCatalogPreview("preview", entry.Source, entry.Name, entry.Origin)
		if err != nil || preview.Name != entry.Name || preview.Revision != sha || preview.SourceURL != "https://github.com/owner/repo/tree/"+sha+map[string]string{"alpha": "/one%20%23%3F%25", "beta": "/two"}[entry.Name] {
			t.Fatalf("preview %q: %#v, %v", entry.Name, preview, err)
		}
	}
	entry := entries[1]
	preview, err := d.AISkillCatalogPreview("preview", entry.Source, entry.Name, entry.Origin)
	if err != nil {
		t.Fatalf("installation preview: %v", err)
	}
	if _, err := d.AISkillCatalogInstall(preview.Token); err != nil {
		t.Fatalf("installation: %v", err)
	}
	installed := filepath.Join(d.configDir, "skills", entry.Name, "SKILL.md")
	data, err := os.ReadFile(installed)
	if err != nil || string(data) != skill(entry.Name) {
		t.Fatalf("installed skill: %q, %v", data, err)
	}
	archive = catalogTestZip(t, map[string]string{"repo/two/SKILL.md": skill("beta") + " changed"})
	preview, err = d.AISkillCatalogPreview("preview", entry.Source, entry.Name, entry.Origin)
	if err != nil {
		t.Fatalf("overwrite preview: %v", err)
	}
	if _, err := d.AISkillCatalogInstall(preview.Token); err == nil {
		t.Fatal("overwrote installed skill")
	}
	data, err = os.ReadFile(installed)
	if err != nil || string(data) != skill(entry.Name) {
		t.Fatalf("installed skill changed: %q, %v", data, err)
	}
	before := len(requests)
	entries, err = d.AISkillCatalogSource("source", "https://skills.sh/site/example.com/skill")
	if err != nil || len(entries) != 1 || entries[0].Source != "example.com" || entries[0].Name != "skill" || entries[0].Origin != "site" || len(requests) != before {
		t.Fatalf("selected site: %#v, %v", entries, err)
	}
	archive = catalogTestZip(t, map[string]string{"repo/a/SKILL.md": skill("alpha"), "repo/b/SKILL.md": skill("alpha")})
	if _, err := d.AISkillCatalogSource("source", "owner/repo"); err == nil {
		t.Fatal("accepted ambiguous skill names")
	}
	archive = catalogTestZip(t, map[string]string{"repo/SKILL.md": skill("root"), "repo/child/SKILL.md": skill("child")})
	entries, err = d.AISkillCatalogSource("source", "owner/repo")
	if err != nil || len(entries) != 1 || entries[0].Name != "root" {
		t.Fatalf("root and nested skills: %#v, %v", entries, err)
	}
	if preview, err := d.AISkillCatalogPreview("preview", entries[0].Source, entries[0].Name, entries[0].Origin); err != nil || preview.Name != "root" || preview.SourceURL != "https://github.com/owner/repo/tree/"+sha {
		t.Fatalf("root preview: %#v, %v", preview, err)
	}
	archive = catalogTestZip(t, map[string]string{"repo/invalid/SKILL.md": "invalid"})
	if _, err := d.AISkillCatalogSource("source", "owner/repo"); err == nil {
		t.Fatal("empty discovery treated as success")
	}
}

func TestCatalogPreviewRejectsUnsafeRepository(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	catalogClient = func() *http.Client {
		t.Fatal("unsafe source reached network")
		return nil
	}
	d := &DriveService{}
	for _, source := range []string{"owner/", "owner/.", "owner/..", "owner/.git"} {
		if _, err := d.AISkillCatalogPreview("preview", source, "skill", "github"); err == nil {
			t.Errorf("accepted unsafe source %q", source)
		}
	}
}

func TestCatalogPreviewAcceptsUnderscoreOwner(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	sha := strings.Repeat("a", 40)
	archive := catalogTestZip(t, map[string]string{"repo/SKILL.md": "---\nname: skill\ndescription: valid\n---\ntext"})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.String() {
			case "https://api.github.com/repos/owner_name/foo..bar":
				body = []byte(`{"default_branch":"main"}`)
			case "https://api.github.com/repos/owner_name/foo..bar/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + sha + `"}}`)
			case "https://codeload.github.com/owner_name/foo..bar/zip/" + sha:
				body = archive
			default:
				var ok bool
				body, ok = catalogTestGitHubTree(t, archive, req)
				if !ok {
					return nil, fmt.Errorf("unexpected request: %s", req.URL)
				}
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}
	d := &DriveService{configDir: t.TempDir()}
	entries, err := d.AISkillCatalogSource("source", "owner_name/foo..bar@skill")
	if err != nil || len(entries) != 1 {
		t.Fatalf("source: %#v, %v", entries, err)
	}
	preview, err := d.AISkillCatalogPreview("preview", entries[0].Source, entries[0].Name, entries[0].Origin)
	if err != nil || preview.Name != "skill" {
		t.Fatalf("preview: %#v, %v", preview, err)
	}
}

func TestCatalogSourceCancellation(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	old := catalogClient
	defer func() { catalogClient = old }()
	started := make(chan struct{})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			close(started)
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}
	}
	d := &DriveService{}
	result := make(chan error, 1)
	go func() { _, err := d.AISkillCatalogSource("cancel-source", "owner/repo"); result <- err }()
	<-started
	d.AICancel("cancel-source")
	if err := <-result; !errors.Is(err, errAICancelled) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestCatalogSourceRejectsServer(t *testing.T) {
	if !application.System.IsServer() {
		t.Skip("server catalog boundary")
	}
	if _, err := (&DriveService{}).AISkillCatalogSource("source", "owner/repo@skill"); err == nil || !strings.Contains(err.Error(), "server mode") {
		t.Fatalf("server source: %v", err)
	}
}

func TestSkillPreviewIdleExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		catalog := newSkillStages[catalogStage](4)
		upgrades := newSkillStages[skillUpgradeStage](8)
		d := &DriveService{}
		catalog.put("install", stagedSkill[catalogStage]{d, &catalogStage{}}, time.Now())
		upgrades.put("upgrade", stagedSkill[skillUpgradeStage]{d, &skillUpgradeStage{}}, time.Now())
		time.Sleep(9 * time.Minute)
		if stage, _ := lookupSkillStage(catalog, "install", &DriveService{}, true); stage != nil {
			t.Fatal("another owner could use the token")
		}
		if stage, _ := lookupSkillStage(catalog, "install", d, false); stage == nil {
			t.Fatal("another owner invalidated the token")
		}
		if stage, _ := lookupSkillStage(upgrades, "upgrade", d, false); stage == nil {
			t.Fatal("upgrade expired early")
		}
		time.Sleep(time.Minute + time.Nanosecond)
		synctest.Wait()
		if len(catalog.entries) != 0 || len(upgrades.entries) != 0 {
			t.Fatal("idle skill previews retained past expiry")
		}
	})
}

func TestCatalogReadPreviewFile(t *testing.T) {
	service := &DriveService{}
	other := &DriveService{}
	token := "read-preview-test"
	stage := &catalogStage{files: map[string][]byte{
		"references/guide.md": []byte("reference text"),
		"binary":              {0xff},
		"large":               bytes.Repeat([]byte("x"), aiSkillFileLimit+1),
	}}
	catalogStages.put(token, stagedSkill[catalogStage]{service, stage}, time.Now())
	defer lookupSkillStage(catalogStages, token, service, true)
	if text, err := service.AISkillCatalogReadFile(token, "references/guide.md"); err != nil || text != "reference text" {
		t.Fatalf("reference: %q %v", text, err)
	}
	for _, name := range []string{"../secret", "references/../guide.md", "missing", "binary", "large"} {
		if _, err := service.AISkillCatalogReadFile(token, name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	if _, err := other.AISkillCatalogReadFile(token, "references/guide.md"); err == nil {
		t.Fatal("accepted another owner")
	}
	catalogStages.put(token, stagedSkill[catalogStage]{service, stage}, time.Now().Add(-catalogStages.ttl))
	if _, err := service.AISkillCatalogReadFile(token, "references/guide.md"); err == nil {
		t.Fatal("accepted expired preview")
	}
}
