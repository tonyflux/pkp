package services

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/netproxy"
	"github.com/wailsapp/wails/v3/pkg/application"
	"gopkg.in/yaml.v3"
)

const catalogBodyLimit = 1024 * 1024
const catalogArchiveLimit = 32 * 1024 * 1024
const catalogFileLimit = 1000
const catalogSchema = "https://schemas.agentskills.io/discovery/0.2.0/schema.json"

type AISkillCatalogEntry struct {
	Source   string `json:"source"`
	Name     string `json:"name"`
	Installs int    `json:"installs"`
	Origin   string `json:"origin"`
}
type AISkillCatalogPreview struct {
	Token           string   `json:"token"`
	Source          string   `json:"source"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	Instructions    string   `json:"instructions"`
	Files           []string `json:"files"`
	License         string   `json:"license"`
	SourceURL       string   `json:"sourceURL"`
	Revision        string   `json:"revision"`
	TargetPath      string   `json:"targetPath"`
	TargetStatus    string   `json:"targetStatus"`
	TargetSkillName string   `json:"targetSkillName"`
}
type catalogStage struct {
	owner      *DriveService
	expires    time.Time
	root       string
	configured string
	identity   os.FileInfo
	files      map[string][]byte
	preview    AISkillCatalogPreview
}

var catalogStages = struct {
	sync.Mutex
	entries map[string]*catalogStage
}{entries: make(map[string]*catalogStage)}
var catalogRepo = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,98}[A-Za-z0-9_])?/[A-Za-z0-9_.-]{1,100}$`)
var catalogSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func catalogOrigin(source string) string {
	if catalogRepo.MatchString(source) {
		parts := strings.Split(source, "/")
		repo := parts[1]
		if repo != "." && repo != ".." && !strings.EqualFold(repo, ".git") {
			return "github"
		}
	}
	if len(source) > 253 || source != strings.ToLower(source) || net.ParseIP(source) != nil {
		return ""
	}
	parts := strings.Split(source, ".")
	if len(parts) < 2 || len(parts[len(parts)-1]) < 2 {
		return ""
	}
	for _, part := range parts {
		if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return ""
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ""
			}
		}
	}
	return "site"
}

var catalogClient = func() *http.Client {
	c := *netproxy.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return errors.New("catalog redirects are not allowed") }
	return &c
}

