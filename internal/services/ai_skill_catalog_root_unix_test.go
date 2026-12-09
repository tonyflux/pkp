//go:build darwin || linux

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
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/unix"
)

func TestCatalogPreviewRejectsFIFORoot(t *testing.T) {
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
	if err := unix.Mkfifo(root, 0600); err != nil {
		t.Fatal(err)
	}
	d := &DriveService{configDir: config}
	if err := d.saveSkillsSettingsLocked(skillsSettings{Path: root}); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := d.AISkillCatalogPreview("fifo-preview", "owner/repo", "sample", "github")
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "skills directory") {
			t.Fatalf("preview FIFO root: %v", err)
		}
	case <-time.After(2 * time.Second):
		keeper, err := unix.Open(root, unix.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatalf("unblock FIFO: %v", err)
		}
		defer unix.Close(keeper)
		select {
		case <-result:
		case <-time.After(2 * time.Second):
			t.Fatal("preview did not unblock")
		}
		t.Fatal("preview blocked opening FIFO root")
	}
	if _, err := d.SetAISkillsPath(t.TempDir()); err != nil {
		t.Fatalf("settings lock remained held: %v", err)
	}
}
func TestAISkillsRejectReplacedFIFORoot(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop skills")
	}
	config := t.TempDir()
	root := filepath.Join(config, "skills")
	writeSkillTestFile(t, root, "sample/SKILL.md", "---\nname: sample\ndescription: test\n---\ncontent")
	d := &DriveService{configDir: config}
	if _, err := d.SetAISkillsPath(root); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(root, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		if _, err := d.AIReadSkill("sample", ""); err == nil {
			done <- fmt.Errorf("read accepted FIFO root")
			return
		}
		if _, err := d.AISkillsSettings(); err == nil {
			done <- fmt.Errorf("discovery accepted FIFO root")
			return
		}
		_, err := d.SetAISkillsPath(t.TempDir())
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		keeper, err := unix.Open(root, unix.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatalf("unblock FIFO: %v", err)
		}
		defer unix.Close(keeper)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("skill operation did not unblock")
		}
		t.Fatal("skill operation blocked on replaced FIFO root")
	}
}

func TestCatalogInstallRejectsFIFOAfterPreview(t *testing.T) {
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
	preview, err := d.AISkillCatalogPreview("fifo-install", "owner/repo", "sample", "github")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(root, root+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(root, 0600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := d.AISkillCatalogInstall(preview.Token)
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "changed") {
			t.Fatalf("install FIFO root: %v", err)
		}
	case <-time.After(2 * time.Second):
		keeper, err := unix.Open(root, unix.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatalf("unblock FIFO: %v", err)
		}
		defer unix.Close(keeper)
		select {
		case <-result:
		case <-time.After(2 * time.Second):
			t.Fatal("install did not unblock")
		}
		t.Fatal("install blocked opening FIFO root")
	}
	if _, err := d.SetAISkillsPath(t.TempDir()); err != nil {
		t.Fatalf("settings lock remained held: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root+"-old", "sample")); !os.IsNotExist(err) {
		t.Fatalf("installed into old root: %v", err)
	}
}

func TestCatalogDiscoveryUsesOpenedRoot(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "skills")
	if err := os.MkdirAll(filepath.Join(path, "sample"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "sample", "SKILL.md"), []byte("---\nname: sample\ndescription: test\n---\n"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := catalogOpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Rename(path, path+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(path, 0600); err != nil {
		t.Fatal(err)
	}
	config, err := discoverAISkillsInRoot(skillsSettings{Path: path}, root)
	if err != nil || len(config.Skills) != 1 || config.Skills[0].Name != "sample" {
		t.Fatalf("opened root discovery: %+v, %v", config, err)
	}
}

func TestCatalogInstallWithFIFOSkillSymlink(t *testing.T) {
	if application.System.IsServer() {
		t.Skip("desktop catalog")
	}
	configDir := t.TempDir()
	root := filepath.Join(configDir, "skills")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	d := &DriveService{configDir: configDir}
	if err := d.setSkillsPathLocked(root); err != nil {
		t.Fatal(err)
	}
	pipe := filepath.Join(root, "pipe")
	if err := unix.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("pipe", filepath.Join(root, "broken")); err != nil {
		t.Fatal(err)
	}
	target := ".pkp-skill-" + strings.Repeat("a", 64)
	if err := os.Mkdir(filepath.Join(root, target), 0700); err != nil {
		t.Fatal(err)
	}
	linked := "---\nname: linked\ndescription: valid\n---\nlinked content"
	if err := os.WriteFile(filepath.Join(root, target, "SKILL.md"), []byte(linked), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(root, "linked")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("b", 64)
	stage := &catalogStage{owner: d, expires: time.Now().Add(time.Minute), root: root, configured: root, identity: info,
		files: map[string][]byte{"SKILL.md": []byte("---\nname: sample\ndescription: test\n---\ncontent")}, preview: AISkillCatalogPreview{Name: "sample"}}
	catalogStages.Lock()
	catalogStages.entries[token] = stage
	catalogStages.Unlock()
	defer func() { catalogStages.Lock(); delete(catalogStages.entries, token); catalogStages.Unlock() }()

	done := make(chan error, 1)
	go func() {
		settings, err := d.AISkillsSettings()
		if err != nil || len(settings.Problems) != 1 || settings.Problems[0] != "broken" {
			done <- fmt.Errorf("discovery: %+v, %v", settings, err)
			return
		}
		if text, err := d.AIReadSkill("linked", ""); err != nil || text != linked {
			done <- fmt.Errorf("internal directory symlink: %q, %v", text, err)
			return
		}
		if _, err := d.AIReadSkill("broken", ""); err == nil {
			done <- fmt.Errorf("read FIFO symlink as a skill")
			return
		}
		settings, err = d.AISkillCatalogInstall(token)
		if err != nil || len(settings.Problems) != 1 || settings.Problems[0] != "broken" {
			done <- fmt.Errorf("installation: %+v, %v", settings, err)
			return
		}
		if _, err := os.Stat(filepath.Join(root, "sample", "SKILL.md")); err != nil {
			done <- fmt.Errorf("installed skill: %w", err)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		keeper, err := unix.Open(pipe, unix.O_RDWR|unix.O_NONBLOCK, 0)
		if err != nil {
			t.Fatalf("unblock FIFO: %v", err)
		}
		defer unix.Close(keeper)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("skill operation did not unblock")
		}
		t.Fatal("skill operation blocked on FIFO symlink")
	}
}
