package services

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/index"
)

// The resident column's Continue Watching list is two sources merged: the account's
// cloud play history, which the official clients write, and PKP's own record
// of what it played, kept per account in plays-<device>.json. Opted-in PKP
// devices exchange their own records, never the official play events.

const (
	// maxPlays bounds the local record: the list shows a handful, and a
	// file that fell this far down is not what anyone resumes.
	maxPlays = 50
	// playSaveStep is how far playback moves before the position is
	// written again. Closing the app or opening another file also writes
	// it, so this only bounds what a crash loses.
	playSaveStep = 15.0
	// cloudPlayPage is the first page of cloud history Continue Watching asks for.
	cloudPlayPage = 20
	// historyPage is one page of the playback-history list.
	historyPage = 50
	// historyPages caps how far the full media-library history walks the cloud log.
	historyPages = 4
	// defaultRecentPlays is what RecentPlays returns for a limit of zero.
	defaultRecentPlays = 10
	// playsVersion is bumped when the file's meaning changes.
	playsVersion = 1
)

// RecentPlay is one entry of the Continue Watching list.
type RecentPlay struct {
	FileID    string `json:"fileId"`
	Name      string `json:"name"`
	Thumbnail string `json:"thumbnail"`
	// Position and Duration are in seconds. A position under a few seconds
	// or an unknown (zero) duration means there is no progress to show:
	// the UI lists the file as recently opened.
	Position float64 `json:"position"`
	Duration float64 `json:"duration"`
	// PlayedAt is RFC 3339 UTC: when the file was last watched, by PKP or
	// by another client.
	PlayedAt string `json:"playedAt"`
	// Revision orders PKP progress, not official events. Expose it as an
	// RFC 3339 stamp so the webview can compare it without rounding nanos.
	Revision string `json:"revision,omitempty"`
	// SeenClear is the clear a slow-clock device replayed after, if its
	// real playback time alone would still be covered by that clear.
	SeenClear string `json:"seenClear,omitempty"`
	// Available is false when the file is known to be gone or in the
	// recycle bin; the UI then offers only Remove.
	Available bool `json:"available"`
	// Local is true when PKP holds its own record of the play, which is
	// what ForgetPlay removes. An entry only the cloud knows cannot be
	// removed from here.
	Local bool `json:"local"`
}

func (p RecentPlay) orderTime() time.Time {
	return playedAt(cmp.Or(p.Revision, p.PlayedAt))
}

// PlayHistoryPage is one cloud history page merged with current local records.
type PlayHistoryPage struct {
	Account       string       `json:"account"`
	Plays         []RecentPlay `json:"plays"`
	NextPageToken string       `json:"nextPageToken"`
	// UnavailableIDs reserves gone files so older pages cannot revive them.
	UnavailableIDs []string `json:"unavailableIds"`
}

// playRecord is one video PKP played, as plays-<device>.json keeps it.
type playRecord struct {
	FileID        string  `json:"fileId"`
	Name          string  `json:"name"`
	Thumbnail     string  `json:"thumbnail"`
	Position      float64 `json:"position"`
	Duration      float64 `json:"duration"`
	PlayedAt      string  `json:"playedAt"`
	Revision      int64   `json:"revision,omitempty"`
	SeenClear     int64   `json:"seenClear,omitempty"`
	observed      int64   // same-file revision seen before lookup; only on uncommitted handles
	deferredStart float64 // immutable after activation; progress arrived during lookup
}

type playsFile struct {
	Version   int          `json:"version"`
	Plays     []playRecord `json:"plays"`
	ClearedAt string       `json:"clearedAt,omitempty"`
	playTombstones
}

// playLog is one account's local play record, newest first. Every change is
// written through at once: changes come at most every playSaveStep of
// playback, and the file is a few kilobytes.
type playLog struct {
	// path is "" without a config dir: the record lives in memory only.
	path string
	log  *slog.Logger

	mu      sync.Mutex
	records []playRecord
	// Each open owns a distinct record, even when replaying the same file.
	// A deletion revokes both outstanding link lookups and delayed saves.
	pending    map[*playRecord]bool // true if sync replaced this file's progress during lookup
	active     *playRecord
	lastSample time.Time
	remoteAt   time.Time // local observation time, not the other device's clock
	// Older official events stay on the server; they are not shown here.
	cleared string
	playTombstones
}

