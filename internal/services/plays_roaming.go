package services

import (
	"cmp"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tonyflux/pkp/internal/drive"
)

// Only these fields travel. In particular neither a signed thumbnail URL nor
// an official client's playback event is part of the PKP record. Timestamps
// are Unix nanoseconds in the Go-only signed document, never JS numbers.
type roamingPlay struct {
	FileID    string  `json:"fileId"`
	Name      string  `json:"name"`
	Position  float64 `json:"position"`
	Duration  float64 `json:"duration"`
	PlayedAt  int64   `json:"playedAt"`
	Revision  int64   `json:"revision,omitempty"`
	SeenClear int64   `json:"seenClear,omitempty"`
}

type roamingHistory struct {
	Plays     []roamingPlay `json:"plays,omitempty"`
	ClearedAt int64         `json:"clearedAt,omitempty"`
	playTombstones
}

func (r roamingHistory) equal(b roamingHistory) bool {
	return r.ClearedAt == b.ClearedAt && r.PrunedAt == b.PrunedAt &&
		maps.Equal(r.Forgotten, b.Forgotten) && maps.Equal(r.Archived, b.Archived) && slices.Equal(r.Plays, b.Plays)
}

// Keep deletions even after replay: an old open may still be outstanding.
// Legacy prunedAt lost the IDs. Decode it, but never infer a deletion from
// absence or propagate the cutoff to another device.
type playTombstones struct {
	Forgotten map[string]int64 `json:"forgotten,omitempty"`
	Archived  map[string]int64 `json:"archived,omitempty"`
	PrunedAt  int64            `json:"prunedAt,omitempty"`
}

// 50 HTML-escaped plays + 128 maximum-length IDs fit in 210 KiB. Spend
// another 40 KiB on older exact IDs, leaving room for preferences and AEAD.
const (
	maxForgotten     = 128
	maxArchived      = 1024
	maxArchivedBytes = 40 << 10
	markOverhead     = 24 // two quotes, colon, 19-digit timestamp, comma and spare
)

func (m playTombstones) forgottenAt(id string) int64 {
	return max(m.Forgotten[id], m.Archived[id])
}

func (m *playTombstones) forget(id string, at int64) {
	if m.Forgotten == nil {
		m.Forgotten = make(map[string]int64)
	}
	m.Forgotten[id] = max(at, m.Forgotten[id])
}

func (m *playTombstones) collect(src playTombstones, cutoff int64) {
	for _, marks := range []map[string]int64{src.Forgotten, src.Archived} {
		for id, at := range marks {
			if at > cutoff {
				m.forget(id, at)
			}
		}
	}
}

// Keep a deterministic newest-first prefix, including timestamp ties. Beyond
// this window an offline copy can resurface; never delete an unrelated play.
func (m *playTombstones) compact() {
	for id, at := range m.Archived {
		m.forget(id, at)
	}
	m.Archived = nil
	if len(m.Forgotten) <= maxForgotten {
		return
	}
	ids := slices.SortedFunc(maps.Keys(m.Forgotten), func(a, b string) int {
		return cmp.Or(cmp.Compare(m.Forgotten[b], m.Forgotten[a]), cmp.Compare(a, b))
	})
	older := ids[maxForgotten:min(len(ids), maxForgotten+maxArchived)]
	remaining := maxArchivedBytes
	for i, id := range older {
		remaining -= len(id) + markOverhead
		if remaining < 0 {
			older = older[:i]
			break
		}
	}
	all := m.Forgotten
	m.Forgotten = make(map[string]int64, maxForgotten)
	for _, id := range ids[:maxForgotten] {
		m.Forgotten[id] = all[id]
	}
	m.Archived = make(map[string]int64, len(older))
	for _, id := range older {
		m.Archived[id] = all[id]
	}
}

func playNanos(stamp string) int64 {
	if stamp == "" {
		return 0
	}
	t := playedAt(stamp)
	if t.IsZero() {
		return 0
	}
	return t.UnixNano()
}

