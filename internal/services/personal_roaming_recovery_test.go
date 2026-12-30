package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
)

// Seal independent siblings with the fixture's actual login identity and
// file-name AAD. List order deliberately differs from canonical name order.
func seedRoamingSiblings(t *testing.T, f *licenseFixture, d *DriveService, key string, n int, snapshot func(int) roamingSnapshot) {
	t.Helper()
	_, err := d.withPersonal(t.Context(), key, personalRoam, func(_ context.Context, p *personalOp) error {
		box, err := p.roamingCipher()
		if err != nil {
			return err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for i := range n {
			name := fmt.Sprintf("%s%032x.bin", roamingPrefix(p.publicKey()), i)
			id := fmt.Sprintf("sibling-%03d", n-1-i)
			raw, err := json.Marshal(snapshot(i))
			if err != nil {
				return err
			}
			f.files[p.user][id] = drive.File{ID: id, Name: name, ParentID: p.folder, Kind: drive.KindFile, UserID: p.user, Phase: drive.PhaseComplete}
			f.data[id] = box.Seal(nil, nil, raw, []byte(name))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func siblingPlay(i int) roamingSnapshot {
	id := fmt.Sprintf("film%d", i)
	return roamingSnapshot{History: roamingHistory{Plays: []roamingPlay{{FileID: id, Name: id + ".mp4", PlayedAt: int64(i + 1), Position: 8, Duration: 120}}}}
}

func recoveryDevice(t *testing.T) (*licenseFixture, *DriveService, string, *atomic.Bool) {
	t.Helper()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var blocked atomic.Bool
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if blocked.Load() && r.URL.Path == "/drive/v1/files:batchTrash" {
			http.Error(w, "unavailable", http.StatusForbidden)
			return
		}
		f.serveDrive(w, r)
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(t.Context(), key, true); err != nil {
		t.Fatal(err)
	}
	return f, d, key, &blocked
}

// The newest snapshot fills the entire visible window. film0, in another
// snapshot, is eligible only after one of those rows is removed.
func recoveryWindow(i int) roamingSnapshot {
	switch i {
	case 0:
		var doc roamingSnapshot
		for n := maxPlays; n > 0; n-- {
			doc.History.Plays = append(doc.History.Plays, siblingPlay(n).History.Plays[0])
		}
		return doc
	case 1:
		return siblingPlay(0)
	}
	return roamingSnapshot{}
}

func TestRoamingRecoveryBackfillsAfterLateDeletion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     int
		local bool
	}{
		{"remote", 3, false}, {"local", 2, true},
		{"remote across batches", roamingBatch + 1, false},
		{"local after first batch", roamingBatch + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, d, key, _ := recoveryDevice(t)
			seedRoamingSiblings(t, f, d, key, tc.n, func(i int) roamingSnapshot {
				doc := recoveryWindow(i)
				if !tc.local && i == tc.n-1 {
					doc.History.Forgotten = map[string]int64{"film1": 2}
				}
				return doc
			})
			if tc.n > roamingBatch {
				writes := len(f.writes)
				if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, errRoamingRecovery) || len(f.writes) != writes || f.trashCalls != 0 {
					t.Fatal("changed the cloud before all deletions were known", err)
				}
			}
			if tc.local {
				if err := d.ForgetPlay("film1"); err != nil {
					t.Fatal(err)
				}
			}
			for attempt := 0; ; attempt++ {
				_, err := d.SyncPlaybackHistory(ctx, key)
				if err == nil {
					break
				}
				if !errors.Is(err, errRoamingRecovery) || attempt >= 3 {
					t.Fatal("did not converge", err)
				}
			}
			log := d.byKey(key).playLog()
			got := log.roamingSnapshot()
			if len(got.Plays) != maxPlays || got.Plays[maxPlays-1].FileID != "film0" || got.play("film1").FileID != "" || got.forgottenAt("film1") < 2 {
				t.Fatalf("did not backfill from the oldest sibling: %+v", got)
			}
			// Read the survivor itself: a correct local merge must not mask
			// a partial or stale cloud publication.
			_, err := d.withPersonal(ctx, key, personalPlays, func(ctx context.Context, p *personalOp) error {
				if len(p.roamingFiles) != 1 {
					t.Fatalf("left %d siblings", len(p.roamingFiles))
				}
				box, err := p.roamingCipher()
				if err != nil {
					return err
				}
				doc, err := p.readRoaming(ctx, box, p.roamingFiles[0], &roamingSource{})
				if err == nil && !doc.History.equal(got) {
					t.Fatalf("cloud survivor differs: %+v", doc.History)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRoamingRecoveryResumesAfterFailedBatchCleanup(t *testing.T) {
	ctx := t.Context()
	f, d, key, blocked := recoveryDevice(t)
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, siblingPlay)
	if err := d.RecordPersonalChanges(ctx, key, map[string]string{"theme": "dark"}, d.byKey(key).record().RoamingEpoch, webVersions("theme")); err != nil {
		t.Fatal(err)
	}
	blocked.Store(true)
	initial := len(f.writes)
	interrupted := func(want error) {
		t.Helper()
		if _, err := d.SyncPersonal(ctx, key, roamingWeb()); !errors.Is(err, want) {
			t.Fatal("expected interrupted recovery", err)
		}
		if len(d.byKey(key).playLog().list()) != 0 || d.byKey(key).record().RoamingEdits["theme"].Value != "dark" {
			t.Fatal("partial import or premature acknowledgement")
		}
	}
	interrupted(errRoamingRecovery)
	f.mu.Lock()
	outside := f.requests["GET /cloud-content/sibling-000"]
	f.mu.Unlock()
	if outside != 0 || len(f.writes) != initial || len(f.files["user-a"]) != roamingBatch+3 {
		t.Fatal("read beyond the window or compacted ahead of the last sibling")
	}
	interrupted(errPersonalDrive)
	published := len(f.writes)
	if published == initial || len(f.files["user-a"]) != roamingBatch+4 {
		t.Fatal("expected one complete publication with all originals still present")
	}
	for _, want := range []error{errRoamingRecovery, errPersonalDrive} {
		interrupted(want)
		if len(f.writes) != published || len(f.files["user-a"]) != roamingBatch+4 {
			t.Fatal("failed cleanup accumulated another upload")
		}
	}
	blocked.Store(false)
	var got PersonalSyncResult
	var err error
	for range 4 {
		got, err = d.SyncPersonal(ctx, key, roamingWeb())
		if err == nil || !errors.Is(err, errRoamingRecovery) {
			break
		}
	}
	if len(f.writes) != published {
		t.Fatal("recovery replaced an already complete publication")
	}
	plays := d.byKey(key).playLog().list()
	if err != nil || got.Preferences["theme"] != "dark" || len(f.files["user-a"]) != 3 || len(plays) != maxPlays || plays[0].FileID != fmt.Sprintf("film%d", roamingBatch) || plays[1].FileID != fmt.Sprintf("film%d", roamingBatch-1) {
		t.Fatal("newest play, merged history or pending edit lost", got, err)
	}
	writes, trash := len(f.writes), f.trashCalls
	if _, err := d.SyncPersonal(ctx, key, roamingWeb()); err != nil || len(f.writes) != writes || f.trashCalls != trash {
		t.Fatal("unchanged sync wrote another snapshot", err)
	}
}

func TestRoamingRecoveryKeepsEditsUntilCleanup(t *testing.T) {
	ctx := t.Context()
	f, d, key, blocked := recoveryDevice(t)
	if _, err := d.SyncPersonal(ctx, key, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	blocked.Store(true)
	if err := d.RecordPersonalChanges(ctx, key, map[string]string{"layout": "list"}, d.byKey(key).record().RoamingEpoch, webVersions("layout")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, key, roamingWeb()); !errors.Is(err, errPersonalDrive) || len(f.files["user-a"]) != 4 {
		t.Fatal("expected an unretired snapshot after publication", err)
	}
	writes := len(f.writes)
	if err := d.RecordPersonalChanges(ctx, key, map[string]string{"theme": "dark"}, d.byKey(key).record().RoamingEpoch, webVersions("theme")); err != nil {
		t.Fatal(err)
	}
	if _, err := d.SyncPersonal(ctx, key, roamingWeb()); !errors.Is(err, errPersonalDrive) || len(f.writes) != writes {
		t.Fatal("failed retirement accumulated another snapshot", err)
	}
	blocked.Store(false)
	got, err := d.SyncPersonal(ctx, key, roamingWeb())
	if err != nil || got.Preferences["theme"] != "dark" || got.Preferences["layout"] != "list" || len(f.files["user-a"]) != 3 {
		t.Fatal("recovery did not preserve both pending edits", got, err)
	}
}

func TestRoamingRecoveryManualDrainsBacklogAfterLateClear(t *testing.T) {
	ctx := t.Context()
	f, d, key, _ := recoveryDevice(t)
	seedRoamingSiblings(t, f, d, key, 2*roamingBatch+1, func(i int) roamingSnapshot {
		switch i {
		case 0, 2:
			// Both high revisions predate the unseen clear. Neither should
			// displace a lower revision that survives that clear.
			doc := siblingPlay(i / 2)
			doc.History.Plays[0].PlayedAt = 1
			doc.History.Plays[0].Revision = 10
			return doc
		case 1:
			doc := siblingPlay(0)
			doc.History.Plays[0].PlayedAt = 3
			return doc
		case 2 * roamingBatch:
			doc := siblingPlay(1)
			doc.History.ClearedAt = 2
			p := &doc.History.Plays[0]
			p.PlayedAt, p.SeenClear, p.Revision = 1, 2, 9
			return doc
		}
		return roamingSnapshot{}
	})
	writes := len(f.writes)
	if _, err := d.SyncPersonal(ctx, key, roamingWeb()); !errors.Is(err, errRoamingRecovery) || len(f.writes) != writes || f.trashCalls != 0 {
		t.Fatal("automatic sync did not pause safely for recovery", err)
	}
	if _, err := d.RecoverPersonal(ctx, key, roamingWeb()); err != nil {
		t.Fatal(err)
	}
	got := d.byKey(key).playLog().roamingSnapshot()
	if len(f.files["user-a"]) != 3 || got.ClearedAt != 2 || len(got.Plays) != 2 || got.play("film0").PlayedAt != 3 || got.play("film1").Revision != 9 || got.play("film1").SeenClear != 2 {
		t.Fatal("manual recovery lost the post-clear plays or left siblings", got)
	}
}

func TestRoamingRecoveryDeadlineRequiresFreshVerification(t *testing.T) {
	ctx := t.Context()
	f, d, key, _ := recoveryDevice(t)
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, siblingPlay)
	writes := len(f.writes)
	if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, errRoamingRecovery) {
		t.Fatal(err)
	}
	// The last, unread sibling disappeared. The entire current listing is
	// now cached, but we run out of time just as verification begins.
	f.mu.Lock()
	delete(f.files["user-a"], "sibling-000")
	f.mu.Unlock()
	_, err := d.withPersonal(ctx, key, personalPlays, func(ctx context.Context, p *personalOp) error {
		expired, cancel := context.WithDeadline(ctx, time.Unix(1, 0))
		defer cancel()
		_, err := p.exchangeRoaming(expired, nil, nil, roamingHistory{})
		return err
	})
	if !errors.Is(err, errRoamingRecovery) || len(f.writes) != writes || f.trashCalls != 0 {
		t.Fatal("verification timeout did not preserve originals or offer recovery", err)
	}
	// Replace the cached sources under the same IDs with valid new bytes.
	// The interrupted union cannot authorize any publication or import.
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, func(i int) roamingSnapshot { return siblingPlay(i + 1) })
	if _, err := d.RecoverPersonal(ctx, key, roamingWeb()); !errors.Is(err, errPersonalDrive) || len(f.writes) != writes || f.trashCalls != 0 || len(d.byKey(key).playLog().list()) != 0 {
		t.Fatal("manual recovery trusted a stale verified prefix", err)
	}
	if _, err := d.RecoverPersonal(ctx, key, roamingWeb()); err != nil || len(f.files["user-a"]) != 3 || len(d.byKey(key).playLog().list()) != maxPlays {
		t.Fatal("could not recover from the replacement snapshots", err)
	}
}

func TestRoamingRecoveryRechecksSurvivorBetweenBatches(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.serveDrive(w, r)
		if r.URL.Path == "/drive/v1/files:batchTrash" {
			f.mu.Lock()
			for id, file := range f.files["user-a"] {
				if strings.HasPrefix(id, "temp-") && strings.HasSuffix(file.Name, ".bin") {
					f.data[id][0] ^= 1
				}
			}
			f.mu.Unlock()
		}
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, siblingPlay)
	_, err := d.RecoverPersonal(ctx, key, roamingWeb())
	if !errors.Is(err, errPersonalDrive) || f.trashCalls != 1 || f.files["user-a"]["sibling-000"].ID == "" || len(d.byKey(key).playLog().list()) != 0 {
		t.Fatal("a corrupt survivor authorized another batch or local import", err)
	}
}

func TestRoamingRecoveryRejectsChangedPublication(t *testing.T) {
	for _, tc := range []struct {
		name, staged, published string
		originals               int
	}{
		{"changed hash", "verified", "replacement", 1},
		{"changed hash on first upload", "verified", "replacement", 0},
		{"unbound hash", "", "replacement", 1},
		{"unbound hash on first upload", "", "replacement", 0},
		{"hashless first upload", "", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			f, _ := newLicenseFixture(t)
			server, _ := personalServer(t)
			var armed atomic.Bool
			f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if armed.Load() && strings.HasPrefix(r.URL.Path, "/drive/v1/files/temp-") {
					id := strings.TrimPrefix(r.URL.Path, "/drive/v1/files/")
					f.mu.Lock()
					file := f.files["user-a"][id]
					if strings.HasSuffix(file.Name, ".tmp") {
						file.Hash = tc.staged
						if r.Method == http.MethodPatch {
							file.Hash = tc.published
							f.data[id][0] ^= 1
							armed.Store(false)
						}
						f.files["user-a"][id] = file
					}
					f.mu.Unlock()
				}
				f.serveDrive(w, r)
			})
			d, key := personalDevice(t, f, server, t.TempDir())
			if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
				t.Fatal(err)
			}
			seedRoamingSiblings(t, f, d, key, tc.originals, siblingPlay)
			if err := d.RecordPersonalChanges(ctx, key, map[string]string{"theme": "dark"}, d.byKey(key).record().RoamingEpoch, webVersions("theme")); err != nil {
				t.Fatal(err)
			}
			armed.Store(true)
			_, err := d.SyncPersonal(ctx, key, roamingWeb())
			if !errors.Is(err, errPersonalDrive) || armed.Load() || f.trashCalls != 0 || len(d.byKey(key).playLog().list()) != 0 || d.byKey(key).record().RoamingEdits["theme"].Value != "dark" {
				t.Fatal("acknowledged or retired inputs against a substituted publication", err)
			}
		})
	}
}

