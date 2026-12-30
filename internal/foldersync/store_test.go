package foldersync

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSyncStoreCheckpointFormat(t *testing.T) {
	m, _, pair, _, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	const name = "a < b & c\n电影.bin"
	r.record.Baseline[name] = tracked(file(name, "cloud", "f"))
	r.record.Operations = []*operation{{ID: "pending", Stage: "upload-intent", Grant: json.RawMessage(`{ "key": "<slot>" }`)}}
	if err := m.saveBaselineLocked(r); err != nil {
		t.Fatal(err)
	}
	// Older readers hash compact JSON. Even a trailing newline would break
	// byte-for-byte recognition of an attempted removal checkpoint.
	check := func(path string, value any) {
		t.Helper()
		want, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(m.opts.Dir, path))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("incompatible checkpoint %s: %v", path, err)
		}
	}
	check("pairs.json", manifest{Version: 1, Pairs: []pairRecord{r.record}})
	check(filepath.Join(pair.ID, "baseline-"+r.record.Version+".json"), baselineFile{Version: r.record.Version, Entries: r.record.Baseline})
	loaded, err := New(m.opts)
	if err != nil || loaded.pairs[pair.ID].record.Repair || loaded.pairs[pair.ID].record.Baseline[name].Local == nil {
		t.Fatalf("baseline generation cannot be verified: %v", err)
	}
}

func TestSyncStoreEncodeFailureKeepsCommittedCheckpoint(t *testing.T) {
	m, _, pair, _, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	op := &operation{ID: "pending", Stage: "upload-intent"}
	r.record.Operations = []*operation{op}
	if err := m.saveLocked(); err != nil {
		t.Fatal(err)
	}
	op.Grant = json.RawMessage(`{"key":`)
	if err := m.saveLocked(); err == nil {
		t.Fatal("accepted a truncated upload grant")
	}
	op.Grant = nil
	op.Stage = "done"
	if err := m.saveLocked(); err == nil {
		t.Fatal("ordinary save resumed after an encoding failure")
	}
	loaded, err := New(m.opts)
	if err != nil {
		t.Fatal(err)
	}
	if ops := loaded.pairs[pair.ID].record.Operations; len(ops) != 1 || ops[0].Stage != "upload-intent" {
		t.Fatalf("lost committed upload intent: %+v", ops)
	}
}

func TestUnchangedScanReusesOnlyIntactEvidence(t *testing.T) {
	m, cloud, pair, node, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	version := r.record.Version
	m.reconcile(r)
	if r.record.Version != version || r.record.Pair.LastSuccess == "" || cloud.writes != 0 {
		t.Fatalf("unchanged scan created a new generation or skipped completion: %+v", r.record.Pair)
	}
	writeSyncFile(t, filepath.Join(m.opts.Dir, pair.ID), "baseline-"+version+".json", "{}")
	m.reconcile(r)
	loaded, err := New(m.opts)
	if err != nil || loaded.List()[0].State != "idle" || len(loaded.CompletedFiles(pair.Account, cloud.AccountID(), node)) != 1 || cloud.writes != 0 {
		t.Fatalf("reused damaged evidence after restart: %v", err)
	}
}

func TestUnchangedScanCannotPublishFailedManifest(t *testing.T) {
	m, cloud, pair, _, _ := completedFixture(t)
	r := m.pairs[pair.ID]
	restore := blockManifest(t, m)
	m.reconcile(r)
	restore()
	if got := m.List()[0]; got.LastSuccess != pair.LastSuccess || got.Error == "" || got.State == "idle" || cloud.writes != 0 {
		t.Fatalf("failed checkpoint advertised success: %+v", got)
	}
}

func TestSyncStoreRemovalRetryRejectsDirtyBaseline(t *testing.T) {
	m, _, pair, _, _ := completedFixture(t)
	restore := blockManifest(t, m)
	if err := m.Remove(t.Context(), pair.ID); err == nil {
		t.Fatal("accepted an undurable removal intent")
	}
	restore()
	// Baseline entries are not embedded in pairs.json, but are still evidence.
	m.pairs[pair.ID].record.Baseline["film.bin"].Cloud.Version = "new cloud version"
	if err := m.Remove(t.Context(), pair.ID); !errors.Is(err, ErrRepair) || len(m.List()) != 1 {
		t.Fatalf("retry discarded uncommitted evidence: %v", err)
	}
}
