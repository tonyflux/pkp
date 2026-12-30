package services

import (
	"regexp"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/text/language"
)

const subtitlesOff = "off"

// Only the language, script and region are portable. In particular, neither a
// title in a language field nor a BCP 47 private-use extension is a preference.
var trackTag = regexp.MustCompile(`^[a-zA-Z]{2,3}([-_][a-zA-Z]{4})?([-_]([a-zA-Z]{2}|[0-9]{3}))?$`)

func trackLanguage(raw string) string {
	if len(raw) > 20 {
		return ""
	}
	// PikPak labels extracted subtitles with the same variants as tracks.ts.
	raw = strings.TrimSpace(raw)
	switch raw {
	case "chiSimplified", "zhoSimplified":
		return "zh-Hans"
	case "chiTraditional", "zhoTraditional":
		return "zh-Hant"
	case "porBrazilian":
		return "pt-BR"
	case "spaLatinAmerican":
		return "es-419"
	case "freCanadian":
		return "fr-CA"
	case "porEuropean":
		return "pt-PT"
	case "spaEuropean":
		return "es-ES"
	case "freEuropean":
		return "fr-FR"
	}
	raw = strings.TrimSuffix(strings.TrimSuffix(raw, "SDH"), "Forced")
	if !trackTag.MatchString(raw) {
		return ""
	}
	tag, err := language.Parse(raw)
	if err != nil {
		return ""
	}
	base, script, region := tag.Raw()
	if base.IsPrivateUse() || script.IsPrivateUse() || region.IsPrivateUse() {
		return ""
	}
	switch base.String() {
	case "und", "mul", "mis", "zxx", subtitlesOff:
		return ""
	}
	return tag.String()
}

func validTrackLanguage(value string, subtitle bool) bool {
	return value == "" || subtitle && value == subtitlesOff || value == trackLanguage(value)
}

type trackLanguages struct {
	audio, subtitle string
}

func (s LocalSettings) trackLanguages() trackLanguages {
	return trackLanguages{audio: s.AudioLanguage, subtitle: s.SubtitleLanguage}
}

func (d *DriveService) saveTrackLanguage(subtitle bool, lang string) error {
	return d.updateSettings(func(s *LocalSettings) {
		if subtitle {
			s.SubtitleLanguage = lang
		} else {
			s.AudioLanguage = lang
		}
	})
}

// Caller holds loadMu so the selected ID and language belong to the same file.
func (p *PlayerService) chooseTrack(kind string, id int) (string, error) {
	if err := p.selectTrack(kind, id); err != nil {
		return "", err
	}
	if kind == "subtitle" {
		// Never let extracted subtitles arriving later override this choice.
		p.subs.manual = true
		p.subs.carried = trackRef{known: id < 1, off: id < 1}
	}
	if p.onTrackChoice == nil || kind == "video" {
		return "", nil
	}
	if kind == "subtitle" {
		if id < 1 {
			return subtitlesOff, nil
		}
		kind = "sub"
	}
	tracks, err := p.readTracks()
	if err != nil {
		return "", err
	}
	for _, track := range tracks {
		if track.Type == kind && track.ID == id && track.Selected {
			return trackLanguage(track.Lang), nil
		}
	}
	return "", nil
}

// Unlike a rendition switch, a new file must never fall back to the same
// title or ordinal. Prefer the exact variant, then the same base language;
// keep the player's own selection when several tracks match equally well.
func preferredTrack(tracks []Track, kind, want string) int {
	if want == "" || want == subtitlesOff {
		return 0
	}
	base, _, specific := strings.Cut(want, "-")
	best, score := 0, 0
	for _, t := range tracks {
		if t.Type != kind {
			continue
		}
		lang := trackLanguage(t.Lang)
		other, _, _ := strings.Cut(lang, "-")
		if other != base {
			continue
		}
		rank := 1
		if lang == want {
			rank = 3
		} else if specific && lang != base && kind == "sub" {
			// For example zh-TW is a better match for zh-Hant than zh-CN.
			left, _ := language.Make(want).Script()
			right, _ := language.Make(lang).Script()
			if left == right {
				rank = 2
			}
		}
		if rank > score || rank == score && t.Selected {
			best, score = t.ID, rank
		}
	}
	return best
}

// File-loaded can precede the commit of openVideo. Serialize with that
// commit, replacements and manual choices, never with mpv's event goroutine.
func (p *PlayerService) selectInitialTracks(load uint64) {
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	p.mu.Lock()
	current := p.firstLoad != 0 && load >= p.firstLoad && load == p.loads && p.swap == nil
	p.mu.Unlock()
	if current {
		p.applyTracks(trackRef{}, false)
	}
	p.mu.Lock()
	if p.restoring == load {
		p.restoring = 0
		p.markDirtyLocked() // Publish LoadID even when the default tracks already matched.
	}
	p.mu.Unlock()
}

// Caller holds loadMu. A late subtitle response must not touch the audio or
// override a manual subtitle choice made while the request was in flight.
func (p *PlayerService) applyTracks(audio trackRef, late bool) {
	// A pending first AI connection is not a native subtitle choice.
	prefs, sub := p.languages, p.subs.carried
	if late {
		prefs.audio = ""
	}
	if p.subs.manual {
		sub, prefs.subtitle = trackRef{}, ""
	}
	if !sub.known && prefs.subtitle == subtitlesOff {
		sub = trackRef{known: true, off: true}
	}
	attached := p.attachExtracted(!p.subs.manual && !sub.off)
	if late && !attached {
		return
	}
	if p.restoreTracks(audio, sub, prefs) || attached {
		if app := application.Get(); app != nil {
			app.Event.Emit("player:tracks")
		}
	}
}