func TestRoamingRecoveryChangedHashlessSource(t *testing.T) {
	ctx := t.Context()
	f, d, key, _ := recoveryDevice(t)
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, func(i int) roamingSnapshot {
		doc := siblingPlay(i)
		switch i {
		case 0:
			// This replay must outrank both the legacy copy and the later
			// batch's tombstone, without changing its actual playback time.
			doc.History.Plays[0].Revision = roamingBatch + 2
		case 1:
			doc = siblingPlay(0)
			doc.History.Plays[0].PlayedAt = 3
		case roamingBatch:
			doc.History.Forgotten = map[string]int64{"film0": 2}
		}
		return doc
	})
	writes := len(f.writes)
	untouched := func(want error) {
		t.Helper()
		_, err := d.SyncPlaybackHistory(ctx, key)
		if !errors.Is(err, want) || len(f.writes) != writes || f.trashCalls != 0 || len(d.byKey(key).playLog().list()) != 0 {
			t.Fatal("published, retired or imported an unverified merge", err)
		}
	}
	flip := func() {
		f.mu.Lock()
		f.data[fmt.Sprintf("sibling-%03d", roamingBatch)][0] ^= 1
		f.mu.Unlock()
	}
	untouched(errRoamingRecovery)
	flip()
	untouched(errPersonalDrive)
	flip()
	untouched(errRoamingRecovery) // The failed check must have discarded the first read window.
	for range 3 {
		if _, err := d.SyncPlaybackHistory(ctx, key); err == nil {
			got := d.byKey(key).playLog().roamingSnapshot()
			if len(f.files["user-a"]) != 3 || len(got.Plays) != maxPlays || got.Plays[0].FileID != "film0" ||
				got.Plays[0].PlayedAt != 1 || got.Plays[0].Revision != roamingBatch+2 || got.forgottenAt("film0") != 2 {
				t.Fatal("unchanged inputs did not recover the latest replay", got)
			}
			return
		} else if !errors.Is(err, errRoamingRecovery) {
			t.Fatal(err)
		}
	}
	t.Fatal("unchanged hashless inputs did not converge")
}