// openPlayLog restores the record at path. A file that cannot be read is
// moved aside rather than overwritten, as the upload journal does.
func openPlayLog(path string, log *slog.Logger) *playLog {
	l := &playLog{path: path, log: log}
	if path == "" {
		return l
	}
	f, err := readPlays(path)
	if err != nil {
		log.Warn("drive: play record unreadable, starting empty", "path", path, "error", err)
		if err := os.Rename(path, path+".bad"); err != nil {
			log.Warn("drive: could not move the unreadable play record aside", "error", err)
		}
	}
	l.records, l.cleared, l.playTombstones = f.Plays, f.ClearedAt, f.playTombstones
	l.PrunedAt = 0 // legacy compaction retained no file identities
	return l
}

func readPlays(path string) (playsFile, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return playsFile{}, nil
	}
	if err != nil {
		return playsFile{}, err
	}
	var f playsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return playsFile{}, err
	}
	if f.Version != playsVersion {
		return playsFile{}, fmt.Errorf("plays version %d is not %d", f.Version, playsVersion)
	}
	// Old builds truncated play times (but not clears) to whole seconds.
	// Preserve that replay without treating unrelated logical clocks as proof.
	cutoff := playNanos(f.ClearedAt)
	whole := cutoff - cutoff%int64(time.Second)
	kept := f.Plays[:0]
	for _, rec := range f.Plays {
		forgotten := f.forgottenAt(rec.FileID)
		if cutoff > 0 || forgotten > 0 || rec.SeenClear != 0 {
			p := rec.roamingPlay()
			if p.Revision == 0 && p.PlayedAt > 0 && p.PlayedAt == whole {
				p.Revision, p.SeenClear = cutoff+1, cutoff
			} else if !p.validProof(cutoff) {
				p.SeenClear = 0
			}
			if p.deleted(cutoff, forgotten) {
				continue
			}
			rec.Revision, rec.SeenClear = p.Revision, p.SeenClear
		}
		kept = append(kept, rec)
		if len(kept) == maxPlays {
			break
		}
	}
	f.Plays = kept
	return f, nil
}

// list copies the records, newest first.
func (l *playLog) list() []playRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records)
}

// Reserve before looking up links, without displacing the still-playing file.
func (l *playLog) beginOpen(fileID string) *playRecord {
	l.mu.Lock()
	// A reservation observes the current play, but isn't a new write. A
	// tombstone covering that exact revision must still revoke this open.
	rec := &playRecord{FileID: fileID, PlayedAt: playStamp(time.Now().UnixNano())}
	if i := l.indexLocked(fileID); i >= 0 {
		rec.observed = l.records[i].revision()
	}
	if l.pending == nil {
		l.pending = make(map[*playRecord]bool)
	}
	l.pending[rec] = false
	l.mu.Unlock()
	return rec
}

func (l *playLog) releaseOpen(rec *playRecord) {
	l.mu.Lock()
	delete(l.pending, rec)
	l.mu.Unlock()
}

// Called in native load order, after the outgoing file's final save. A
// provisional open may save later, but must not replace cloud progress now.
func (l *playLog) activate(rec *playRecord, fallback bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	superseded, ok := l.pending[rec]
	if !ok {
		return nil
	}
	l.active = rec
	l.lastSample, l.remoteAt = time.Time{}, time.Time{}
	if fallback {
		return nil
	}
	// A confirmed zero is a restart. An outdated resume, like an offline
	// fallback, must actually advance or seek before it becomes a new write.
	if superseded && rec.Position > 0 {
		rec.deferredStart = rec.Position
		l.remoteAt = time.Now()
		return nil
	}
	i := l.indexLocked(rec.FileID)
	l.stampLocked(rec, time.Now())
	return l.putLocked(*rec, i)
}

func (l *playLog) indexLocked(fileID string) int {
	return slices.IndexFunc(l.records, func(r playRecord) bool { return r.FileID == fileID })
}

func (l *playLog) putLocked(rec playRecord, i int) error {
	if i < 0 {
		l.records = slices.Insert(l.records, 0, rec)
	} else {
		copy(l.records[1:i+1], l.records[:i])
		l.records[0] = rec
	}
	if len(l.records) > maxPlays {
		l.records = l.records[:maxPlays]
	}
	return l.saveLocked()
}

func (l *playLog) isActive(rec *playRecord) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return rec != nil && l.active == rec
}

