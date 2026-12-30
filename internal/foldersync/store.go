package foldersync

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tonyflux/pkp/internal/syncfs"
)

type baseline struct {
	Local     *Node  `json:"local"`
	Cloud     *Node  `json:"cloud"`
	Preserved string `json:"preserved,omitempty"`
}

type snapshot struct {
	ID       string           `json:"id"`
	Root     Node             `json:"root"`
	Local    map[string]Node  `json:"local"`
	Cloud    map[string]Node  `json:"cloud"`
	Skipped  []syncfs.Skipped `json:"skipped"`
	private  privatePaths
	Issues   []Issue `json:"issues,omitempty"`
	Complete bool    `json:"complete"`
	At       string  `json:"at"`
}

type operation struct {
	ID            string          `json:"id"`
	Action        string          `json:"action"`
	Direction     string          `json:"direction"`
	Path          string          `json:"path"`
	From          string          `json:"from,omitempty"`
	Local         *Node           `json:"local,omitempty"`
	Cloud         *Node           `json:"cloud,omitempty"`
	Stage         string          `json:"stage"`
	Temp          string          `json:"temp,omitempty"`
	New           *Node           `json:"new,omitempty"`
	FileID        string          `json:"fileId,omitempty"`
	Grant         json.RawMessage `json:"grant,omitempty"`
	ConfigVersion string          `json:"configVersion"`
	Children      []*operation    `json:"children,omitempty"`
	Committed     bool            `json:"committed,omitempty"`
}

type pairRecord struct {
	Pair           Pair                `json:"pair"`
	Identity       syncfs.Identity     `json:"identity"`
	Owner          string              `json:"owner"`
	Root           Node                `json:"root"`
	Version        string              `json:"version"`
	BaselineHash   string              `json:"baselineHash"`
	Baseline       map[string]baseline `json:"-"`
	Snapshot       *snapshot           `json:"snapshot,omitempty"`
	Operations     []*operation        `json:"operations,omitempty"`
	Approved       string              `json:"approved,omitempty"`
	Removing       bool                `json:"removing,omitempty"`
	RemovalSettled bool                `json:"removalSettled,omitempty"`
	Repair         bool                `json:"repair,omitempty"`
}

type manifest struct {
	Version int          `json:"version"`
	Pairs   []pairRecord `json:"pairs"`
}

type baselineFile struct {
	Version string              `json:"version"`
	Entries map[string]baseline `json:"entries"`
}

func uid() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func stamp() string { return time.Now().UTC().Format(time.RFC3339Nano) }

func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Large trees use the checkpoint encoding without Marshal's extra copy.
// The digest must match existing operation and approval IDs byte for byte.
func treeDigest(v any) string {
	h := sha256.New()
	_ = json.NewEncoder(compactJSON{h}).Encode(v)
	var sum [sha256.Size]byte
	return hex.EncodeToString(h.Sum(sum[:0]))
}

func atomicJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicBytes(path, b)
}

// Encoder adds a newline. Keep exactly Marshal's bytes on disk and in the
// digest, including when an old client verifies a baseline generation.
type compactJSON struct{ io.Writer }

func (w compactJSON) Write(p []byte) (int, error) {
	data := bytes.TrimSuffix(p, []byte("\n"))
	n, err := w.Writer.Write(data)
	if n == len(data) {
		n = len(p)
	}
	return n, err
}

func atomicHashedJSON(path string, v any, sum *[sha256.Size]byte) error {
	h := sha256.New()
	err := atomicWrite(path, func(w io.Writer) error {
		return json.NewEncoder(compactJSON{io.MultiWriter(w, h)}).Encode(v)
	})
	if err == nil {
		h.Sum(sum[:0])
	}
	return err
}

func atomicBytes(path string, b []byte) error {
	return atomicWrite(path, func(w io.Writer) error {
		_, err := w.Write(b)
		return err
	})
}