func TestRoamingRecoveryRechecksBeforeSurvivorReuse(t *testing.T) {
	ctx := t.Context()
	f, d, key, _ := recoveryDevice(t)
	seedRoamingSiblings(t, f, d, key, 2*roamingBatch+1, func(i int) roamingSnapshot {
		if i == 2*roamingBatch {
			return roamingSnapshot{History: roamingHistory{ClearedAt: 2 * roamingBatch}}
		}
		return siblingPlay(i)
	})
	writes := len(f.writes)
	for range 2 {
		if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, errRoamingRecovery) {
			t.Fatal(err)
		}
	}
	// Change a cached input outside the first retirement batch. The last
	// file already contains the entire merge, so no upload would be needed.
	f.mu.Lock()
	f.data[fmt.Sprintf("sibling-%03d", roamingBatch)][0] ^= 1
	f.mu.Unlock()
	_, err := d.SyncPlaybackHistory(ctx, key)
	if !errors.Is(err, errPersonalDrive) || len(f.writes) != writes || f.trashCalls != 0 || d.byKey(key).playLog().roamingSnapshot().ClearedAt != 0 {
		t.Fatal("retired inputs or accepted a survivor from an unverified merge", err)
	}
}

func TestRoamingRecoverySourceChangedDuringPublish(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var replace atomic.Bool
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && replace.CompareAndSwap(true, false) {
			f.mu.Lock()
			f.data[fmt.Sprintf("sibling-%03d", roamingBatch)][0] ^= 1
			f.mu.Unlock()
		}
		f.serveDrive(w, r)
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	seedRoamingSiblings(t, f, d, key, roamingBatch+1, siblingPlay)
	if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, errRoamingRecovery) {
		t.Fatal(err)
	}
	replace.Store(true)
	_, err := d.SyncPlaybackHistory(ctx, key)
	if !errors.Is(err, errPersonalDrive) || replace.Load() || f.trashCalls != 0 || len(d.byKey(key).playLog().list()) != 0 {
		t.Fatal("retirement trusted a pre-publication check", err)
	}
}