// Only motion or a seek observed locally after a remote write can replace it.
// A later pause notification by itself isn't evidence of resumed playback.
func (l *playLog) currentSampleLocked(t playTrack, at time.Time) bool {
	return l.active != nil && t.record == l.active && !at.Before(l.lastSample) &&
		(l.remoteAt.IsZero() || t.lastMotion.After(l.remoteAt))
}

// progress never recreates a forgotten play, including a provisional one.
func (l *playLog) progress(t playTrack, at time.Time) (saved bool, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.currentSampleLocked(t, at) {
		return false, nil
	}
	if at.IsZero() {
		at = time.Now()
	}
	rec := l.active
	i := l.indexLocked(rec.FileID)
	if !at.Equal(l.lastSample) || rec.Position != t.position || t.duration > 0 && rec.Duration != t.duration {
		l.stampLocked(rec, at)
		l.lastSample = at
	}
	rec.Position = t.position
	if t.duration > 0 {
		rec.Duration = t.duration
	}
	err = l.putLocked(*rec, i)
	return err == nil, err
}

// forget drops a file's record; a file without one is not an error.
func (l *playLog) forget(fileID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	i := l.indexLocked(fileID)
	records, marks := l.records, l.playTombstones
	if i >= 0 {
		records = slices.Delete(slices.Clone(records), i, i+1)
	}
	if drive.ValidShareID(fileID) {
		marks.Forgotten = maps.Clone(marks.Forgotten)
		previous := max(playNanos(l.cleared), l.forgottenAt(fileID))
		if i >= 0 {
			previous = max(previous, l.records[i].revision())
		}
		marks.forget(fileID, max(previous+1, time.Now().UnixNano()))
		marks.compact()
	}
	if err := l.replaceLocked(records, l.cleared, marks); err != nil {
		return err
	}
	if l.active != nil && l.active.FileID == fileID {
		l.active = nil
	}
	for rec := range l.pending {
		if rec.FileID == fileID {
			delete(l.pending, rec)
		}
	}
	return nil
}

// snapshot keeps local records and their cloud cutoff from the same moment.
func (l *playLog) snapshot() ([]playRecord, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.records), playedAt(l.cleared)
}

// clear drops every local record and hides cloud events at or before at.
// Files and the cloud log are untouched.
func (l *playLog) clear(at time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	// If another computer's clock is ahead, cover its observed writes
	// without suppressing unrelated plays made after this clear.
	// A second clear on a slower device must supersede the first one's replays.
	cutoff := max(playNanos(l.cleared)+1, at.UnixNano())
	var marks playTombstones
	marks.collect(l.playTombstones, cutoff)
	for _, rec := range l.records {
		if t := rec.revision(); t > cutoff && drive.ValidShareID(rec.FileID) {
			marks.forget(rec.FileID, t)
		}
	}
	marks.compact()
	if err := l.replaceLocked(nil, playStamp(cutoff), marks); err != nil {
		return err
	}
	clear(l.pending)
	l.active = nil
	return nil
}

// Unlike a progress save, a removal or incoming transaction must leave
// both the visible list and all open player handles intact on failure.
func (l *playLog) replaceLocked(records []playRecord, cleared string, marks playTombstones) error {
	old, cutoff, tombstones := l.records, l.cleared, l.playTombstones
	l.records, l.cleared, l.playTombstones = records, cleared, marks
	if err := l.saveLocked(); err != nil {
		l.records, l.cleared, l.playTombstones = old, cutoff, tombstones
		return err
	}
	return nil
}

// saveLocked replaces the file atomically. Caller holds mu. The record in
// memory stands either way; the error says the disk does not have it.
func (l *playLog) saveLocked() error {
	if l.path == "" {
		return nil
	}
	data, err := json.Marshal(playsFile{Version: playsVersion, Plays: l.records, ClearedAt: l.cleared, playTombstones: l.playTombstones})
	if err == nil {
		tmp := l.path + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, l.path)
		}
	}
	if err != nil {
		return i18n.Errorf("无法保存播放记录：%w", err)
	}
	return nil
}

// playTrack follows the drive file mpv is playing well enough to say where
// it was left. PlayerService keeps one under its mu.
type playTrack struct {
	// account is the account the file was opened for, whose play record
	// it belongs in.
	account            string
	fileID             string
	position, duration float64
	record             *playRecord
	sampledAt          time.Time
	lastMotion         time.Time
	paused             bool
	// A fallback is not authoritative until a save step, EOF or an explicit seek.
	fallback bool
	valid    bool
	saved    float64 // fallback start or the last periodic save
}