func catalogFetch(ctx context.Context, client *http.Client, address string, limit int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json, application/octet-stream, */*")
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode, fmt.Errorf("catalog request failed: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if int64(len(data)) > limit {
		return nil, resp.StatusCode, errors.New("catalog response exceeds size limit")
	}
	return data, resp.StatusCode, nil
}
func (d *DriveService) AISkillCatalogSearch(id, query string) ([]AISkillCatalogEntry, error) {
	if application.System.IsServer() {
		return nil, errors.New("local skills are unavailable in server mode")
	}
	query = strings.TrimSpace(query)
	if utf8.RuneCountInString(query) < 2 || len(query) > 512 {
		return nil, errors.New("search must contain at least two characters")
	}
	ctx, done, err := d.startAICall(id)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	data, _, err := catalogFetch(ctx, catalogClient(), "https://www.skills.sh/api/search?q="+url.QueryEscape(query), catalogBodyLimit)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errAICancelled
		}
		return nil, err
	}
	var result struct {
		Skills *[]struct {
			Source   string `json:"source"`
			SkillID  string `json:"skillId"`
			Installs int    `json:"installs"`
		} `json:"skills"`
	}
	if err := json.Unmarshal(data, &result); err != nil || result.Skills == nil {
		return nil, errors.New("invalid catalog response")
	}
	entries := make([]AISkillCatalogEntry, 0, 25)
	for _, s := range *result.Skills {
		origin := catalogOrigin(s.Source)
		if origin == "" || !validAISkillName(s.SkillID) || s.Installs < 0 {
			continue
		}
		entries = append(entries, AISkillCatalogEntry{s.Source, s.SkillID, s.Installs, origin})
		if len(entries) == 25 {
			break
		}
	}
	return entries, nil
}

func catalogParseSource(input string) (source, name, origin string, err error) {
	bad := errors.New("invalid skill source")
	if input == "" || input != strings.TrimSpace(input) {
		return "", "", "", bad
	}
	if strings.Contains(input, "://") {
		u, e := url.Parse(input)
		if e != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Host, u.Hostname()) || u.Port() != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || u.RawPath != "" || strings.Contains(input, "#") {
			return "", "", "", bad
		}
		parts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(u.Path, "/"), "/"), "/")
		switch strings.ToLower(u.Hostname()) {
		case "github.com":
			if len(parts) != 2 {
				return "", "", "", bad
			}
			source = parts[0] + "/" + strings.TrimSuffix(parts[1], ".git")
		case "skills.sh", "www.skills.sh":
			if len(parts) != 3 || !validAISkillName(parts[2]) {
				return "", "", "", bad
			}
			name = parts[2]
			if parts[0] == "site" {
				source = strings.ToLower(parts[1])
				if catalogOrigin(source) != "site" || strings.HasSuffix(source, ".local") || strings.HasSuffix(source, ".localhost") || strings.HasSuffix(source, ".internal") {
					return "", "", "", bad
				}
			} else {
				source = parts[0] + "/" + parts[1]
			}
		default:
			return "", "", "", bad
		}
	} else {
		parts := strings.Split(input, "@")
		if len(parts) > 2 {
			return "", "", "", bad
		}
		source = parts[0]
		if len(parts) == 2 {
			name = parts[1]
			if !validAISkillName(name) {
				return "", "", "", bad
			}
		}
	}
	origin = catalogOrigin(source)
	if origin == "" || (origin == "site" && name == "") || (!strings.Contains(input, "://") && origin != "github") {
		return "", "", "", bad
	}
	return source, name, origin, nil
}

func (d *DriveService) AISkillCatalogSource(id, input string) ([]AISkillCatalogEntry, error) {
	if application.System.IsServer() {
		return nil, errors.New("local skills are unavailable in server mode")
	}
	source, name, origin, err := catalogParseSource(input)
	if err != nil {
		return nil, err
	}
	ctx, done, err := d.startAICall(id)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if name != "" {
		return []AISkillCatalogEntry{{Source: source, Name: name, Origin: origin}}, nil
	}
	paths, _, _, _, err := catalogGitHub(ctx, source, "")
	if err == nil {
		files := make([]catalogArchiveFile, 0, len(paths))
		for name, data := range paths {
			files = append(files, catalogArchiveFile{name: name, data: data})
		}
		var entries []AISkillCatalogEntry
		entries, err = catalogDiscover(ctx, files, source)
		if ctx.Err() != nil {
			return nil, errAICancelled
		}
		return entries, err
	}
	if ctx.Err() != nil {
		return nil, errAICancelled
	}
	return nil, err
}

func catalogDiscover(ctx context.Context, files []catalogArchiveFile, source string) ([]AISkillCatalogEntry, error) {
	type candidate struct{ root, name string }
	var candidates []candidate
	counts := make(map[string]int)
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if path.Base(f.name) != "SKILL.md" || !f.mode.IsRegular() || len(f.data) > aiSkillFileLimit {
			continue
		}
		skill, err := parseAISkill(f.data, "")
		if err == nil {
			candidates = append(candidates, candidate{path.Dir(f.name), skill.Name})
			counts[skill.Name]++
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].root == "." || candidates[j].root == "." {
			return candidates[i].root == "." && candidates[j].root != "."
		}
		return candidates[i].root+"/" < candidates[j].root+"/"
	})
	var entries []AISkillCatalogEntry
	root := ""
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if root == "." || (root != "" && strings.HasPrefix(c.root, root+"/")) {
			continue
		}
		if counts[c.name] > 1 {
			return nil, errors.New("multiple matching skills")
		}
		root = c.root
		entries = append(entries, AISkillCatalogEntry{Source: source, Name: c.name, Origin: "github"})
	}
	if len(entries) == 0 {
		return nil, errors.New("no valid skills found in source")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, ctx.Err()
}

func catalogSafePath(p string) bool {
	if p == "" || len(p) > 1024 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\:\x00") || strings.HasPrefix(p, "/") || path.Clean(p) != p {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." || part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

type catalogArchiveFile struct {
	name string
	mode os.FileMode
	data []byte
}

func catalogZip(data []byte) ([]catalogArchiveFile, error) {
	if err := catalogZipPreflight(data); err != nil {
		return nil, err
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	if len(z.File) > catalogFileLimit {
		return nil, errors.New("archive contains too many files")
	}
	files := make([]catalogArchiveFile, 0, len(z.File))
	seen := map[string]bool{}
	total := int64(0)
	for _, f := range z.File {
		n := strings.TrimSuffix(f.Name, "/")
		if !catalogSafePath(n) || seen[strings.ToLower(n)] {
			return nil, errors.New("unsafe or duplicate archive path")
		}
		seen[strings.ToLower(n)] = true
		mode := f.Mode()
		entry := catalogArchiveFile{name: n, mode: mode}
		if mode.IsRegular() {
			if f.UncompressedSize64 > catalogArchiveLimit || int64(f.UncompressedSize64) > catalogArchiveLimit-total {
				return nil, errors.New("archive exceeds size limit")
			}
			total += int64(f.UncompressedSize64)
			r, e := f.Open()
			if e != nil {
				return nil, e
			}
			entry.data, e = io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
			r.Close()
			if e != nil || uint64(len(entry.data)) != f.UncompressedSize64 {
				return nil, errors.New("invalid archive file")
			}
		}
		files = append(files, entry)
	}
	return files, nil
}

type catalogContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r catalogContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

func catalogTar(ctx context.Context, data []byte) ([]catalogArchiveFile, error) {
	gz, err := gzip.NewReader(catalogContextReader{ctx, bytes.NewReader(data)})
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: catalogContextReader{ctx, gz}, N: catalogArchiveLimit + 1}
	tr := tar.NewReader(limited)
	files := []catalogArchiveFile{}
	seen := map[string]bool{}
	var total int64
	count := 0
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		count++
		if count > catalogFileLimit {
			return nil, errors.New("archive contains too many files")
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		n := h.Name
		if n == "" || strings.HasPrefix(n, "/") {
			return nil, errors.New("unsafe or duplicate archive path")
		}
		for strings.HasPrefix(n, "./") {
			n = strings.TrimPrefix(n, "./")
		}
		n = strings.TrimSuffix(n, "/")
		if n == "" || n == "." {
			if h.Typeflag != tar.TypeDir || seen["."] {
				return nil, errors.New("unsafe or duplicate archive path")
			}
			seen["."] = true
			continue
		}
		if !catalogSafePath(n) || seen[strings.ToLower(n)] {
			return nil, errors.New("unsafe or duplicate archive path")
		}
		seen[strings.ToLower(n)] = true
		f := catalogArchiveFile{name: n}
		switch h.Typeflag {
		case tar.TypeDir:
			f.mode = os.ModeDir
		case tar.TypeReg, tar.TypeRegA:
			if h.Size < 0 || h.Size > catalogArchiveLimit-total {
				return nil, errors.New("archive exceeds size limit")
			}
			total += h.Size
			f.data, e = io.ReadAll(io.LimitReader(tr, catalogArchiveLimit+1))
			if e != nil {
				return nil, e
			}
		default:
			f.mode = os.ModeSymlink
		}
		files = append(files, f)
		if limited.N == 0 {
			return nil, errors.New("archive exceeds decoded size limit")
		}
	}
	if _, err := io.Copy(io.Discard, limited); err != nil {
		return nil, err
	}
	if limited.N == 0 {
		return nil, errors.New("archive exceeds decoded size limit")
	}
	return files, nil
}
func catalogSelect(files []catalogArchiveFile, name string, github bool) (map[string][]byte, string, error) {
	selected := ""
	found := false
	for _, f := range files {
		if path.Base(f.name) != "SKILL.md" || !f.mode.IsRegular() || len(f.data) > aiSkillFileLimit {
			continue
		}
		if _, err := parseAISkill(f.data, name); err == nil {
			if found {
				return nil, "", errors.New("multiple matching skills")
			}
			selected = path.Dir(f.name)
			found = true
		}
	}
	if !found {
		return nil, "", errors.New("skill not found in source")
	}
	if !github && selected != "." {
		return nil, "", errors.New("site archive must contain SKILL.md at root")
	}
	prefix := ""
	if selected != "." {
		prefix = selected + "/"
	}
	out := map[string][]byte{}
	for _, f := range files {
		if !strings.HasPrefix(f.name, prefix) || f.name == selected {
			continue
		}
		rel := strings.TrimPrefix(f.name, prefix)
		if f.mode.IsDir() {
			continue
		}
		if !f.mode.IsRegular() {
			return nil, "", errors.New("skill contains a link or special file")
		}
		out[rel] = f.data
	}
	license := ""
	dirs := []string{selected}
	if github {
		for p := selected; p != "."; {
			p = path.Dir(p)
			dirs = append(dirs, p)
		}
	}
	for _, dir := range dirs {
		for _, f := range files {
			if path.Dir(f.name) == dir && strings.HasPrefix(strings.ToUpper(path.Base(f.name)), "LICENSE") && f.mode.IsRegular() && utf8.Valid(f.data) && len(f.data) <= catalogBodyLimit {
				license = string(f.data)
				if github && dir != selected {
					base := path.Base(f.name)
					for suffix := 0; ; suffix++ {
						candidate := base
						if suffix == 1 {
							candidate = "LICENSE.inherited"
						} else if suffix > 1 {
							candidate = fmt.Sprintf("LICENSE.inherited-%d", suffix)
						}
						collision := false
						for existing := range out {
							root, _, _ := strings.Cut(existing, "/")
							if strings.EqualFold(root, candidate) {
								collision = true
								break
							}
						}
						if !collision {
							out[candidate] = f.data
							break
						}
					}
				}
				break
			}
		}
		if license != "" {
			break
		}
	}
	if license == "" {
		var meta struct {
			License string `yaml:"license"`
		}
		b := bytes.ReplaceAll(out["SKILL.md"], []byte("\r\n"), []byte("\n"))
		if end := bytes.Index(b[4:], []byte("\n---\n")); end >= 0 {
			_ = yaml.Unmarshal(b[4:4+end], &meta)
			license = meta.License
		} else if bytes.HasSuffix(b, []byte("\n---")) {
			_ = yaml.Unmarshal(b[4:len(b)-len("\n---")], &meta)
			license = meta.License
		}
	}
	return out, license, nil
}
func catalogGitHubRevision(ctx context.Context, client *http.Client, source string) (string, error) {
	api := "https://api.github.com/repos/" + source
	data, _, err := catalogFetch(ctx, client, api, catalogBodyLimit)
	if err != nil {
		return "", err
	}
	var repo struct {
		DefaultBranch string `json:"default_branch"`
	}
	if json.Unmarshal(data, &repo) != nil || repo.DefaultBranch == "" || len(repo.DefaultBranch) > 256 {
		return "", errors.New("invalid GitHub repository metadata")
	}
	branch := strings.Split(repo.DefaultBranch, "/")
	for i, part := range branch {
		branch[i] = url.PathEscape(part)
	}
	data, _, err = catalogFetch(ctx, client, api+"/git/ref/heads/"+strings.Join(branch, "/"), catalogBodyLimit)
	if err != nil {
		return "", err
	}
	var ref struct {
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if json.Unmarshal(data, &ref) != nil || ref.Object.Type != "commit" || !catalogSHA.MatchString(ref.Object.SHA) {
		return "", errors.New("invalid GitHub revision")
	}
	return ref.Object.SHA, nil
}

type catalogTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

func catalogGitHub(ctx context.Context, source, name string) (map[string][]byte, string, string, string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	client := catalogClient()
	revision, err := catalogGitHubRevision(ctx, client, source)
	if err != nil {
		return nil, "", "", "", err
	}
	api := "https://api.github.com/repos/" + source
	type treeResponse struct {
		Tree      []catalogTreeEntry `json:"tree"`
		Truncated bool               `json:"truncated"`
	}
	requests := 0
	var networkBytes int64
	var budgetMu sync.Mutex
	fetch := func(address string, limit int64) ([]byte, error) {
		budgetMu.Lock()
		requests++
		if requests > 2048 {
			budgetMu.Unlock()
			return nil, errors.New("GitHub lookup exceeds request limit")
		}
		budgetMu.Unlock()
		data, _, e := catalogFetch(ctx, client, address, limit)
		budgetMu.Lock()
		networkBytes += int64(len(data))
		over := networkBytes > 64*1024*1024
		budgetMu.Unlock()
		if over {
			return nil, errors.New("GitHub lookup exceeds network limit")
		}
		return data, e
	}
	readTree := func(sha string, recursive bool) (treeResponse, error) {
		address := api + "/git/trees/" + sha
		if recursive {
			address += "?recursive=1"
		}
		data, e := fetch(address, catalogArchiveLimit)
		if e != nil {
			return treeResponse{}, e
		}
		var tree treeResponse
		if json.Unmarshal(data, &tree) != nil || tree.Tree == nil {
			return treeResponse{}, errors.New("invalid GitHub tree response")
		}
		return tree, nil
	}
	tree, err := readTree(revision, true)
	if err != nil {
		return nil, "", "", "", err
	}
	entries := tree.Tree
	if tree.Truncated {
		entries = nil
		type pendingTree struct {
			sha, prefix string
			depth       int
		}
		pending := []pendingTree{{revision, "", 0}}
		for len(pending) > 0 {
			p := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			t, e := readTree(p.sha, false)
			if e != nil {
				return nil, "", "", "", e
			}
			if t.Truncated {
				return nil, "", "", "", errors.New("GitHub tree response truncated")
			}
			for _, item := range t.Tree {
				if strings.Contains(item.Path, "/") || item.Path == "" || item.Path == "." || item.Path == ".." || !utf8.ValidString(item.Path) || !catalogSHA.MatchString(item.SHA) {
					return nil, "", "", "", errors.New("invalid GitHub tree entry")
				}
				item.Path = p.prefix + item.Path
				entries = append(entries, item)
				if len(entries) > 100000 {
					return nil, "", "", "", errors.New("GitHub tree exceeds item limit")
				}
				if item.Type == "tree" {
					if p.depth >= 32 {
						return nil, "", "", "", errors.New("GitHub tree exceeds depth limit")
					}
					pending = append(pending, pendingTree{item.SHA, item.Path + "/", p.depth + 1})
				}
			}
		}
	}
	if len(entries) > 100000 {
		return nil, "", "", "", errors.New("GitHub tree exceeds item limit")
	}
	for _, e := range entries {
		if e.Path == "" || strings.HasPrefix(e.Path, "/") || path.Clean(e.Path) != e.Path || strings.Count(e.Path, "/") > 32 || !utf8.ValidString(e.Path) || !catalogSHA.MatchString(e.SHA) || e.Size < 0 {
			return nil, "", "", "", errors.New("invalid GitHub tree entry")
		}
	}
	readBlob := func(e catalogTreeEntry, limit int64) ([]byte, error) {
		if e.Size > limit {
			return nil, errors.New("GitHub file exceeds size limit")
		}
		data, err := fetch("https://raw.githubusercontent.com/"+source+"/"+revision+"/"+strings.ReplaceAll(url.PathEscape(e.Path), "%2F", "/"), limit)
		if err == nil && int64(len(data)) != e.Size {
			return nil, errors.New("invalid GitHub file size")
		}
		return data, err
	}
	selected := ""
	found := false
	var skillData []byte
	candidates := map[string][]byte{}
	type candidateResult struct {
		entry catalogTreeEntry
		data  []byte
		err   error
	}
	var results []candidateResult
	for _, e := range entries {
		if catalogSafePath(e.Path) && path.Base(e.Path) == "SKILL.md" && e.Type == "blob" && (e.Mode == "100644" || e.Mode == "100755") && e.Size <= aiSkillFileLimit {
			results = append(results, candidateResult{entry: e})
		}
	}
	// shortcut: named previews prefer matching directories and scan at most 128 fallback metadata files; use path-specific links if the catalog API supports them.
	var fallback []candidateResult
	if name != "" {
		var exact []candidateResult
		for _, result := range results {
			if path.Base(path.Dir(result.entry.Path)) == name {
				exact = append(exact, result)
			} else {
				fallback = append(fallback, result)
			}
		}
		if len(exact) > 0 {
			results = exact
			if len(results) > 128 {
				return nil, "", "", "", errors.New("too many matching skill directories")
			}
		} else {
			fallback = nil
			if len(results) > 128 {
				return nil, "", "", "", errors.New("too many skill candidates without a matching directory")
			}
		}
	}
	for {
		jobs := make(chan int)
		var workers sync.WaitGroup
		var firstErr error
		var errorMu sync.Mutex
		for range 8 {
			workers.Add(1)
			go func() {
				defer workers.Done()
				for i := range jobs {
					results[i].data, results[i].err = readBlob(results[i].entry, aiSkillFileLimit)
					if results[i].err != nil {
						errorMu.Lock()
						if firstErr == nil {
							firstErr = results[i].err
							cancel()
						}
						errorMu.Unlock()
						return
					}
				}
			}()
		}
	dispatch:
		for i := range results {
			select {
			case jobs <- i:
			case <-ctx.Done():
				break dispatch
			}
		}
		close(jobs)
		workers.Wait()
		if firstErr != nil {
			return nil, "", "", "", firstErr
		}
		if err := ctx.Err(); err != nil {
			return nil, "", "", "", err
		}
		for _, result := range results {
			if result.err != nil {
				return nil, "", "", "", result.err
			}
			e, data := result.entry, result.data
			if name == "" {
				candidates[e.Path] = data
				continue
			}
			if _, err := parseAISkill(data, name); err == nil {
				if found {
					return nil, "", "", "", errors.New("multiple matching skills")
				}
				found, selected, skillData = true, path.Dir(e.Path), data
			}
		}
		if found || name == "" || fallback == nil {
			break
		}
		if len(fallback) > 128 {
			return nil, "", "", "", errors.New("too many skill candidates without a matching directory")
		}
		results, fallback = fallback, nil
	}
	if name == "" {
		return candidates, "", "", revision, nil
	}
	if !found {
		return nil, "", "", "", errors.New("skill not found in source")
	}
	prefix := ""
	if selected != "." {
		prefix = selected + "/"
	}
	files := []catalogArchiveFile{}
	items := 0
	seen := map[string]bool{}
	var total int64
	for _, e := range entries {
		inside := strings.HasPrefix(e.Path, prefix) && e.Path != selected
		ancestorLicense := strings.HasPrefix(strings.ToUpper(path.Base(e.Path)), "LICENSE") && (selected == "." || strings.HasPrefix(selected+"/", path.Dir(e.Path)+"/") || path.Dir(e.Path) == ".")
		if !inside && !ancestorLicense {
			continue
		}
		if inside {
			rel := strings.TrimPrefix(e.Path, prefix)
			if !catalogSafePath(rel) || seen[strings.ToLower(rel)] {
				return nil, "", "", "", errors.New("unsafe or duplicate skill path")
			}
			seen[strings.ToLower(rel)] = true
		} else if !catalogSafePath(e.Path) {
			continue
		}
		if inside {
			items++
			if items > catalogFileLimit {
				return nil, "", "", "", errors.New("skill exceeds item limit")
			}
		}
		if e.Type == "tree" {
			continue
		}
		if !inside && (e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755") || e.Size > catalogBodyLimit) {
			continue
		}
		if inside && (e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755")) {
			return nil, "", "", "", errors.New("skill contains a link or special file")
		}
		if len(files) >= catalogFileLimit || e.Size > catalogArchiveLimit-total {
			return nil, "", "", "", errors.New("skill exceeds size or item limit")
		}
		data := skillData
		if e.Path != prefix+"SKILL.md" {
			data, err = readBlob(e, catalogArchiveLimit-total)
			if err != nil {
				return nil, "", "", "", err
			}
		}
		total += int64(len(data))
		files = append(files, catalogArchiveFile{name: e.Path, data: data})
	}
	out, license, err := catalogSelect(files, name, true)
	if err != nil {
		return nil, "", "", "", err
	}
	sourceURL := "https://github.com/" + source + "/tree/" + revision
	if selected != "." {
		for _, part := range strings.Split(selected, "/") {
			sourceURL += "/" + url.PathEscape(part)
		}
	}
	return out, license, sourceURL, revision, nil
}

func catalogPublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	for _, s := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4", "2001:db8::/32", "2001::/23", "2002::/16", "64:ff9b::/96", "64:ff9b:1::/48", "fec0::/10"} {
		if netip.MustParsePrefix(s).Contains(ip) {
			return false
		}
	}
	return true
}
func catalogSiteClient(host string) *http.Client {
	base := netproxy.Client().Transport.(*http.Transport).Clone()
	base.DialTLSContext = nil
	base.Proxy = func(req *http.Request) (*url.URL, error) {
		p, err := netproxy.For(req.URL)
		if err != nil {
			return nil, err
		}
		if p != nil {
			return nil, errors.New("site discovery cannot safely use a proxy")
		}
		return nil, nil
	}
	base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		h, port, err := net.SplitHostPort(address)
		if err != nil || h != host || port != "443" {
			return nil, errors.New("invalid site connection")
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", h)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("cannot resolve site")
		}
		var dialer net.Dialer
		return catalogDialAddresses(ctx, network, port, ips, dialer.DialContext)
	}
	return &http.Client{Transport: base, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("site redirects are not allowed") }}
}

func catalogDialAddresses(ctx context.Context, network, port string, ips []netip.Addr, dial func(context.Context, string, string) (net.Conn, error)) (net.Conn, error) {
	var err error
	for _, ip := range ips {
		if !catalogPublicIP(ip) {
			return nil, errors.New("site resolves to a non-public address")
		}
	}
	for i, ip := range ips {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		timeout := 5 * time.Second
		if deadline, ok := ctx.Deadline(); ok && i+1 < len(ips) {
			timeout = min(timeout, time.Until(deadline)/time.Duration(len(ips)-i))
		}
		attemptCtx, cancel := context.WithTimeout(ctx, timeout)
		conn, dialErr := dial(attemptCtx, network, net.JoinHostPort(ip.String(), port))
		err = dialErr
		cancel()
		if err == nil {
			return conn, nil
		}
	}
	if err == nil {
		err = errors.New("cannot resolve site")
	}
	return nil, err
}
func catalogSiteURL(base *url.URL, raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	u = base.ResolveReference(u)
	if u.Scheme != "https" || u.Host != base.Host || u.User != nil || u.Fragment != "" {
		return "", errors.New("site artifact must use the same HTTPS origin")
	}
	return u.String(), nil
}
type catalogSiteSkillEntry struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	URL    string   `json:"url"`
	Digest string   `json:"digest"`
	Files  []string `json:"files"`
}

type catalogSiteIndex struct {
	Schema string                  `json:"$schema"`
	Skills []catalogSiteSkillEntry `json:"skills"`
}

func catalogSiteFetchIndex(ctx context.Context, client *http.Client, root string) (catalogSiteIndex, string, error) {
	indexURL := root + "/.well-known/agent-skills/index.json"
	data, status, err := catalogFetch(ctx, client, indexURL, catalogBodyLimit)
	if status == http.StatusNotFound {
		indexURL = root + "/.well-known/skills/index.json"
		data, status, err = catalogFetch(ctx, client, indexURL, catalogBodyLimit)
	}
	if status == http.StatusNotFound {
		indexURL = root + "/skills/index.json"
		data, _, err = catalogFetch(ctx, client, indexURL, catalogBodyLimit)
	}
	if err != nil {
		return catalogSiteIndex{}, "", err
	}
	var index catalogSiteIndex
	if json.Unmarshal(data, &index) != nil || (index.Schema != "" && index.Schema != catalogSchema) || len(index.Skills) > catalogFileLimit {
		return catalogSiteIndex{}, "", errors.New("invalid or unsupported site index")
	}
	return index, indexURL, nil
}

func catalogSite(ctx context.Context, host, name string) (map[string][]byte, string, string, string, error) {
	client := catalogSiteClient(host)
	defer client.CloseIdleConnections()
	return catalogSiteUsing(ctx, client, "https://"+host, name)
}

func catalogSiteRevision(ctx context.Context, host, name string) (string, error) {
	client := catalogSiteClient(host)
	defer client.CloseIdleConnections()
	return catalogSiteRevisionUsing(ctx, client, "https://"+host, name)
}

func catalogSiteRevisionUsing(ctx context.Context, client *http.Client, root, name string) (string, error) {
	index, _, err := catalogSiteFetchIndex(ctx, client, root)
	if err != nil {
		return "", err
	}
	var matched *catalogSiteSkillEntry
	for i := range index.Skills {
		if index.Skills[i].Name != name {
			continue
		}
		if matched != nil {
			return "", errors.New("duplicate site skill")
		}
		matched = &index.Skills[i]
	}
	if matched == nil {
		return "", errors.New("skill not found in site index")
	}
	if index.Schema != "" && matched.Digest != "" {
		return matched.Digest, nil
	}
	_, _, _, revision, err := catalogSiteUsing(ctx, client, root, name)
	return revision, err
}

func catalogSiteUsing(ctx context.Context, client *http.Client, root, name string) (map[string][]byte, string, string, string, error) {
	index, indexURL, err := catalogSiteFetchIndex(ctx, client, root)
	if err != nil {
		return nil, "", "", "", err
	}
	base, _ := url.Parse(indexURL)
	var files []catalogArchiveFile
	revision := ""
	matches := 0
	for _, entry := range index.Skills {
		if entry.Name != name {
			continue
		}
		matches++
		if matches > 1 {
			return nil, "", "", "", errors.New("duplicate site skill")
		}
		if index.Schema == "" {
			if len(entry.Files) == 0 || len(entry.Files) > catalogFileLimit {
				return nil, "", "", "", errors.New("invalid site file list")
			}
			seen := map[string]bool{}
			var total int
			for _, f := range entry.Files {
				if !catalogSafePath(f) || seen[strings.ToLower(f)] {
					return nil, "", "", "", errors.New("unsafe or duplicate site file")
				}
				seen[strings.ToLower(f)] = true
				addr := root + path.Dir(base.Path) + "/" + url.PathEscape(name) + "/" + strings.ReplaceAll(url.PathEscape(f), "%2F", "/")
				b, _, e := catalogFetch(ctx, client, addr, catalogArchiveLimit)
				if e != nil {
					return nil, "", "", "", e
				}
				total += len(b)
				if total > catalogArchiveLimit {
					return nil, "", "", "", errors.New("site files exceed size limit")
				}
				files = append(files, catalogArchiveFile{name: f, data: b})
			}
		} else {
			addr, e := catalogSiteURL(base, entry.URL)
			if e != nil || entry.URL == "" {
				return nil, "", "", "", errors.New("invalid site artifact URL")
			}
			b, _, e := catalogFetch(ctx, client, addr, catalogArchiveLimit)
			if e != nil {
				return nil, "", "", "", e
			}
			digest := sha256.Sum256(b)
			revision = "sha256:" + hex.EncodeToString(digest[:])
			if revision != entry.Digest {
				return nil, "", "", "", errors.New("site artifact digest mismatch")
			}
			switch entry.Type {
			case "skill-md":
				files = []catalogArchiveFile{{name: "SKILL.md", data: b}}
			case "archive":
				if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
					files, e = catalogTar(ctx, b)
				} else {
					files, e = catalogZip(b)
				}
				if e != nil {
					return nil, "", "", "", e
				}
			default:
				return nil, "", "", "", errors.New("unsupported site artifact")
			}
		}
	}
	if matches == 0 {
		return nil, "", "", "", errors.New("skill not found in site index")
	}
	selected, license, err := catalogSelect(files, name, false)
	if err == nil && revision == "" {
		names := make([]string, 0, len(selected))
		for filename := range selected {
			names = append(names, filename)
		}
		sort.Strings(names)
		h := sha256.New()
		for _, filename := range names {
			fmt.Fprintf(h, "%d:%s:%d:", len(filename), filename, len(selected[filename]))
			_, _ = h.Write(selected[filename])
		}
		revision = "sha256:" + hex.EncodeToString(h.Sum(nil))
	}
	return selected, license, indexURL, revision, err
}

func catalogTargetStatus(root *os.Root, name string) string {
	_, err := root.Lstat(name)
	if err == nil {
		return "exists"
	}
	if errors.Is(err, os.ErrNotExist) {
		return "available"
	}
	return "unknown"
}

func catalogTargetSkillName(root *os.Root, name string) string {
	target, err := root.Lstat(name)
	if err != nil || !target.IsDir() {
		return ""
	}
	dir, err := root.Open(".")
	if err != nil {
		return ""
	}
	entries, err := dir.ReadDir(aiSkillCountLimit + 1)
	dir.Close()
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > aiSkillCountLimit {
		return ""
	}
	var found string
	for _, entry := range entries {
		if !utf8.ValidString(entry.Name()) {
			return ""
		}
		if !entry.IsDir() {
			continue
		}
		info, err := root.Lstat(entry.Name())
		if err == nil && info.IsDir() && os.SameFile(target, info) {
			if found != "" {
				return ""
			}
			found = entry.Name()
		}
	}
	return found
}

func (d *DriveService) AISkillCatalogPreview(id, source, name, origin string) (AISkillCatalogPreview, error) {
	if application.System.IsServer() {
		return AISkillCatalogPreview{}, errors.New("local skills are unavailable in server mode")
	}
	if origin != catalogOrigin(source) || origin == "" || !validAISkillName(name) || !filepath.IsLocal(name) {
		return AISkillCatalogPreview{}, errors.New("invalid skill source or name")
	}
	ctx, done, err := d.startAICall(id)
	if err != nil {
		return AISkillCatalogPreview{}, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	var files map[string][]byte
	var license, sourceURL, revision string
	if origin == "github" {
		files, license, sourceURL, revision, err = catalogGitHub(ctx, source, name)
	} else {
		files, license, sourceURL, revision, err = catalogSite(ctx, source, name)
	}
	if err != nil {
		if ctx.Err() != nil {
			return AISkillCatalogPreview{}, errAICancelled
		}
		return AISkillCatalogPreview{}, err
	}
	if len(files["SKILL.md"]) > aiSkillFileLimit {
		return AISkillCatalogPreview{}, errors.New("SKILL.md exceeds size limit")
	}
	skill, err := parseAISkill(files["SKILL.md"], name)
	if err != nil {
		return AISkillCatalogPreview{}, err
	}
	d.settingsMu.Lock()
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		d.settingsMu.Unlock()
		return AISkillCatalogPreview{}, err
	}
	settings, err = d.initDefaultSkillsLocked(settings)
	if err != nil {
		d.settingsMu.Unlock()
		return AISkillCatalogPreview{}, err
	}
	configured := settings.Path
	if configured == "" {
		d.settingsMu.Unlock()
		return AISkillCatalogPreview{}, errors.New("skills directory is not configured")
	}
	root := configured
	var info os.FileInfo
	dir, statErr := catalogOpenRoot(root)
	if statErr == nil {
		info, statErr = dir.Stat(".")
	}
	if statErr != nil {
		d.settingsMu.Unlock()
		if dir != nil {
			dir.Close()
		}
		return AISkillCatalogPreview{}, errors.New("cannot open skills directory")
	}
	if info != nil && !info.IsDir() {
		d.settingsMu.Unlock()
		dir.Close()
		return AISkillCatalogPreview{}, errors.New("skills path is not a directory")
	}
	targetStatus := catalogTargetStatus(dir, name)
	targetSkillName := ""
	if targetStatus == "exists" {
		targetSkillName = catalogTargetSkillName(dir, name)
	}
	dir.Close()
	d.settingsMu.Unlock()
	var tokenBytes [32]byte
	if _, err = rand.Read(tokenBytes[:]); err != nil {
		return AISkillCatalogPreview{}, err
	}
	token := hex.EncodeToString(tokenBytes[:])
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	preview := AISkillCatalogPreview{Token: token, Source: source, Name: name, Description: skill.Description, Instructions: string(files["SKILL.md"]), Files: names, License: license, SourceURL: sourceURL, Revision: revision, TargetPath: filepath.Join(root, name), TargetStatus: targetStatus, TargetSkillName: targetSkillName}
	catalogStages.Lock()
	defer catalogStages.Unlock()
	now := time.Now()
	oldest := ""
	for k, v := range catalogStages.entries {
		if now.After(v.expires) {
			delete(catalogStages.entries, k)
			continue
		}
		if oldest == "" || v.expires.Before(catalogStages.entries[oldest].expires) {
			oldest = k
		}
	}
	if len(catalogStages.entries) >= 4 {
		delete(catalogStages.entries, oldest)
	}
	catalogStages.entries[token] = &catalogStage{owner: d, expires: now.Add(10 * time.Minute), root: root, configured: configured, identity: info, files: files, preview: preview}
	return preview, nil
}

func (d *DriveService) AISkillCatalogReadFile(token, name string) (string, error) {
	if application.System.IsServer() {
		return "", errors.New("local skills are unavailable in server mode")
	}
	if !catalogSafePath(name) {
		return "", errors.New("invalid skill resource path")
	}
	catalogStages.Lock()
	defer catalogStages.Unlock()
	stage := catalogStages.entries[token]
	if stage == nil || stage.owner != d || !time.Now().Before(stage.expires) {
		return "", errors.New("skill preview expired or invalid")
	}
	data, ok := stage.files[name]
	if !ok || len(data) > aiSkillFileLimit || !utf8.Valid(data) {
		return "", errors.New("skill file is unavailable, too large, or not UTF-8")
	}
	return string(data), nil
}

func writeCatalogFiles(root *os.Root, dirName string, files map[string][]byte) error {
	if err := root.Mkdir(dirName, 0700); err != nil {
		return err
	}
	for name, data := range files {
		rel := dirName + "/" + name
		if err := root.MkdirAll(path.Dir(rel), 0700); err != nil {
			return err
		}
		f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		n, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil {
			return writeErr
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func (d *DriveService) AISkillCatalogInstall(token string) (AISkillsConfig, error) {
	if application.System.IsServer() {
		return AISkillsConfig{}, errors.New("local skills are unavailable in server mode")
	}
	catalogStages.Lock()
	stage := catalogStages.entries[token]
	if stage != nil && stage.owner == d {
		delete(catalogStages.entries, token)
	}
	catalogStages.Unlock()
	if stage == nil || stage.owner != d || time.Now().After(stage.expires) {
		return AISkillsConfig{}, errors.New("skill preview expired or invalid")
	}
	d.settingsMu.Lock()
	defer d.settingsMu.Unlock()
	configured, err := d.skillsPathLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	if configured == "" || configured != stage.configured || stage.root != configured || stage.identity == nil {
		return AISkillsConfig{}, errors.New("skills directory changed since preview")
	}
	root, err := catalogOpenRoot(stage.root)
	if err != nil {
		return AISkillsConfig{}, errors.New("skills directory changed since preview")
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil || !os.SameFile(info, stage.identity) {
		return AISkillsConfig{}, errors.New("skills directory changed since preview")
	}
	settings, err := d.skillsSettingsLocked()
	if err != nil {
		return AISkillsConfig{}, err
	}
	settings.Path = stage.root
	existing, err := discoverAISkillsInRoot(settings, root)
	if err != nil {
		return existing, err
	}
	listing, err := root.Open(".")
	if err != nil {
		return existing, err
	}
	entries, readErr := listing.ReadDir(aiSkillCountLimit)
	listing.Close()
	if readErr != nil && !errors.Is(readErr, io.EOF) {
		return existing, readErr
	}
	if len(entries) >= aiSkillCountLimit {
		return existing, errors.New("too many entries in skills directory")
	}
	dir, err := root.Open(".")
	if err != nil {
		return AISkillsConfig{}, err
	}
	defer dir.Close()
	tmp := ".pkp-skill-" + token
	defer root.RemoveAll(tmp)
	if err = writeCatalogFiles(root, tmp, stage.files); err != nil {
		return AISkillsConfig{}, err
	}
	current, err := os.Stat(stage.root)
	if err != nil || !os.SameFile(current, info) {
		return AISkillsConfig{}, errors.New("skills directory changed since preview")
	}
	if err = catalogPublish(dir, tmp, stage.preview.Name); err != nil {
		return AISkillsConfig{}, fmt.Errorf("cannot install skill without overwriting: %w", err)
	}
	if settings.Installs == nil {
		settings.Installs = make(map[string]skillInstall)
	}
	settings.Installs[filepath.Join(filepath.Clean(stage.root), stage.preview.Name)] = skillInstall{Source: stage.preview.Source, Revision: stage.preview.Revision, Digest: skillFilesDigest(stage.files)}
	if err = d.saveSkillsSettingsLocked(settings); err != nil {
		return AISkillsConfig{}, fmt.Errorf("skill installed but cannot record provenance: %w", err)
	}
	existing.Path = stage.root
	enabled := true
	for _, name := range settings.DisabledByRoot[filepath.Clean(stage.root)] {
		if name == stage.preview.Name {
			enabled = false
			break
		}
	}
	skill := AISkill{Name: stage.preview.Name, Description: stage.preview.Description, Enabled: enabled}
	skillRoot, openErr := openAISkillRoot(root, stage.preview.Name)
	if openErr == nil {
		skillProvenance(&skill, settings, skillRoot)
		skillRoot.Close()
	} else {
		skill.Change = "unknown"
	}
	existing.Skills = append(existing.Skills, skill)
	return existing, nil
}