func playStamp(at int64) string {
	if at == 0 {
		return ""
	}
	return time.Unix(0, at).UTC().Format(time.RFC3339Nano)
}

// Old files and signed snapshots used PlayedAt for both clocks. Keep the
// legacy representation whenever the logical clock doesn't run ahead.
func (r *playRecord) revision() int64 {
	if r.Revision != 0 {
		return r.Revision
	}
	return playNanos(r.PlayedAt)
}

func (p roamingPlay) revision() int64 {
	return cmp.Or(p.Revision, p.PlayedAt)
}

// Keep ordinary plays readable by older decoders. Only a clock behind the
// clear needs to prove which clear the writer had actually observed.
func observedClear(played, cutoff int64) int64 {
	if played <= cutoff {
		return cutoff
	}
	return 0
}

// A confirmed play must sort ahead of every observed write, even when a
// faster device filled all 50 slots. Exact tombstones preserve this clock
// across a clear without raising the cutoff for unknown files.
func (l *playLog) stampLocked(rec *playRecord, at time.Time) {
	cutoff := playNanos(l.cleared)
	previous := cutoff
	latest := time.Now().Add(24 * time.Hour).UnixNano()
	for i := range l.records {
		if t := l.records[i].revision(); t <= latest {
			previous = max(previous, t)
		}
	}
	for _, marks := range []map[string]int64{l.Forgotten, l.Archived} {
		for _, t := range marks {
			previous = max(previous, t)
		}
	}
	nanos := at.UnixNano()
	rec.PlayedAt = playStamp(nanos)
	rec.SeenClear = observedClear(nanos, cutoff)
	rec.Revision, rec.observed = 0, 0
	if previous >= nanos {
		rec.Revision = previous + 1
	}
}