// observe takes a state snapshot of the file playing as fileID and reports
// whether the position is worth writing: it moved playSaveStep since the
// last write, or playback reached the end.
func (t *playTrack) observe(fileID string, s PlayerState) bool {
	if fileID == "" || fileID != t.fileID || s.Loading || s.Duration <= 0 {
		return false
	}
	if !t.valid && t.record != nil && t.record.deferredStart > 0 {
		t.fallback, t.saved = true, t.record.deferredStart
	}
	if t.fallback && !t.valid {
		// Loading a nonzero start may briefly report zero. Only forward
		// progress from the requested position counts, not the initial jump.
		if s.Error != "" || !s.EOF && (s.Seeking || s.Buffering || s.Position-t.saved < playSaveStep) {
			return false
		}
	}
	// A pause can land beyond the last synced position. Take that sample
	// once; repeated paused refreshes must not move the landing or its time.
	paused := s.Paused && !s.EOF
	if paused && t.paused {
		return false
	}
	if !t.valid || s.Position != t.position {
		t.sampledAt = time.Now()
		if !paused {
			t.lastMotion = t.sampledAt
		}
	}
	t.paused = paused
	t.position, t.duration, t.valid = s.Position, s.Duration, true
	if math.Abs(t.position-t.saved) >= playSaveStep || (s.EOF && t.position != t.saved) {
		t.saved = t.position
		return true
	}
	return false
}

// end takes the last sample for the outgoing file and forgets it.
func (t *playTrack) end() playTrack {
	last := *t
	*t = playTrack{}
	return last
}

// notePlayback is PlayerService's onPlayback: where a drive file was left,
// written into the record of the account it was opened for — never the one
// on screen, which may be another. An account removed meanwhile keeps
// nothing.
func (d *DriveService) notePlayback(track playTrack) {
	if _, err := d.writePlayback(track); err != nil {
		d.log.Warn("drive: could not save where playback was left", "error", err)
	}
}

func (d *DriveService) writePlayback(track playTrack) (bool, error) {
	if !track.valid {
		return false, nil
	}
	s := d.byKey(track.account)
	if s == nil {
		return false, nil
	}
	l := s.playLog()
	if l == nil {
		return false, nil
	}
	saved, err := l.progress(track, track.sampledAt)
	if saved {
		d.emitPersonalPlays(s.key)
	}
	return saved, err
}

func (d *DriveService) emitPersonalPlays(account string) {
	if app := application.Get(); app != nil && !d.shuttingDown() {
		app.Event.Emit("personal:plays", account)
	}
}

// savePlaying writes where the playing file is now; saved is false when
// there is nothing to write. The periodic write may be up to playSaveStep
// behind, so this runs before playback stops for good.
func (d *DriveService) savePlaying() (saved bool, err error) {
	if d.player == nil {
		return false, nil
	}
	return d.writePlayback(d.player.lastPlayed())
}

// SavePlayback writes where the playing video is now into the play record
// of the account it belongs to, before the webview stops it — switching
// accounts pauses playback by default and says the position was kept. saved
// is false when there is nothing to keep: nothing plays, mpv has not
// reported a position yet, a fallback is still provisional, or the video's
// record was removed. An error means the position is only in memory.
func (d *DriveService) SavePlayback() (bool, error) {
	return d.savePlaying()
}

// RecentPlays lists up to limit videos of the account on screen to continue
// watching, newest first: the first page of the account's cloud play
// history merged with PKP's own record. Finished videos are left out. When
// the cloud cannot be reached the local record alone is returned; only
// with neither is it an error.
func (d *DriveService) RecentPlays(limit int) ([]RecentPlay, error) {
	if limit <= 0 {
		limit = defaultRecentPlays
	}
	s, err := d.active()
	if err != nil {
		return nil, err
	}
	plays, err := d.playsOf(s, max(limit, cloudPlayPage), 1)
	if err != nil {
		return nil, err
	}
	plays = slices.DeleteFunc(plays, func(p RecentPlay) bool { return finished(p.Position, p.Duration) })
	if len(plays) > limit {
		plays = plays[:limit]
	}
	return plays, nil
}

