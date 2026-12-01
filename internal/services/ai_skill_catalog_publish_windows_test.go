package services

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
)

func TestCatalogPublishOneUTF16UnitNoOverwrite(t *testing.T) {
	for _, name := range []string{"x", "é"} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir, err := os.Open(root)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()

			for _, source := range []string{"first", "second"} {
				path := filepath.Join(root, source)
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(path, "content"), []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}

			if err := catalogPublish(dir, "first", name); err != nil {
				t.Fatal(err)
			}
			if err := catalogPublish(dir, "second", name); err == nil {
				t.Fatal("published over existing destination")
			}
			for path, want := range map[string]string{name: "first", "second": "second"} {
				got, err := os.ReadFile(filepath.Join(root, path, "content"))
				if err != nil || string(got) != want {
					t.Fatalf("%s content = %q, %v; want %q", path, got, err, want)
				}
			}
		})
	}
}

func TestCatalogPreviewRejectsWindowsReservedNames(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	d := &DriveService{}
	for _, name := range []string{"con", "prn", "aux", "nul", "com1", "lpt9"} {
		if !validAISkillName(name) || filepath.IsLocal(name) {
			t.Fatalf("invalid test case %q", name)
		}
		_, err := d.AISkillCatalogPreview("preview", "owner/repo", name, "github")
		if err == nil || err.Error() != "invalid skill source or name" {
			t.Errorf("reserved name %q: %v", name, err)
		}
	}
}

func TestCatalogPreviewRejectsReplacedWindowsRoot(t *testing.T) {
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
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		})}
	}
	config := t.TempDir()
	root := filepath.Join(config, "skills")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	d := &DriveService{configDir: config}
	if err := d.setSkillsPathLocked(root); err != nil {
		t.Fatal(err)
	}
	preview, err := d.AISkillCatalogPreview("preview-root", "owner/repo", "sample", "github")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.AISkillCatalogInstall(preview.Token); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("replaced root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "sample")); !os.IsNotExist(err) {
		t.Fatalf("installed into replaced root: %v", err)
	}
}