func roamingName(name string) bool {
	if len(name) > 1024 || !utf8.ValidString(name) || invalidName(name) || strings.Contains(name, `\`) {
		return false
	}
	// Go JSON escapes <, > and & as six bytes; other allowed characters
	// need at most twice their UTF-8 length (including line separators).
	return len(name) <= 512 || 2*len(name)+4*(strings.Count(name, "<")+strings.Count(name, ">")+strings.Count(name, "&")) <= 3072
}

func playSeconds(s float64) bool {
	// Duration is sometimes unknown on open, or a little shorter than EOF.
	return s >= 0 && s <= 365*24*60*60
}

func (p roamingPlay) validProgress(latest int64) bool {
	revision := p.revision()
	return p.PlayedAt > 0 && p.PlayedAt <= revision && revision <= latest && drive.ValidShareID(p.FileID) &&
		playSeconds(p.Position) && playSeconds(p.Duration)
}

func (p roamingPlay) validProof(cutoff int64) bool {
	return p.SeenClear == 0 || p.SeenClear == cutoff && p.PlayedAt <= cutoff && p.Revision > cutoff
}

func (r roamingHistory) valid() bool {
	latest := time.Now().Add(24 * time.Hour).UnixNano()
	if len(r.Plays) > maxPlays || len(r.Forgotten) > maxForgotten || len(r.Archived) > maxArchived ||
		r.ClearedAt < 0 || r.ClearedAt > latest || r.PrunedAt < 0 || r.PrunedAt > latest {
		return false
	}
	for id, at := range r.Forgotten {
		if !drive.ValidShareID(id) || at <= r.ClearedAt || at > latest {
			return false
		}
	}
	remaining := maxArchivedBytes
	for id, at := range r.Archived {
		remaining -= len(id) + markOverhead
		if remaining < 0 || !drive.ValidShareID(id) || r.Forgotten[id] != 0 || at <= r.ClearedAt || at > latest {
			return false
		}
	}
	seen := make(map[string]bool, len(r.Plays))
	for i, p := range r.Plays {
		// Legacy writers could include a covered play with an inflated
		// revision. Accept the document; merge will discard only that row.
		if !p.validProgress(latest) || !roamingName(p.Name) || seen[p.FileID] ||
			p.revision() <= max(r.ClearedAt, r.forgottenAt(p.FileID)) ||
			!p.validProof(r.ClearedAt) ||
			i > 0 && compareRoamingPlay(r.Plays[i-1], p) >= 0 {
			return false
		}
		seen[p.FileID] = true
	}
	return true
}

// Stable tie-breakers make simultaneous saves converge, including a seek
// backwards. Only equal timestamps are resolved by position.
func compareRoamingPlay(a, b roamingPlay) int {
	return cmp.Or(cmp.Compare(b.revision(), a.revision()), cmp.Compare(a.FileID, b.FileID),
		cmp.Compare(b.PlayedAt, a.PlayedAt), cmp.Compare(b.Position, a.Position), cmp.Compare(b.Duration, a.Duration),
		cmp.Compare(a.Name, b.Name), cmp.Compare(b.Revision, a.Revision), cmp.Compare(b.SeenClear, a.SeenClear))
}

func (p roamingPlay) deleted(cutoff, forgotten int64) bool {
	return p.PlayedAt <= cutoff && p.SeenClear < cutoff || forgotten > 0 && p.revision() <= forgotten
}

// Only new deletions can revoke an open. Before commit, a global clear
// compares with the request time; an exact mark must cover the same-file
// revision it saw as well. A committed handle uses the real sample time
// for a clear, never the account-wide logical revision.
func (r roamingHistory) revokes(rec *playRecord, prior roamingHistory) bool {
	mark := r.forgottenAt(rec.FileID)
	return r.ClearedAt > prior.ClearedAt && playNanos(rec.PlayedAt) <= r.ClearedAt ||
		mark > max(prior.ClearedAt, prior.forgottenAt(rec.FileID)) && max(rec.revision(), rec.observed) <= mark
}

func (l *playLog) roamingSnapshot() roamingHistory {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.roamingLocked()
	r.Forgotten = maps.Clone(l.Forgotten)
	r.Archived = maps.Clone(l.Archived)
	return r
}

func (rec *playRecord) roamingPlay() roamingPlay {
	return roamingPlay{rec.FileID, rec.Name, rec.Position, rec.Duration, playNanos(rec.PlayedAt), rec.Revision, rec.SeenClear}
}

func (l *playLog) roamingLocked() roamingHistory {
	r := roamingHistory{ClearedAt: playNanos(l.cleared), playTombstones: l.playTombstones}
	latest := time.Now().Add(24 * time.Hour).UnixNano()
	for _, rec := range l.records {
		p := rec.roamingPlay()
		if !p.validProgress(latest) || p.deleted(r.ClearedAt, r.forgottenAt(p.FileID)) {
			continue
		}
		if !roamingName(p.Name) {
			p.Name = p.FileID
		}
		if r.Plays == nil {
			r.Plays = make([]roamingPlay, 0, len(l.records))
		}
		r.Plays = append(r.Plays, p)
	}
	slices.SortFunc(r.Plays, compareRoamingPlay)
	r.Plays = r.Plays[:min(len(r.Plays), maxPlays)]
	return r
}

// Both inputs are normalized newest-first snapshots. Merge into fresh
// storage: a snapshot may still belong to a pending upload or the live log.
func mergeRoamingHistory(a, b roamingHistory) roamingHistory {
	r := roamingHistory{ClearedAt: max(a.ClearedAt, b.ClearedAt)}
	r.collect(a.playTombstones, r.ClearedAt)
	r.collect(b.playTombstones, r.ClearedAt)
	r.compact()
	capacity := min(maxPlays, len(a.Plays)+len(b.Plays))
	seen := make(map[string]bool, capacity)
	left, right := a.Plays, b.Plays
	for len(r.Plays) < maxPlays && len(left)+len(right) > 0 {
		var p roamingPlay
		if len(right) == 0 || len(left) != 0 && compareRoamingPlay(left[0], right[0]) <= 0 {
			p, left = left[0], left[1:]
		} else {
			p, right = right[0], right[1:]
		}
		if seen[p.FileID] || p.deleted(r.ClearedAt, max(a.forgottenAt(p.FileID), b.forgottenAt(p.FileID))) {
			continue
		}
		if r.Plays == nil {
			r.Plays = make([]roamingPlay, 0, capacity)
		}
		r.Plays = append(r.Plays, p)
		seen[p.FileID] = true
	}
	return r
}

func (r roamingHistory) play(id string) roamingPlay {
	for _, p := range r.Plays {
		if p.FileID == id {
			return p
		}
	}
	return roamingPlay{}
}

func (l *playLog) applyRoamingChanges(r roamingHistory) (changed bool, clearedAt string, forgotten []string, err error) {
	if !r.valid() {
		return false, "", nil, errPersonalDrive
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	// Never install an upload's stale copy over progress made in flight.
	local := l.roamingLocked()
	next := mergeRoamingHistory(local, r)
	if local.equal(next) {
		return false, "", nil, nil
	}
	records := make([]playRecord, 0, len(next.Plays))
	for _, p := range next.Plays {
		rec := playRecord{FileID: p.FileID, Name: p.Name, Position: p.Position, Duration: p.Duration, PlayedAt: playStamp(p.PlayedAt), Revision: p.Revision, SeenClear: p.SeenClear}
		if i := l.indexLocked(p.FileID); i >= 0 {
			rec.Thumbnail = l.records[i].Thumbnail
			if p.Name == p.FileID && !roamingName(l.records[i].Name) {
				rec.Name = l.records[i].Name
			}
		}
		records = append(records, rec)
	}
	// A legacy row without a portable ID or timestamp isn't a deletion.
	// Keep it locally unless explicitly removed or displaced by newer plays.
	if len(local.Plays) < len(l.records) {
		for _, rec := range l.records {
			matches := func(p roamingPlay) bool { return p.FileID == rec.FileID }
			if !slices.ContainsFunc(local.Plays, matches) && !slices.ContainsFunc(next.Plays, matches) &&
				!rec.roamingPlay().deleted(next.ClearedAt, next.forgottenAt(rec.FileID)) {
				records = append(records, rec)
			}
		}
		slices.SortStableFunc(records, func(a, b playRecord) int { return cmp.Compare(b.revision(), a.revision()) })
		records = records[:min(maxPlays, len(records))]
	}
	// Compare against the *old* position: a snapshot can contain both the
	// deletion of a prompted position and a subsequent replay of that file.
	for _, marks := range []map[string]int64{r.Forgotten, r.Archived} {
		for id, at := range marks {
			if at <= max(next.ClearedAt, local.forgottenAt(id)) {
				continue
			}
			i := l.indexLocked(id)
			if i >= 0 && l.records[i].revision() > at || i < 0 && next.forgottenAt(id) < at {
				continue // newer replay or already beyond the retention window
			}
			forgotten = append(forgotten, id)
		}
	}
	if err := l.replaceLocked(records, playStamp(next.ClearedAt), next.playTombstones); err != nil {
		return false, "", nil, err
	}
	if next.ClearedAt > local.ClearedAt {
		clearedAt = l.cleared
	}
	// The metadata lookup may still be preparing an open: only its immutable
	// ID and the clocks recorded under mu are safe to inspect here.
	if rec := l.active; rec != nil {
		if r.revokes(rec, local) {
			l.active = nil
		} else if local.play(rec.FileID) != next.play(rec.FileID) {
			// Only movement observed locally after this merge may supersede it.
			l.remoteAt = time.Now()
		}
	}
	for rec := range l.pending {
		if r.revokes(rec, local) {
			delete(l.pending, rec)
		} else if p := next.play(rec.FileID); p.FileID != "" && p != local.play(rec.FileID) {
			l.pending[rec] = true
		}
	}
	slices.Sort(forgotten)
	return true, clearedAt, forgotten, nil
}