// playsOf is every play of account s known to pages of its cloud history
// (page events each) and to PKP's own record, merged and newest first,
// finished ones included. Cloud events at or before a local clear are left
// out. When the cloud cannot be reached the local record alone is returned;
// only with neither is it an error.
func (d *DriveService) playsOf(s *accountSession, page, pages int) ([]RecentPlay, error) {
	plays := s.playLog()
	events, err := d.playEvents(s, page, pages)
	if err != nil {
		if plays == nil {
			return nil, err
		}
		d.log.Warn("drive: cloud play history unavailable, showing local plays only", "error", err)
		events = nil
	}
	merged, _ := d.mergePlaysOf(s, events)
	return merged, nil
}

// mergePlaysOf reads local records after the cloud request so clears and
// playback progress made while it was in flight are kept.
func (d *DriveService) mergePlaysOf(s *accountSession, events []drive.Event) ([]RecentPlay, []drive.Event) {
	var local []playRecord
	var cleared time.Time
	if plays := s.playLog(); plays != nil {
		local, cleared = plays.snapshot()
	}
	if !cleared.IsZero() {
		events = slices.DeleteFunc(events, func(ev drive.Event) bool {
			return !playedAt(ev.UpdatedTime).After(cleared)
		})
	}
	return d.mergePlays(s, events, local), events
}

// playEvents reads up to pages of the cloud play log, newest first. A failure
// of the first page is returned; a later page keeps what already arrived.
func (d *DriveService) playEvents(s *accountSession, page, pages int) ([]drive.Event, error) {
	if pages < 1 {
		pages = 1
	}
	var out []drive.Event
	token := ""
	for i := range pages {
		list, err := callIn(d, s, func(ctx context.Context, client *drive.Client) (*drive.EventList, error) {
			return client.ListEvents(ctx, drive.ListEventsParams{
				Type:          drive.EventTypePlay,
				Limit:         page,
				ThumbnailSize: drive.ThumbnailMedium,
				PageToken:     token,
			})
		})
		if err != nil {
			if i == 0 {
				return nil, err
			}
			d.log.Warn("drive: later cloud play page unavailable", "error", err)
			return out, nil
		}
		if list == nil || len(list.Events) == 0 {
			return out, nil
		}
		out = append(out, list.Events...)
		if list.NextPageToken == "" || list.NextPageToken == token {
			return out, nil
		}
		token = list.NextPageToken
	}
	return out, nil
}

// indexedFile looks a file up in an account's index; ok is false when the
// index has not completed a walk and so cannot say that a file is gone.
func (d *DriveService) indexedFile(s *accountSession, fileID string) (row index.Row, found, ok bool) {
	idx := s.index()
	if idx == nil || !idx.syncer.Ready() {
		return index.Row{}, false, false
	}
	row, found, err := idx.store.Get(fileID)
	if err != nil {
		d.log.Warn("drive: index lookup failed", "file", fileID, "error", err)
		return index.Row{}, false, false
	}
	return row, found, true
}

// mergePlays joins cloud events and local records by file, the newest play
// of each winning, newest first. A cloud event whose file is gone or trashed
// is dropped, and marks a local record of the same file unavailable; a
// local-only record is checked against the index.
func (d *DriveService) mergePlays(s *accountSession, events []drive.Event, local []playRecord) []RecentPlay {
	byID := make(map[string]*RecentPlay, len(events)+len(local))
	gone := map[string]bool{}
	for _, ev := range events {
		if ev.FileID == "" || byID[ev.FileID] != nil || gone[ev.FileID] {
			continue // newest first: a repeat is older
		}
		ref := ev.Reference
		if ref == nil || ref.Trashed {
			gone[ev.FileID] = true
			continue
		}
		position, duration := ev.Played()
		name := cmp.Or(ref.Name, ev.FileName)
		byID[ev.FileID] = &RecentPlay{
			FileID: ev.FileID, Name: name, Thumbnail: ref.ThumbnailLink,
			Position: position, Duration: duration,
			PlayedAt: utcTime(ev.UpdatedTime), Available: true,
		}
	}
	var check []string
	for _, rec := range local {
		if p := byID[rec.FileID]; p != nil {
			p.Local = true
			if playedAt(rec.PlayedAt).After(playedAt(p.PlayedAt)) {
				p.Position = rec.Position
				p.PlayedAt, p.Revision, p.SeenClear = rec.stamps()
				if rec.Duration > 0 {
					p.Duration = rec.Duration
				}
			}
			continue
		}
		p := &RecentPlay{
			FileID: rec.FileID, Name: rec.Name, Thumbnail: rec.Thumbnail,
			Position: rec.Position, Duration: rec.Duration,
			Available: !gone[rec.FileID], Local: true,
		}
		p.PlayedAt, p.Revision, p.SeenClear = rec.stamps()
		if p.Available {
			check = append(check, rec.FileID)
		}
		byID[rec.FileID] = p
	}
	if len(check) != 0 {
		d.refreshLocalPlays(s, check, byID)
	}

	out := make([]RecentPlay, 0, len(byID))
	for _, p := range byID {
		out = append(out, *p)
	}
	slices.SortFunc(out, func(a, b RecentPlay) int {
		if c := b.orderTime().Compare(a.orderTime()); c != 0 {
			return c
		}
		return cmp.Compare(a.FileID, b.FileID)
	})
	return out
}