func TestRoamingRecoveryInterruptedRead(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	var interrupt atomic.Bool
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cloud-content/sibling-000" && interrupt.Load() {
			http.Error(w, "timeout", http.StatusGatewayTimeout)
			return
		}
		f.serveDrive(w, r)
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	seedRoamingSiblings(t, f, d, key, 2*roamingBatch+1, func(i int) roamingSnapshot {
		doc := recoveryWindow(i)
		if i == 2*roamingBatch {
			doc.History.Archived = map[string]int64{"film1": 2}
		}
		return doc
	})
	interrupt.Store(true)
	writes := len(f.writes)
	for _, want := range []error{errRoamingRecovery, errRoamingRecovery, errPersonalDrive} {
		if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, want) || len(f.writes) != writes || f.trashCalls != 0 {
			t.Fatal("partial or failed read changed the cloud", err)
		}
	}
	interrupt.Store(false)
	for range 6 {
		if _, err := d.SyncPlaybackHistory(ctx, key); err == nil {
			got := d.byKey(key).playLog().roamingSnapshot()
			if len(got.Plays) != maxPlays || got.Plays[maxPlays-1].FileID != "film0" || got.forgottenAt("film1") != 2 || len(f.files["user-a"]) != 3 {
				t.Fatal("lost an earlier candidate after retry", got)
			}
			return
		} else if !errors.Is(err, errRoamingRecovery) {
			t.Fatal(err)
		}
	}
	t.Fatal("interrupted read did not converge")
}

