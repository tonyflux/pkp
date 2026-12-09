package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func setupInstalledSkillService(t *testing.T, root string, skills map[string]struct {
	source   string
	revision string
	files    map[string]string
}) *DriveService {
	t.Helper()
	service := &DriveService{configDir: t.TempDir()}
	for name, spec := range skills {
		raw := make(map[string][]byte, len(spec.files))
		for rel, content := range spec.files {
			writeSkillTestFile(t, filepath.Join(root, name), rel, content)
			raw[rel] = []byte(content)
		}
		if _, err := service.SetAISkillsPath(root); err != nil {
			t.Fatal(err)
		}
		if spec.source != "" {
			settings, err := service.skillsSettingsLocked()
			if err != nil {
				t.Fatal(err)
			}
			if settings.Installs == nil {
				settings.Installs = make(map[string]skillInstall)
			}
			settings.Installs[filepath.Join(filepath.Clean(root), name)] = skillInstall{
				Source:   spec.source,
				Revision: spec.revision,
				Digest:   skillFilesDigest(raw),
			}
			if err := service.saveSkillsSettingsLocked(settings); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := service.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	return service
}

func TestSkillUpgradeCheckUpdates(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()

	shaOld := strings.Repeat("1", 40)
	shaNew := strings.Repeat("2", 40)
	var repoCalls atomic.Int32
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			var body []byte
			switch req.URL.Path {
			case "/repos/owner/mono":
				repoCalls.Add(1)
				body = []byte(`{"default_branch":"main"}`)
			case "/repos/owner/mono/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + shaNew + `"}}`)
			case "/repos/owner/same":
				body = []byte(`{"default_branch":"main"}`)
			case "/repos/owner/same/git/ref/heads/main":
				body = []byte(`{"object":{"type":"commit","sha":"` + shaOld + `"}}`)
			case "/repos/owner/fail":
				return &http.Response{StatusCode: 500, Body: io.NopCloser(strings.NewReader("boom")), Header: make(http.Header)}, nil
			default:
				return nil, fmt.Errorf("unexpected request %s", req.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
		})}
	}

	root := t.TempDir()
	service := setupInstalledSkillService(t, root, map[string]struct {
		source   string
		revision string
		files    map[string]string
	}{
		"alpha":  {source: "owner/mono", revision: shaOld, files: map[string]string{"SKILL.md": "---\nname: alpha\ndescription: a\n---\nv1"}},
		"beta":   {source: "owner/mono", revision: shaOld, files: map[string]string{"SKILL.md": "---\nname: beta\ndescription: b\n---\nv1"}},
		"gamma":  {source: "owner/same", revision: shaOld, files: map[string]string{"SKILL.md": "---\nname: gamma\ndescription: c\n---\nv1"}},
		"delta":  {source: "owner/fail", revision: shaOld, files: map[string]string{"SKILL.md": "---\nname: delta\ndescription: d\n---\nv1"}},
		"manual": {source: "", revision: "", files: map[string]string{"SKILL.md": "---\nname: manual\ndescription: m\n---\nlocal"}},
	})

	statuses, err := service.AICheckSkillUpdates("req-check", root)
	if err != nil {
		t.Fatal(err)
	}
	if repoCalls.Load() != 1 {
		t.Fatalf("expected owner/mono repo metadata to be fetched once, got %d", repoCalls.Load())
	}
	if len(statuses) != 4 {
		t.Fatalf("expected 4 checkable skills (manual skipped), got %+v", statuses)
	}
	byName := make(map[string]AISkillUpdateStatus, len(statuses))
	for _, s := range statuses {
		byName[s.Name] = s
	}
	if byName["alpha"].Status != "update_available" || byName["alpha"].LatestRevision != shaNew {
		t.Fatalf("alpha status = %+v", byName["alpha"])
	}
	if byName["beta"].Status != "update_available" || byName["beta"].LatestRevision != shaNew {
		t.Fatalf("beta status = %+v", byName["beta"])
	}
	if byName["gamma"].Status != "up_to_date" || byName["gamma"].LatestRevision != shaOld {
		t.Fatalf("gamma status = %+v", byName["gamma"])
	}
	if byName["delta"].Status != "error" || byName["delta"].Error == "" {
		t.Fatalf("delta status = %+v", byName["delta"])
	}
}

func TestCatalogSiteRevisionUsingSchemaSkipsArtifactDownload(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/.well-known/agent-skills/index.json" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{"$schema":"`+catalogSchema+`","skills":[{"name":"sample","type":"archive","url":"/a.tgz","digest":"sha256:abc123"}]}`)
	}))
	defer server.Close()

	rev, err := catalogSiteRevisionUsing(context.Background(), server.Client(), server.URL, "sample")
	if err != nil || rev != "sha256:abc123" {
		t.Fatalf("rev = %q, err = %v", rev, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected only index fetch, got %d requests", hits.Load())
	}
}