// Verify local-only plays in one batch. A failed or incomplete index isn't
// evidence of deletion, and must not override cloud events.
func (d *DriveService) refreshLocalPlays(s *accountSession, ids []string, plays map[string]*RecentPlay) {
	idx := s.index()
	if idx == nil || !idx.syncer.Ready() {
		return
	}
	rows, err := idx.store.Rows(ids)
	if err != nil {
		d.log.Warn("drive: play history lookup failed", "error", err)
		return
	}
	for _, id := range ids {
		plays[id].Available = false
	}
	for i := range rows {
		row := &rows[i]
		if row.Trashed {
			continue
		}
		p := plays[row.ID]
		p.Available = true
		p.Name = cmp.Or(row.Name, p.Name)
		p.Thumbnail = cmp.Or(row.ThumbnailLink, p.Thumbnail)
	}
}

func (r *playRecord) stamps() (played, revision, seenClear string) {
	played = utcTime(r.PlayedAt)
	return played, cmp.Or(playStamp(r.Revision), played), playStamp(r.SeenClear)
}

// finished says a video was watched to the end, credits included.
func finished(position, duration float64) bool {
	return duration > 0 && (position >= 0.98*duration || duration-position <= 10)
}

// playedAt parses an RFC 3339 stamp; the zero time sorts an unreadable one
// last.
func playedAt(stamp string) time.Time {
	t, _ := time.Parse(time.RFC3339, stamp)
	return t
}