func TestRoamingRecoveryInvalidSibling(t *testing.T) {
	for _, problem := range []string{"incomplete", "tampered", "invalid"} {
		t.Run(problem, func(t *testing.T) {
			ctx := t.Context()
			f, d, key, _ := recoveryDevice(t)
			seedRoamingSiblings(t, f, d, key, 33, func(i int) roamingSnapshot {
				doc := siblingPlay(i)
				if i == 32 && problem == "invalid" {
					doc.History.Plays[0].PlayedAt = 0
				}
				return doc
			})
			file := f.files["user-a"]["sibling-000"]
			switch problem {
			case "incomplete":
				file.Phase = drive.PhaseRunning
				f.files["user-a"][file.ID] = file
			case "tampered":
				f.data[file.ID][0] ^= 1
			}
			writes := len(f.writes)
			if _, err := d.SyncPersonal(ctx, key, roamingWeb()); !errors.Is(err, errPersonalDrive) || f.trashCalls != 0 || len(f.writes) != writes || len(d.byKey(key).playLog().list()) != 0 {
				t.Fatal("invalid sibling accepted or inputs changed", err)
			}
		})
	}
}

func TestRoamingRecoverySurvivorChangedBeforeTrash(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/drive/v1/files/sibling-001" && r.URL.Query().Get("usage") == "" {
			f.mu.Lock()
			file := f.files["user-a"]["sibling-001"]
			file.Phase = drive.PhasePending
			f.files["user-a"][file.ID] = file
			f.mu.Unlock()
		}
		f.serveDrive(w, r)
	})
	d, key := personalDevice(t, f, server, t.TempDir())
	if _, err := d.SetPersonalLogin(ctx, key, true); err != nil {
		t.Fatal(err)
	}
	seedRoamingSiblings(t, f, d, key, 2, func(i int) roamingSnapshot {
		return roamingSnapshot{History: roamingHistory{ClearedAt: int64(2 - i)}}
	})
	if _, err := d.SyncPlaybackHistory(ctx, key); !errors.Is(err, errPersonalDrive) || f.trashCalls != 0 || len(f.files["user-a"]) != 4 {
		t.Fatal("cleaned up against an incomplete survivor", err)
	}
}