func TestSkillUpgradePrepareReadAndApply(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()

	sha1 := strings.Repeat("1", 40)
	sha2 := strings.Repeat("2", 40)
	v2Zip := catalogTestZip(t, map[string]string{
		"repo-main/skills/example/SKILL.md":              "---\nname: example\ndescription: v2 desc\n---\nnew instructions",
		"repo-main/skills/example/references/new.md":     "new guide",
		"repo-main/skills/example/references/guide.md":   "updated guide",
		"repo-main/LICENSE":                              "MIT",
	})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/owner/repo":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"default_branch":"main"}`)), Header: make(http.Header)}, nil
			case "/repos/owner/repo/git/ref/heads/main":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"object":{"type":"commit","sha":"` + sha2 + `"}}`)), Header: make(http.Header)}, nil
			default:
				if body, ok := catalogTestGitHubTree(t, v2Zip, req); ok {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
		})}
	}

	root := t.TempDir()
	service := setupInstalledSkillService(t, root, map[string]struct {
		source   string
		revision string
		files    map[string]string
	}{
		"example": {
			source:   "owner/repo",
			revision: sha1,
			files: map[string]string{
				"SKILL.md":               "---\nname: example\ndescription: v1 desc\n---\nold instructions",
				"references/guide.md":    "old guide",
				"references/obsolete.md": "drop me",
			},
		},
	})
	if _, err := service.SetAISkillEnabled("example", false); err != nil {
		t.Fatal(err)
	}

	preview, err := service.AIPrepareSkillUpgrade("up-1", "example", root)
	if err != nil {
		t.Fatal(err)
	}
	if preview.UpToDate || preview.Token == "" || preview.CurrentRevision != sha1 || preview.Revision != sha2 {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	if preview.LocalChange != "unchanged" {
		t.Fatalf("localChange = %q, want unchanged", preview.LocalChange)
	}
	if !slices.Equal(preview.AddedFiles, []string{"LICENSE", "references/new.md"}) {
		t.Fatalf("addedFiles = %v", preview.AddedFiles)
	}
	if !slices.Equal(preview.ChangedFiles, []string{"SKILL.md", "references/guide.md"}) {
		t.Fatalf("changedFiles = %v", preview.ChangedFiles)
	}
	if !slices.Equal(preview.RemovedFiles, []string{"references/obsolete.md"}) {
		t.Fatalf("removedFiles = %v", preview.RemovedFiles)
	}

	fileBody, err := service.AISkillUpgradeReadFile(preview.Token, "references/new.md")
	if err != nil || fileBody != "new guide" {
		t.Fatalf("read staged file = %q, %v", fileBody, err)
	}

	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	trashed := filepath.Join(t.TempDir(), "backup")
	cfg, err := service.applySkillUpgrade(preview.Token, func(gotRoot, backupName string, rootInfo, backupInfo os.FileInfo) error {
		if gotRoot != canonical || !strings.HasPrefix(backupName, ".pkp-skill-") {
			t.Fatalf("unexpected trash target: %q %q", gotRoot, backupName)
		}
		return os.Rename(filepath.Join(gotRoot, backupName), trashed)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Skills) != 1 || cfg.Skills[0].Enabled || cfg.Skills[0].Revision != sha2 || cfg.Skills[0].Change != "unchanged" {
		t.Fatalf("upgraded config = %+v", cfg.Skills)
	}
	if _, err := os.Stat(filepath.Join(root, "example", "references", "obsolete.md")); !os.IsNotExist(err) {
		t.Fatalf("obsolete file still present: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "example", "references", "new.md")); err != nil || string(got) != "new guide" {
		t.Fatalf("new file = %q, %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(trashed, "references", "obsolete.md")); err != nil || string(got) != "drop me" {
		t.Fatalf("trashed backup missing old file: %q, %v", got, err)
	}
	if _, err := service.applySkillUpgrade(preview.Token, func(string, string, os.FileInfo, os.FileInfo) error { return nil }); err == nil {
		t.Fatal("reused upgrade token")
	}
}

func TestSkillUpgradeMonorepoFilesUnchangedSyncsRevision(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()

	sha1 := strings.Repeat("1", 40)
	sha2 := strings.Repeat("2", 40)
	sameZip := catalogTestZip(t, map[string]string{
		"repo-main/skills/example/SKILL.md": "---\nname: example\ndescription: v1 desc\n---\nsame body",
	})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/owner/repo":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"default_branch":"main"}`)), Header: make(http.Header)}, nil
			case "/repos/owner/repo/git/ref/heads/main":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"object":{"type":"commit","sha":"` + sha2 + `"}}`)), Header: make(http.Header)}, nil
			default:
				if body, ok := catalogTestGitHubTree(t, sameZip, req); ok {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
		})}
	}

	root := t.TempDir()
	service := setupInstalledSkillService(t, root, map[string]struct {
		source   string
		revision string
		files    map[string]string
	}{
		"example": {
			source:   "owner/repo",
			revision: sha1,
			files:    map[string]string{"SKILL.md": "---\nname: example\ndescription: v1 desc\n---\nsame body"},
		},
	})

	preview, err := service.AIPrepareSkillUpgrade("up-sync", "example", root)
	if err != nil {
		t.Fatal(err)
	}
	if !preview.UpToDate || !preview.FilesUnchanged || preview.Token != "" {
		t.Fatalf("expected upToDate & filesUnchanged without token, got %+v", preview)
	}
	settings, err := service.skillsSettingsLocked()
	if err != nil {
		t.Fatal(err)
	}
	if got := settings.Installs[filepath.Join(filepath.Clean(root), "example")].Revision; got != sha2 {
		t.Fatalf("expected synced revision %q, got %q", sha2, got)
	}
}

func TestSkillUpgradeGuardsAndTrashFailure(t *testing.T) {
	old := catalogClient
	defer func() { catalogClient = old }()

	sha1 := strings.Repeat("1", 40)
	sha2 := strings.Repeat("2", 40)
	v2Zip := catalogTestZip(t, map[string]string{
		"repo-main/skills/example/SKILL.md": "---\nname: example\ndescription: v2 desc\n---\nv2",
	})
	catalogClient = func() *http.Client {
		return &http.Client{Transport: catalogRoundTripper(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/repos/owner/repo":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"default_branch":"main"}`)), Header: make(http.Header)}, nil
			case "/repos/owner/repo/git/ref/heads/main":
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"object":{"type":"commit","sha":"` + sha2 + `"}}`)), Header: make(http.Header)}, nil
			default:
				if body, ok := catalogTestGitHubTree(t, v2Zip, req); ok {
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}, nil
				}
				return &http.Response{StatusCode: 404, Body: io.NopCloser(strings.NewReader("not found")), Header: make(http.Header)}, nil
			}
		})}
	}

	root := t.TempDir()
	target := filepath.Join(t.TempDir(), "linked-skill")
	writeSkillTestFile(t, target, "SKILL.md", "---\nname: linked\ndescription: link\n---\nbody")
	service := setupInstalledSkillService(t, root, map[string]struct {
		source   string
		revision string
		files    map[string]string
	}{
		"example": {source: "owner/repo", revision: sha1, files: map[string]string{"SKILL.md": "---\nname: example\ndescription: v1 desc\n---\nv1"}},
		"manual":  {source: "", revision: "", files: map[string]string{"SKILL.md": "---\nname: manual\ndescription: m\n---\nlocal"}},
	})
	if err := os.Symlink(target, filepath.Join(root, "linked")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}

	if _, err := service.AIPrepareSkillUpgrade("g1", "manual", root); err == nil {
		t.Fatal("expected error for manual skill")
	}
	if _, err := service.AIPrepareSkillUpgrade("g2", "linked", root); err == nil {
		t.Fatal("expected error for symlink skill")
	}

	// Reject local modification made AFTER preview.
	p1, err := service.AIPrepareSkillUpgrade("g3", "example", root)
	if err != nil {
		t.Fatal(err)
	}
	writeSkillTestFile(t, filepath.Join(root, "example"), "SKILL.md", "---\nname: example\ndescription: v1 desc\n---\ntampered")
	if _, err := service.applySkillUpgrade(p1.Token, func(string, string, os.FileInfo, os.FileInfo) error { return nil }); err == nil {
		t.Fatal("expected rejection after post-preview edit")
	}

	// Preserve backup on disk and return error when LocalChange == "changed" and trashMove fails.
	p2, err := service.AIPrepareSkillUpgrade("g4", "example", root)
	if err != nil {
		t.Fatal(err)
	}
	if p2.LocalChange != "changed" {
		t.Fatalf("expected LocalChange=changed, got %q", p2.LocalChange)
	}
	_, err = service.applySkillUpgrade(p2.Token, func(string, string, os.FileInfo, os.FileInfo) error {
		return errors.New("trash disabled")
	})
	if err == nil || !strings.Contains(err.Error(), ".pkp-skill-") {
		t.Fatalf("expected backup path error when trash fails on locally modified skill, got %v", err)
	}
	// Inspected skills list should ignore the leftover .pkp-skill-* backup directory.
	inspected, err := service.AIInspectSkills()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range inspected.Skills {
		if strings.HasPrefix(s.Name, ".pkp-skill-") {
			t.Fatalf("backup directory leaked into skill list: %+v", inspected.Skills)
		}
	}
}