// utcTime renders a stamp in UTC so cloud (+08:00) and local times read
// alike; one that does not parse is passed through.
func utcTime(stamp string) string {
	t, err := time.Parse(time.RFC3339, stamp)
	if err != nil {
		return stamp
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// ForgetPlay removes PKP's own record of a file from the Continue Watching list of
// the account on screen. A play the cloud history holds stays there.
func (d *DriveService) ForgetPlay(fileID string) error {
	s, err := d.active()
	if err != nil {
		return err
	}
	l := s.playLog()
	if l == nil {
		return drive.ErrNoCredentials
	}
	if err := l.forget(fileID); err != nil {
		return err
	}
	d.emitPersonalPlays(s.key)
	return nil
}

// LocalPlayHistory returns this account's local records, finished plays included,
// with current indexed availability and without contacting the cloud.
func (d *DriveService) LocalPlayHistory(account string) ([]RecentPlay, error) {
	if account == "" {
		return nil, errNoSuchAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return nil, err
	}
	plays, _ := d.mergePlaysOf(s, nil)
	return plays, nil
}

// LocalPlaybackPosition resolves a resume point without contacting the cloud.
func (d *DriveService) LocalPlaybackPosition(account, fileID string) (*RecentPlay, error) {
	s := d.byKey(account)
	if s == nil || account == "" {
		return nil, errNoSuchAccount
	}
	return d.playbackPosition(s, fileID, nil), nil
}

// PlaybackPosition returns the latest known play for an explicit account and
// file, including finished plays. Cloud history is bounded to historyPages;
// a cloud error or incomplete scan is returned rather than mistaking history for none.
func (d *DriveService) PlaybackPosition(account, fileID string) (*RecentPlay, error) {
	if account == "" {
		return nil, errNoSuchAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return nil, err
	}
	var events []drive.Event
	token := ""
	for range historyPages {
		list, err := callIn(d, s, func(ctx context.Context, client *drive.Client) (*drive.EventList, error) {
			return client.ListEvents(ctx, drive.ListEventsParams{
				Type: drive.EventTypePlay, Limit: historyPage,
				ThumbnailSize: drive.ThumbnailMedium, PageToken: token,
			})
		})
		if err != nil {
			return nil, err
		}
		// An empty filtered page can still point to older progress.
		var cleared time.Time
		if plays := s.playLog(); plays != nil {
			plays.mu.Lock()
			cleared = playedAt(plays.cleared)
			plays.mu.Unlock()
		}
		found := false
		for _, event := range list.Events {
			if !cleared.IsZero() && !playedAt(event.UpdatedTime).After(cleared) {
				found = true
				break
			}
			if event.FileID == fileID {
				events = append(events, event)
				found = true
				break
			}
		}
		if found || list.NextPageToken == "" {
			token = ""
			break
		}
		if list.NextPageToken == token {
			return nil, i18n.New("播放记录尚未完全读取")
		}
		token = list.NextPageToken
	}
	if len(events) == 0 && token != "" {
		return nil, i18n.New("播放记录尚未完全读取")
	}
	return d.playbackPosition(s, fileID, events), nil
}

// Read only the requested file, after the official lookup. Check the live
// handle, local record and clear cutoff under the same lock.
func (d *DriveService) playbackPosition(s *accountSession, fileID string, events []drive.Event) *RecentPlay {
	var track playTrack
	var local []playRecord
	if l := s.playLog(); l != nil {
		if d.player != nil {
			track = d.player.lastPlayed()
		}
		l.mu.Lock()
		if len(events) > 0 && l.cleared != "" && !playedAt(events[0].UpdatedTime).After(playedAt(l.cleared)) {
			events = nil
		}
		live := track.valid && track.account == s.key && track.fileID == fileID && l.currentSampleLocked(track, track.sampledAt)
		if i := l.indexLocked(fileID); i >= 0 {
			local = []playRecord{l.records[i]}
		} else if live {
			// A seek can confirm a provisional open before the first save.
			local = []playRecord{*l.active}
		}
		cleared := l.cleared
		l.mu.Unlock()
		if live {
			// Compare even unsaved movement to official progress by its real
			// sample time, not the previous (possibly fast-clock) PKP row.
			rec := &local[0]
			rec.Position, rec.Duration = track.position, track.duration
			if !track.sampledAt.IsZero() {
				at := track.sampledAt.UnixNano()
				rec.SeenClear = observedClear(at, playNanos(cleared))
				rec.Revision = max(rec.revision(), at, rec.SeenClear+1)
				rec.PlayedAt = playStamp(at)
			}
		}
	}
	plays := d.mergePlays(s, events, local)
	if len(plays) == 0 {
		return nil
	}
	return &plays[0]
}

// PlayHistoryPage reads one cloud page for an explicit account and merges the
// latest local records. Cloud errors are returned so callers can keep their
// local snapshot visible while reporting a background sync failure.
func (d *DriveService) PlayHistoryPage(account, pageToken string) (PlayHistoryPage, error) {
	page := PlayHistoryPage{Account: account}
	if account == "" {
		return page, errNoSuchAccount
	}
	s, err := d.sessionFor(account)
	if err != nil {
		return page, err
	}
	list, err := callIn(d, s, func(ctx context.Context, client *drive.Client) (*drive.EventList, error) {
		return client.ListEvents(ctx, drive.ListEventsParams{
			Type:          drive.EventTypePlay,
			Limit:         historyPage,
			ThumbnailSize: drive.ThumbnailMedium,
			PageToken:     pageToken,
		})
	})
	if err != nil {
		return page, err
	}
	var events []drive.Event
	if list != nil {
		events = list.Events
		page.NextPageToken = list.NextPageToken
	}
	page.Plays, events = d.mergePlaysOf(s, events)
	seen := make(map[string]bool, len(events))
	for _, ev := range events {
		if ev.FileID == "" || seen[ev.FileID] {
			continue
		}
		seen[ev.FileID] = true
		if ev.Reference == nil || ev.Reference.Trashed {
			page.UnavailableIDs = append(page.UnavailableIDs, ev.FileID)
		}
	}
	return page, nil
}

// ClearPlays forgets PKP's play record of the account on screen and hides
// older cloud play events here and on opted-in PKP devices. Files and the
// cloud log other clients read are left as they are.
func (d *DriveService) ClearPlays() error {
	s, err := d.active()
	if err != nil {
		return err
	}
	l := s.playLog()
	if l == nil {
		return drive.ErrNoCredentials
	}
	if err := l.clear(time.Now()); err != nil {
		return err
	}
	d.emitPersonalPlays(s.key)
	return nil
}
