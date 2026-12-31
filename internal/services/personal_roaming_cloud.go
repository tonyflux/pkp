package services

import (
	"bytes"
	"cmp"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/i18n"
)

var errRoamingRecovery = i18n.New("云端同步记录较多，尚未完成同步。请在网络稳定时点击“立即同步”，并保持 PKP 运行。")

// Manual backups have their own immutable files and Worker pointer. Automatic
// snapshots live entirely in PikPak. A writer replaces only the inputs it
// actually merged, so simultaneous writers leave siblings, not lost updates.
const (
	roamingLimit    = 256 << 10
	roamingBatch    = 64
	roamingParallel = 4
	// Bound a pathological directory without charging repeated copies for
	// the same plays and marks. Overflow never authorizes a partial write.
	maxRoamingFiles      = 8192
	maxRoamingCandidates = 256 * maxPlays
	maxRoamingMarks      = 256 * (maxForgotten + maxArchived)
)

type roamingValue struct {
	Value string `json:"value"`
	Time  int64  `json:"time"`
}

type roamingSnapshot struct {
	Values  map[string]roamingValue `json:"values"`
	History roamingHistory          `json:"history"`
}

func (r roamingSnapshot) merge(values map[string]roamingValue) {
	for k, v := range values {
		old := r.Values[k]
		if v.Time > old.Time || v.Time == old.Time && v.Value > old.Value {
			r.Values[k] = v
		}
	}
}

func (r roamingSnapshot) valid() bool {
	if !r.History.valid() || !validRoamingFields(r.Values) {
		return false
	}
	latest := time.Now().Add(24 * time.Hour).UnixNano()
	for k, v := range r.Values {
		if v.Time <= 0 || v.Time > latest || !validRoamingValue(k, v.Value) {
			return false
		}
	}
	return true
}

func (r roamingSnapshot) equal(other roamingSnapshot) bool {
	return maps.Equal(r.Values, other.Values) && r.History.equal(other.History)
}

// A lost/replaced login must never cause deletion of the old identity's files.
func roamingPrefix(publicKey string) string { return "roaming-v1-" + publicKey[:32] + "-" }

func (p *personalOp) listRoaming(ctx context.Context) (*drive.File, error) {
	pin := p.s.record().PersonalLogin
	if !personalHex(pin, 32) {
		return nil, errPersonalOff
	}
	prefix := roamingPrefix(pin)
	var login *drive.File
	seen := make(map[string]bool)
	err := p.walkCloud(ctx, p.folder, func(f *drive.File) error {
		switch {
		case f.Name == personalLoginFile:
			if login != nil || seen[f.ID] || p.validate(f, p.folder, personalLoginFile) != nil {
				// Even on a fresh session the old signing key is no longer trusted.
				return errLoginConflict
			}
			login = listedCloudFile(f)
			return nil
		case strings.HasPrefix(f.Name, prefix) && strings.HasSuffix(f.Name, ".bin") && personalHex(strings.TrimSuffix(f.Name[len(prefix):], ".bin"), 16):
			if len(p.roamingFiles) >= maxRoamingFiles || f.Kind != drive.KindFile || f.Phase != drive.PhaseComplete {
				return errPersonalDrive
			}
			if login != nil && f.ID == login.ID {
				return errLoginConflict
			}
			p.roamingFiles = append(p.roamingFiles, listedCloudFile(f))
		default:
			return nil
		}
		if seen[f.ID] || seen[f.Name] {
			return errCloudConflict
		}
		seen[f.ID], seen[f.Name] = true, true
		return p.validate(f, p.folder, f.Name)
	})
	// Concurrent compaction must pick the same survivor regardless of list order.
	slices.SortFunc(p.roamingFiles, func(a, b *drive.File) int { return cmp.Compare(a.Name, b.Name) })
	return login, err
}