func TestRoamingRecoveryConcurrentReuse(t *testing.T) {
	ctx := t.Context()
	f, _ := newLicenseFixture(t)
	server, _ := personalServer(t)
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	f.api.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/drive/v1/files:batchTrash" {
			ready <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		f.serveDrive(w, r)
	})
	a, ka := personalDevice(t, f, server, t.TempDir())
	b, kb := personalDevice(t, f, server, t.TempDir())
	for _, d := range []*DriveService{a, b} {
		if _, err := d.SetPersonalLogin(ctx, d.Status().AccountID, true); err != nil {
			t.Fatal(err)
		}
	}
	seedRoamingSiblings(t, f, a, ka, 33, func(i int) roamingSnapshot {
		if i == 0 || i == 16 {
			return roamingSnapshot{History: roamingHistory{ClearedAt: 99}}
		}
		return siblingPlay(i)
	})
	writes := len(f.writes)
	done := make(chan error, 2)
	for d, key := range map[*DriveService]string{a: ka, b: kb} {
		go func() { _, err := d.SyncPlaybackHistory(ctx, key); done <- err }()
	}
	for range 2 {
		select {
		case <-ready:
		case err := <-done:
			close(release)
			t.Fatalf("early result: %v", err)
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatal("cleanups did not overlap")
		}
	}
	close(release)
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if len(f.writes) != writes || len(f.files["user-a"]) != 3 || !strings.HasSuffix(f.files["user-a"]["sibling-016"].Name, ".bin") {
		t.Fatal("concurrent cleanup lost the survivor or re-uploaded a complete snapshot")
	}
}