func atomicWrite(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sync-store-")
	if err != nil {
		return err
	}
	name := f.Name()
	if err = f.Chmod(0600); err == nil {
		err = write(f)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = syncfs.DurableReplace(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

func readJSON(path string, v any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if err = dec.Decode(v); err != nil {
		return err
	}
	var trailing any
	if err = dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return ErrRepair
	}
	return nil
}

// Only a failed removal intent or detach has a known, replayable manifest.
// Keep the exact attempted bytes: DurableReplace can fail after rename.
type removalWrite struct {
	pair  *runtimePair
	data  []byte
	final bool
	proof string
}

// An in-flight operation can still update its evidence after a failed
// write. Only scan status/progress can change without invalidating the retry.
func (m *Manager) removalProofLocked() string {
	type evidence struct {
		Record   pairRecord
		Baseline map[string]baseline
	}
	records := make(map[string]evidence, len(m.pairs))
	for id, r := range m.pairs {
		v := r.record
		v.Pair.State, v.Pair.Error, v.Pair.Phase, v.Pair.Progress = "", "", "", Progress{}
		records[id] = evidence{v, v.Baseline}
	}
	return treeDigest(records)
}

func (m *Manager) saveLocked() error {
	return m.writeManifestLocked(nil, false)
}

func (m *Manager) writeManifestLocked(removing *runtimePair, final bool) error {
	if m.storeErr != nil {
		return m.storeErr
	}
	v := manifest{Version: 1, Pairs: make([]pairRecord, 0, len(m.pairs))}
	for _, r := range m.pairs {
		if !final || r != removing {
			v.Pairs = append(v.Pairs, r.record)
		}
	}
	path := filepath.Join(m.opts.Dir, "pairs.json")
	if removing == nil {
		m.storeErr = atomicHashedJSON(path, v, &m.manifestHash)
		return m.storeErr
	}
	// Only removal needs an independent copy for an exact retry.
	data, err := json.Marshal(v)
	if err == nil {
		err = atomicBytes(path, data)
		if err != nil {
			m.retry = &removalWrite{pair: removing, data: data, final: final, proof: m.removalProofLocked()}
		}
	}
	m.storeErr = err
	if err == nil {
		m.manifestHash = sha256.Sum256(data)
	}
	return err
}

// Never overwrite an unfamiliar journal, nor infer durability from seeing
// the new contents. The identical write must complete, including directory sync.
func (m *Manager) retryRemovalLocked(w *removalWrite) error {
	if m.retry != w || m.pairs[w.pair.record.Pair.ID] != w.pair || w.proof != m.removalProofLocked() {
		return ErrRepair
	}
	path := filepath.Join(m.opts.Dir, "pairs.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	current := sha256.Sum256(data)
	attempt := sha256.Sum256(w.data)
	if current != m.manifestHash && current != attempt {
		return ErrRepair
	}
	if err = atomicBytes(path, w.data); err != nil {
		return err
	}
	m.manifestHash = attempt
	m.retry, m.storeErr = nil, nil
	return nil
}

// A periodic read-only pass doesn't need a new generation if both the
// observed evidence and the durable copy still match the committed hash.
// Missing or damaged files take the ordinary new-generation path.
func (m *Manager) unchangedBaseline(r *pairRecord) bool {
	if len(r.Operations) != 0 || r.Version == "" || treeDigest(baselineFile{Version: r.Version, Entries: r.Baseline}) != r.BaselineHash {
		return false
	}
	path := filepath.Join(m.opts.Dir, r.Pair.ID, "baseline-"+r.Version+".json")
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return err == nil && hex.EncodeToString(h.Sum(nil)) == r.BaselineHash
}

// Baseline generations are immutable: a crash before the manifest commit leaves
// the previous complete generation usable, rather than half-committing evidence.
func (m *Manager) saveBaselineLocked(r *runtimePair) error {
	if m.storeErr != nil {
		r.broken = true
		return m.storeErr
	}
	if r.broken {
		return ErrRepair
	}
	version := uid()
	f := baselineFile{Version: version, Entries: r.record.Baseline}
	var sum [sha256.Size]byte
	if err := atomicHashedJSON(filepath.Join(m.opts.Dir, r.record.Pair.ID, "baseline-"+version+".json"), f, &sum); err != nil {
		r.broken = true
		return err
	}
	r.record.BaselineHash = hex.EncodeToString(sum[:])
	r.record.Version = version
	if err := m.saveLocked(); err != nil {
		r.broken = true
		return err
	}
	return nil
}