func (p *personalOp) roamingCipher() (cipher.AEAD, error) {
	key, err := hkdf.Key(sha256.New, p.key.Seed(), nil, "pkp-roaming-v1", 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func (p *personalOp) roamingFile(ctx context.Context, f *drive.File, usage drive.Usage) (*drive.File, error) {
	if err := p.live(ctx); err != nil {
		return nil, err
	}
	current, err := p.client.GetFile(ctx, f.ID, drive.GetFileParams{Usage: usage})
	if err != nil {
		return nil, cloudRequest(err)
	}
	if err := p.validate(current, p.folder, f.Name); err != nil {
		return nil, err
	}
	if current.Kind != drive.KindFile || current.ID != f.ID || current.Phase != drive.PhaseComplete || f.Hash != "" && current.Hash != f.Hash {
		return nil, errPersonalDrive
	}
	return current, nil
}

func (p *personalOp) readRoaming(ctx context.Context, aead cipher.AEAD, f *drive.File, source *roamingSource) (roamingSnapshot, error) {
	var doc roamingSnapshot
	current, err := p.roamingFile(ctx, f, drive.UsageFetch)
	if err != nil {
		return doc, err
	}
	// Listings can omit the hash; pin the one returned with the download URL.
	f.Hash = current.Hash
	data, err := p.download(ctx, current)
	if err != nil {
		return doc, err
	}
	source.id, source.name, source.hash = f.ID, f.Name, f.Hash
	if f.Hash == "" {
		source.wire = sha256.Sum256(data)
	}
	raw, err := aead.Open(data[:0], nil, data, []byte(f.Name))
	if err != nil {
		return doc, errPersonalDrive
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&doc) != nil || decoder.Decode(new(any)) != io.EOF || !doc.valid() {
		return roamingSnapshot{}, errPersonalDrive
	}
	return doc, nil
}

// Keep network fan-out bounded and merge in name order, not response order.
func roamingGroup(n int, visit func(int) error) error {
	if n == 1 {
		return visit(0)
	}
	var wg sync.WaitGroup
	var errs [roamingParallel]error
	for i := range n {
		wg.Go(func() { errs[i] = visit(i) })
	}
	wg.Wait()
	for _, err := range errs[:n] {
		if err != nil {
			return err
		}
	}
	return nil
}

// Only an unfinished read survives a request. withPersonal serializes readers;
// the session lock protects handoff and revocation, never network I/O.
type roamingReadCache struct {
	generation    uint64
	folder, login string
	sources       []roamingSource
	cloud         roamingSnapshot
	plays         map[roamingCandidate]roamingPlay
}

// A later clear can invalidate a high-revision play but spare another
// play of the same file. Only collapse rows that survive the same clears.
type roamingCandidate struct {
	id      string
	through int64
}

type roamingSource struct {
	id, name, hash string
	wire           [sha256.Size]byte // exact sealed bytes when PikPak omitted the hash
	snapshot       [sha256.Size]byte // canonical content, independent of name and nonce
}

func (r roamingSnapshot) fingerprint() [sha256.Size]byte {
	if len(r.Values) == 0 {
		r.Values = nil
	}
	// Valid snapshots contain only finite numbers and string-keyed maps.
	raw, _ := json.Marshal(r)
	return sha256.Sum256(raw)
}

func (c *roamingReadCache) matches(p *personalOp) bool {
	if c == nil || c.generation != p.generation || c.folder != p.folder || c.login != p.publicKey() || len(c.sources) > len(p.roamingFiles) {
		return false
	}
	for i, source := range c.sources {
		f := p.roamingFiles[i]
		if source.id != f.ID || source.name != f.Name || f.Hash != "" && source.hash != f.Hash {
			return false
		}
	}
	return true
}

func (c *roamingReadCache) add(doc roamingSnapshot) bool {
	c.cloud.merge(doc.Values)
	h := &c.cloud.History
	h.ClearedAt = max(h.ClearedAt, doc.History.ClearedAt)
	h.collect(doc.History.playTombstones, h.ClearedAt)
	for _, play := range doc.History.Plays {
		key := roamingCandidate{play.FileID, max(play.PlayedAt-1, play.SeenClear)}
		if old, ok := c.plays[key]; !ok || compareRoamingPlay(play, old) < 0 {
			c.plays[key] = play
		}
	}
	return len(c.plays) <= maxRoamingCandidates && len(h.Forgotten) <= maxRoamingMarks
}

func (p *personalOp) readRoamingCloud(ctx context.Context, box cipher.AEAD) (*roamingReadCache, error) {
	p.s.mu.Lock()
	c := p.s.roamingRead
	p.s.roamingRead = nil
	p.s.mu.Unlock()
	files := p.roamingFiles
	if len(files) <= 1 {
		c = &roamingReadCache{}
		if len(files) == 0 {
			return c, nil
		}
		c.sources = make([]roamingSource, 1)
		var err error
		c.cloud, err = p.readRoaming(ctx, box, files[0], &c.sources[0])
		return c, err
	}
	if !c.matches(p) {
		c = &roamingReadCache{generation: p.generation, folder: p.folder, login: p.publicKey(),
			cloud: roamingSnapshot{Values: make(map[string]roamingValue, roamingFieldCount)}, plays: make(map[roamingCandidate]roamingPlay)}
	}
	reused := len(c.sources)
	deadline, timed := ctx.Deadline()
	stop := deadline.Add(-2 * (time.Until(deadline) / 3))
	limit := len(files)
	if !p.recoverRoaming {
		limit = min(limit, reused+roamingBatch)
	}
	var err error
	for len(c.sources) < limit {
		base := len(c.sources)
		n := min(roamingParallel, limit-base)
		var docs [roamingParallel]roamingSnapshot
		var sources [roamingParallel]roamingSource
		err = roamingGroup(n, func(i int) error {
			doc, err := p.readRoaming(ctx, box, files[base+i], &sources[i])
			docs[i] = doc
			return err
		})
		if err != nil {
			break
		}
		for i, doc := range docs[:n] {
			if !c.add(doc) {
				return nil, errPersonalDrive
			}
			sources[i].snapshot = doc.fingerprint()
		}
		c.sources = append(c.sources, sources[:n]...)
		if timed && time.Now().After(stop) {
			break
		}
	}
	if len(c.sources) == len(files) {
		// Recheck every cached input in one request. A deadline can keep the
		// union for another full check; a mismatch must discard it entirely.
		err = p.verifyReusedRoaming(ctx, c.sources[:reused])
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
	} else if err == nil {
		err = errRoamingRecovery
	}
	if err != nil {
		// No checkpoint, defaults or local acknowledgement until *all*
		// deletes have been seen. A restart just rereads the originals.
		p.s.mu.Lock()
		if ctx.Err() != context.Canceled && p.s.cloudGeneration == p.generation && p.s.rec.Roaming {
			p.s.roamingRead = c
		}
		p.s.mu.Unlock()
		return nil, err
	}
	// Keep the untruncated union for mergeRoamingHistory: it checks both
	// inputs' full deletion sets before selecting the newest maxPlays.
	c.cloud.History.Plays = slices.SortedFunc(maps.Values(c.plays), compareRoamingPlay)
	return c, nil
}

func (p *personalOp) exchangeRoaming(ctx context.Context, values map[string]string, edits map[string]roamingValue, history roamingHistory) (out roamingSnapshot, err error) {
	if len(p.roamingFiles) > 1 {
		defer func() {
			if errors.Is(err, context.DeadlineExceeded) {
				err = errRoamingRecovery
			}
		}()
	}
	box, err := p.roamingCipher()
	if err != nil {
		return roamingSnapshot{}, err
	}
	p.docLimit = roamingLimit
	c, err := p.readRoamingCloud(ctx, box)
	if err != nil {
		return roamingSnapshot{}, err
	}
	files, sources := p.roamingFiles, c.sources
	out = roamingSnapshot{Values: c.cloud.Values, History: mergeRoamingHistory(c.cloud.History, history)}
	if len(edits) != 0 || values != nil && len(out.Values) < roamingFieldCount {
		out.Values = make(map[string]roamingValue, roamingFieldCount)
		maps.Copy(out.Values, c.cloud.Values)
	}
	for k, v := range values {
		if _, ok := out.Values[k]; !ok {
			out.Values[k] = roamingValue{v, 1}
		}
	}
	out.merge(edits)
	if !out.valid() || values != nil && len(out.Values) != roamingFieldCount {
		return out, errPersonalDrive
	}
	if (p.exiting || len(files) <= 1) && out.equal(c.cloud) {
		return out, nil
	}
	// The quit deadline only needs a verified new snapshot, not a full
	// root scan and deletion. Normal sync will merge these siblings.
	if p.exiting {
		files, sources = nil, nil
	}
	if len(files) != 0 {
		if err := p.confirmRoot(ctx, p.folder); err != nil {
			return out, loginError(err)
		}
	}
	if len(files) > 1 {
		// Finish a failed cleanup before publishing more edits, but only
		// if no local removal promotes an older play missing from the survivor.
		prior := roamingSnapshot{Values: c.cloud.Values, History: mergeRoamingHistory(c.cloud.History, roamingHistory{})}
		digest := prior.fingerprint()
		for i := len(files) - 1; i >= 0; i-- {
			if sources[i].snapshot != digest {
				continue
			}
			if !mergeRoamingHistory(prior.History, history).equal(out.History) {
				break
			}
			// Greatest matching name wins independently of listing order.
			if err := p.retireRoaming(ctx, files, sources, files[i], sources[i].wire); err != nil {
				return out, err
			}
			if out.equal(prior) {
				return out, nil
			}
			files, sources = files[i:i+1], sources[i:i+1]
			break
		}
	}
	raw, err := json.Marshal(out)
	if err != nil || len(raw)+box.Overhead() > roamingLimit {
		return out, errPersonalDrive
	}
	name := roamingPrefix(p.publicKey()) + randomLocalID() + ".bin"
	data := box.Seal(nil, nil, raw, []byte(name))
	keep, err := p.publish(ctx, name, data)
	if err != nil {
		return out, err
	}
	// Even a first publication must prove its identity before acknowledgement.
	var wire [sha256.Size]byte
	if keep.Hash == "" {
		wire = sha256.Sum256(data)
	}
	return out, p.retireRoaming(ctx, files, sources, keep, wire)
}

// matches already checked hashes present in the current listing. For omitted
// ones, confirm the pinned GetFile hash or compare the sealed bytes again.
func (p *personalOp) verifyReusedRoaming(ctx context.Context, sources []roamingSource) error {
	var batch [roamingParallel]int
	for next := 0; next < len(sources); {
		n := 0
		for ; next < len(sources) && n < len(batch); next++ {
			if p.roamingFiles[next].Hash == "" {
				batch[n] = next
				n++
			}
		}
		if n == 0 {
			break
		}
		err := roamingGroup(n, func(i int) error {
			j := batch[i]
			f := p.roamingFiles[j]
			f.Hash = sources[j].hash
			return p.verifyRoaming(ctx, f, sources[j].wire)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// A file without a server hash may have changed between read windows.
func (p *personalOp) verifyRoaming(ctx context.Context, f *drive.File, wire [sha256.Size]byte) error {
	if f.Hash != "" {
		_, err := p.roamingFile(ctx, f, "")
		return err
	}
	current, err := p.roamingFile(ctx, f, drive.UsageFetch)
	if err != nil {
		return err
	}
	data, err := p.download(ctx, current)
	if err != nil {
		return err
	}
	if sha256.Sum256(data) != wire {
		return errPersonalDrive
	}
	f.Hash = current.Hash
	return nil
}

// Re-check immutable IDs and their location immediately before trashing. A
// moved file is no longer ours. A failed cleanup leaves mergeable siblings.
func (p *personalOp) retireRoaming(ctx context.Context, files []*drive.File, sources []roamingSource, keep *drive.File, wire [sha256.Size]byte) error {
	// Manual recovery may drain more than one batch. Each batch independently
	// checks the survivor and its inputs just before deletion.
	for p.recoverRoaming && len(files) > roamingBatch {
		if err := p.retireRoamingBatch(ctx, files[:roamingBatch], sources[:roamingBatch], keep, wire); err != nil {
			return err
		}
		files, sources = files[roamingBatch:], sources[roamingBatch:]
	}
	return p.retireRoamingBatch(ctx, files, sources, keep, wire)
}

func (p *personalOp) retireRoamingBatch(ctx context.Context, files []*drive.File, sources []roamingSource, keep *drive.File, wire [sha256.Size]byte) error {
	deadline, timed := ctx.Deadline()
	stop := deadline.Add(-time.Until(deadline) / 2)
	limit := min(len(files), roamingBatch)
	ids := make([]string, limit)
	for base := 0; base < limit; base += roamingParallel {
		err := roamingGroup(min(roamingParallel, limit-base), func(i int) error {
			f := files[base+i]
			if f == keep {
				return nil
			}
			if err := p.verifyRoaming(ctx, f, sources[base+i].wire); err != nil {
				if drive.IsNotFound(err) || drive.IsInRecycleBin(err) {
					return nil
				}
				return err
			}
			ids[base+i] = f.ID
			return nil
		})
		if err != nil {
			return err
		}
		if timed && time.Now().After(stop) {
			limit = min(limit, base+roamingParallel)
			break
		}
	}
	ids = slices.DeleteFunc(ids, func(id string) bool { return id == "" })
	if keep.Hash == "" {
		if err := p.verifyRoaming(ctx, keep, wire); err != nil {
			return err
		}
	}
	if _, err := p.roamingFile(ctx, keep, ""); err != nil {
		return err
	}
	var partial error
	if limit < len(files) {
		partial = errRoamingRecovery
	}
	if len(ids) == 0 {
		return partial
	}
	if err := p.checkFolder(ctx, p.folder); err != nil {
		return loginError(err)
	}
	task, err := p.client.BatchTrash(ctx, ids)
	if err != nil {
		return cloudRequest(err)
	}
	if task != "" {
		if err := p.waitTask(ctx, task); err != nil {
			return err
		}
	}
	requestSync(p.s)
	return partial
}

func changedRoamingValue(value string, last roamingValue) roamingValue {
	return roamingValue{value, max(time.Now().UnixNano(), last.Time+1)}
}
