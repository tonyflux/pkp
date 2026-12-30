// Package services holds the types bound into the webview. They are thin:
// transport, state fan-out and argument validation only. The playback engine
// lives in internal/mpv and the loopback proxy in internal/stream.
package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/adrg/xdg"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/i18n"
	"github.com/tonyflux/pkp/internal/mpv"
	"github.com/tonyflux/pkp/internal/stream"
)

// EventPlayerState is the Wails event carrying PlayerState to the frontend.
// It is coalesced to at most one emission per stateInterval.
const EventPlayerState = "player:state"

// EventPlayerProgress replaces a full snapshot on clock/cache-only ticks.
const EventPlayerProgress = "player:progress"

// stateInterval bounds how often the frontend is woken. mpv reports time-pos
// per frame; at 60fps that is 60 events/s of which 55 are invisible to a human.
const stateInterval = 200 * time.Millisecond

// Coalesce paused scrubbing on the existing player tick, even below playSaveStep.
const pausedSeekDelay = 400 * time.Millisecond

// seekHoldLimit bounds how long a seek target stands in for time-pos if mpv
// never reports landing — a stuck bar would be worse than one late jump.
const seekHoldLimit = 3 * time.Second

// seekHold is a seek in flight: the position the user asked for, reported
// in place of mpv's time-pos until mpv restarts playback there. limit is how
// long it may stand in; zero means seekHoldLimit.
type seekHold struct {
	pending bool
	target  float64
	since   time.Time
	limit   time.Duration
	// A restart may arrive before the first new time-pos sample.
	awaitingPosition bool
}

// commandTimeout is the context handed to every mpv call. libmpv is linked
// in-process and its calls are synchronous and uncancellable, so the
// deadline is not enforced; it is kept so that a future engine that does
// honour contexts gets a bound without touching every call site.
const commandTimeout = 5 * time.Second

// errArchivedMessage is PlayerState.Error for a file PikPak keeps in archive
// (cold) storage: its CDN answers with no bytes until the object is thawed,
// which the user cannot tell from a broken player without being told.
func errArchivedMessage() string {
	return i18n.T("该文件处于 PikPak 归档（冷）存储，暂时无法读取，请稍后再试")
}

// observedProperties are the mpv properties mirrored into PlayerState.
var observedProperties = []string{
	"pause",
	"time-pos",
	"duration",
	"volume",
	"mute",
	"speed",
	"width",
	"height",
	"dwidth",
	"dheight",
	"media-title",
	"demuxer-cache-duration",
	"paused-for-cache",
	"cache-buffering-state",
	"cache-speed",
	"seeking",
	"eof-reached",
	"core-idle",
	"sub-delay",
	"audio-delay",
}

// PlayerProgress is absolute, not a delta. A window needs any snapshot at
// or after Base to use it, even if it missed intervening progress ticks.
type PlayerProgress struct {
	Sequence      uint64  `json:"sequence"`
	Base          uint64  `json:"base"`
	Position      float64 `json:"position"`
	CacheSeconds  float64 `json:"cacheSeconds"`
	CacheSpeed    int64   `json:"cacheSpeed"`
	BufferPercent int     `json:"bufferPercent"`
}

// PlayerState is the snapshot pushed to the frontend.
type PlayerState struct {
	Sequence uint64 `json:"sequence"`
	// PlayID changes on each open or stop, never on a rendition switch.
	PlayID int64 `json:"playId"`
	// LoadID identifies the current rendition, zero while tracks are unavailable.
	LoadID       uint64  `json:"loadId"`
	Running      bool    `json:"running"`
	Idle         bool    `json:"idle"`
	Source       string  `json:"source"`
	Title        string  `json:"title"`
	Paused       bool    `json:"paused"`
	Position     float64 `json:"position"`
	Duration     float64 `json:"duration"`
	Volume       float64 `json:"volume"`
	Muted        bool    `json:"muted"`
	Speed        float64 `json:"speed"`
	Width        int     `json:"width"`
	Height       int     `json:"height"`
	Buffering    bool    `json:"buffering"`
	CacheSeconds float64 `json:"cacheSeconds"`
	EOF          bool    `json:"eof"`
	Error        string  `json:"error"`
	// BufferPercent is how far a wait for data has got while Buffering,
	// 0–99: mpv's cache-buffering-state, the share of cache-pause-wait
	// (1s of playback) read ahead of the position.
	BufferPercent int `json:"bufferPercent"`
	// CacheSpeed is how fast data is coming in, in bytes per second over
	// the last second: mpv's cache-speed, its reads from the stream proxy.
	CacheSpeed int64 `json:"cacheSpeed"`
	// Seeking is mpv's: a seek or a start is under way and playback has
	// not restarted at the new place yet.
	Seeking bool `json:"seeking"`
	// Loading is true from the moment a play is requested — link lookup
	// included — until mpv has the file open or gives up. It is what lets
	// the UI show feedback for a click while the previous file is still
	// the one everything else in the state describes.
	Loading bool `json:"loading"`
	// Quality describes the renditions of the video DriveService opened;
	// empty for a bare Open.
	Quality QualityState `json:"quality"`
	// AISubtitles is the real-time caption choice and connection state.
	AISubtitles AISubtitleState `json:"aiSubtitles"`
	// SubtitleStyle is how subtitles are drawn, the saved preference.
	SubtitleStyle SubtitleStyle `json:"subtitleStyle"`
	// SubtitleDelay and AudioDelay shift the subtitles and the sound
	// against the picture, in seconds; positive is later. Both start at
	// 0 with every video.
	SubtitleDelay float64 `json:"subtitleDelay"`
	AudioDelay    float64 `json:"audioDelay"`

	// displayW×displayH is the picture as shown, with its aspect applied:
	// what the separate window takes its proportions from.
	displayW, displayH int
}

// Track is one entry of mpv's track-list.
type Track struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	// Title is mpv's, or else the name an MP4 keeps in the track's metadata
	// (trackTitle).
	Title    string `json:"title"`
	Lang     string `json:"lang"`
	Codec    string `json:"codec"`
	Selected bool   `json:"selected"`
	Default  bool   `json:"default"`
	// Channels is an audio track's layout as mpv names it: "mono",
	// "stereo", "5.1(side)"…; empty for the other kinds.
	Channels string `json:"channels"`
	// External is a track added from outside the file: PikPak's extracted
	// subtitles on a transcode (extsubs.go).
	External bool `json:"external"`
}

// genericHandler matches the handler names muxers write for themselves
// ("SoundHandler", "Core Media Audio", "ISO Media file produced by Google
// Inc."), which say nothing about the track.
var genericHandler = regexp.MustCompile(`(?i)handler|^core media|^iso media|media file`)

// trackTitle is the name an MP4 gives a track where mpv does not look: its
// "name" (the udta title) or, as Chinese releases often label Mandarin and Cantonese,
// a handler name that is not the muxer's own.
func trackTitle(metadata map[string]string) string {
	if name := strings.TrimSpace(metadata["name"]); name != "" {
		return name
	}
	if handler := strings.TrimSpace(metadata["handler_name"]); !genericHandler.MatchString(handler) {
		return handler
	}
	return ""
}

// PlayerOptions configures PlayerService.
type PlayerOptions struct {
	// Headless disables mpv's video and audio output, and skips the render
	// surface entirely. Test-only.
	Headless bool
	// Logger defaults to slog.Default().
	Logger *slog.Logger
}

// PlayerService owns the embedded mpv core, the native video surface it
// renders into, and the loopback proxy that feeds it.
type PlayerService struct {
	log    *slog.Logger
	mpv    *mpv.Client
	stream *stream.Server

	startMu  sync.Mutex
	started  bool // written under startMu and mu; read under either
	attachMu sync.Mutex
	// loadMu orders opens, stops, rendition switches, seeks and progress
	// writes so none of them acts on a file another has just replaced.
	loadMu sync.Mutex
	// speedGen counts successful explicit speed changes, under loadMu.
	speedGen uint64

	mu         sync.Mutex
	state      PlayerState
	dirty      bool
	fullState  bool
	emitting   bool
	seek       seekHold
	seekSaveAt time.Time
	current    stream.Handle
	window     *application.WebviewWindow
	attached   bool
	headless   bool

	// Quality switching, also under mu. fileID is the drive file
	// DriveService opened, the one the quality state describes; "" after a
	// bare Open. account is the account it was opened for, which a switch
	// reads links through. gen counts opens, stops and switches, so a
	// switch whose video changed under it stands down. pendingLowered marks
	// the announced switch as auto's own step down.
	fileID         string
	account        string
	gen            uint64
	savingQuality  bool // reserves manual admission while the settings file is written
	pendingLowered bool
	swap           *swap
	// While loadfile is deciding whether to replace the play, events may
	// arrive before its return. Replay them against the accepted context.
	openEvents []mpv.Event
	// loads counts the files mpv has loaded (file-loaded), quality
	// switches included; subs are the playing video's extracted subtitles
	// and the load they were last added to.
	loads uint64
	// firstLoad is the first file-loaded expected for this play. Subsequent
	// loads are quality switches, which restore the current selection instead.
	firstLoad uint64
	// restoring is the load whose tracks are still settling.
	restoring uint64
	subs      extSubs
	held      heldFigures
	stall     stallWatch
	loadSince time.Time
	loadStart float64
	// onStall is DriveService's auto step down, called when auto playback
	// keeps stalling. Set once, before playback starts.
	onStall func()
	// onPlayback is DriveService's play record: where a drive file was
	// left, reported as playback moves, when another file replaces it and
	// on stop, with the account it belongs to. Set once, before playback
	// starts; track follows the file.
	onPlayback func(playTrack)
	// onAudioTrack restarts AI captions when the selected sound changes.
	onAudioTrack func()
	// Startup can reject a style queued before mpv was available.
	onStyleFailure func(SubtitleStyle)
	// Order explicit choices through the settings write without holding the
	// playback locks across filesystem work or roaming notifications.
	choiceMu      sync.Mutex
	onTrackChoice func(subtitle bool, language string) error
	trackSettings func() LocalSettings
	// Under loadMu: desired tracks for this play, including late subtitles.
	languages trackLanguages
	track     playTrack
	// audio is the music page's last read of a file's tags and cover.
	audio *audioMemo

	previewMu sync.Mutex
	previews  map[previewOwnerKey]*previewWindow

	// Surface operations and window closing hooks run on the UI thread, so
	// checking a window and using its native handle is one transaction.
	host            uint
	windowClosing   bool
	surfaceMu       sync.Mutex
	surfaceDispatch func(func())
	seeThrough      map[uint]bool
	openWindowMu    sync.Mutex
	// popoutMu guards popout, the separate player window while it is open;
	// picture, the display size last seen; shaped, the proportions the
	// window was last shaped for (0 for none yet); and buttons, whether its
	// page wants the traffic lights shown.
	popoutMu       sync.Mutex
	popout         *application.WebviewWindow
	picture        [2]int
	shaped         float64
	buttons        bool
	popoutAudio    bool
	shortcutClosed func(uint)

	stopOnce sync.Once
	stop     chan struct{}
	wg       sync.WaitGroup
}

// AttachWindow names the main window, whose content area hosts the video
// surface unless the separate player window has it. It has to be called
// before the frontend reports a stage rectangle, which main does right after
// creating the window.
func (p *PlayerService) AttachWindow(window *application.WebviewWindow) {
	p.mu.Lock()
	p.window = window
	p.mu.Unlock()
	p.host = window.ID()

	// The separate window only mirrors the session this window owns, so it
	// goes with it. The surface comes home first, so the window it leaves is
	// never destroyed with the surface inside.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		var popout *application.WebviewWindow
		var err error
		p.onSurfaceThread(func() {
			popout, err = p.returnHome(nil)
			if err == nil {
				p.windowClosing = true
			}
		})
		if err != nil {
			p.log.Warn("player: video surface could not return to the main window", "error", err)
			e.Cancel()
			return
		}
		if popout != nil {
			popout.Close()
		}
	})
	p.trackPreviewWindow(window)
}

// stageBackdrop is a window's webview background while no picture shows
// through it: the main window's colour, which the page covers anyway.
var stageBackdrop = application.NewRGB(14, 16, 24)

// followStage makes a window's webview see-through only while its page shows
// the stage. On Windows the surface is a child window below WebView2, which
// paints its default background over it unless that colour is fully
// transparent — but with a transparent default background WebView2 draws
// every CSS backdrop-filter unblurred (WebView2Feedback#4945; user
// screenshots 2026-10-17: the login card and every sheet showed the page
// behind them sharp). So the webview is opaque by default and transparent
// only while there is a picture to show. WebKit is cleared by the surface
// itself and keeps its blur, so macOS is left alone.
func (p *PlayerService) followStage(window application.Window, visible bool) {
	if runtime.GOOS != "windows" {
		return
	}
	// A window not seen yet is opaque: that is how it was created.
	if p.seeThrough[window.ID()] == visible {
		return
	}
	if p.seeThrough == nil {
		p.seeThrough = map[uint]bool{}
	}
	p.seeThrough[window.ID()] = visible
	colour := stageBackdrop
	if visible {
		colour.Alpha = 0
	}
	window.SetBackgroundColour(colour)
}

// SetStage positions the video surface under the hole the calling page
// leaves in its background. Coordinates are CSS pixels relative to that
// window's content area, which is what the page can measure. A page in a
// window that does not hold the surface is ignored: on its way out it
// reports "hidden", which would otherwise blank the picture in the other.
// Either way the calling window's webview follows its page (followStage).
func (p *PlayerService) SetStage(ctx context.Context, rect mpv.Rect) error {
	if err := p.ensureSurface(); err != nil {
		return err
	}
	caller := callerWindow(ctx)
	p.onSurfaceThread(func() {
		if caller != nil && p.liveSurfaceWindow(caller) {
			p.followStage(caller, rect.Visible)
		}
		if p.windowClosing || (caller != nil && (caller.ID() != p.host || !p.liveSurfaceWindow(caller))) {
			return
		}
		p.mpv.SetSurfaceRect(rect)
	})
	return nil
}

// onSurfaceThread waits without holding a service lock. Closing hooks enqueue
// their transaction before Wails is allowed to destroy the window.
func (p *PlayerService) onSurfaceThread(fn func()) {
	if p.surfaceDispatch != nil {
		p.surfaceDispatch(fn)
	} else if application.Get() == nil {
		p.surfaceMu.Lock()
		defer p.surfaceMu.Unlock()
		fn()
	} else {
		application.InvokeSync(fn)
	}
}

func (p *PlayerService) liveSurfaceWindow(window application.Window) bool {
	if p.windowClosing {
		return false
	}
	p.mu.Lock()
	main := p.window
	p.mu.Unlock()
	if main != nil && window.ID() == main.ID() {
		return true
	}
	p.popoutMu.Lock()
	defer p.popoutMu.Unlock()
	return p.popout != nil && window.ID() == p.popout.ID()
}

// SurfaceStats reports what the video surface has drawn. The sampled pixels
// are the only evidence available that frames reached the window, since the
// webview cannot see the layer below it.
func (p *PlayerService) SurfaceStats() mpv.SurfaceStats { return p.mpv.SurfaceStats() }

// On the UI thread. A hidden main window cannot supply the first Core Animation
// draw, so bootstrap on the player itself when a shortcut opened it first.
func (p *PlayerService) surfaceWindow() *application.WebviewWindow {
	p.popoutMu.Lock()
	popout := p.popout
	p.popoutMu.Unlock()
	if popout != nil {
		return popout
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.window
}

// ensureSurface binds the render context the first time it is needed. The
// window's content view does not exist when the service starts, so this
// cannot happen in ServiceStartup.
func (p *PlayerService) ensureSurface() error {
	if p.headless {
		return nil
	}
	p.attachMu.Lock()
	defer p.attachMu.Unlock()
	p.mu.Lock()
	attached := p.attached
	p.mu.Unlock()
	if attached {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return err
	}
	var err error
	var initial *application.WebviewWindow
	p.onSurfaceThread(func() {
		initial = p.surfaceWindow()
		if initial == nil || p.windowClosing {
			err = i18n.New("没有可以显示视频的窗口")
			return
		}
		err = p.mpv.AttachSurface(initial.NativeWindow())
	})
	if err != nil {
		return err
	}
	if err = p.mpv.WaitSurfaceReady(); err != nil {
		return err
	}
	p.onSurfaceThread(func() {
		if p.windowClosing {
			err = i18n.New("没有可以显示视频的窗口")
			return
		}
		// The player may have closed while the first frame was pending.
		window := p.surfaceWindow()
		if window != initial {
			err = p.mpv.MoveSurface(window.NativeWindow())
		}
		if err == nil {
			p.host = window.ID()
			p.mu.Lock()
			p.attached = true
			p.mu.Unlock()
			p.log.Info("video surface attached", "state", p.mpv.SurfaceStats().Diagnostic)
		}
	})
	return err
}

// NewPlayerService wires the engine and proxy; both start on demand.
func NewPlayerService(opts PlayerOptions) *PlayerService {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &PlayerService{
		log:      log,
		headless: opts.Headless,
		mpv: mpv.New(mpv.Options{
			Headless: opts.Headless,
			Logger:   log,
			// A numeric ID from the last file must not override this one's defaults.
			Extra: map[string]string{"reset-on-next-file": "aid,sid"},
		}),
		stream: stream.NewServer(log),
		stop:   make(chan struct{}),
		state:  PlayerState{Idle: true, Volume: 100, Speed: 1, SubtitleStyle: defaultSubtitleStyle},
	}
}

// ServiceName labels the service in Wails logs and bindings metadata.
func (p *PlayerService) ServiceName() string { return "PlayerService" }

// ServiceStartup enables state updates, including preferences set before
// startup. Neither restoring settings nor opening the library needs mpv.
func (p *PlayerService) ServiceStartup(context.Context, application.ServiceOptions) error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	select {
	case <-p.stop:
		return mpv.ErrNotRunning
	default:
	}
	if p.started {
		return errors.New("player: already started")
	}
	p.mpv.SetEventHandler(p.onMpvEvent)
	p.mu.Lock()
	p.started = true
	if p.dirty {
		p.markDirtyLocked()
	}
	p.mu.Unlock()
	return nil
}

// ServiceShutdown stops mpv and the proxy.
func (p *PlayerService) ServiceShutdown() error {
	// Finish any first start and prevent late commands or events from
	// starting another core, listener or emitter while we drain them.
	p.stopOnce.Do(func() {
		p.startMu.Lock()
		p.mu.Lock()
		p.started = false
		p.dropAudioLocked()
		close(p.stop)
		p.mu.Unlock()
		p.startMu.Unlock()
		p.closeAllPreviews()
	})
	p.wg.Wait()
	err := p.mpv.Close()
	if cerr := p.stream.Close(); err == nil {
		err = cerr
	}
	return err
}

// ProxyBaseURL is the loopback root the player pulls from. Useful for
// diagnostics and for handing the same URL to an external tool.
func (p *PlayerService) ProxyBaseURL() string {
	if err := p.ensureProxy(); err != nil {
		p.log.Warn("player: proxy unavailable", "error", err)
		return ""
	}
	return p.stream.BaseURL()
}

// A preview can be the first user of the listener, without ever playing.
// Quality switches and AI subtitles reuse the playing file's listener.
func (p *PlayerService) ensureProxy() error {
	p.startMu.Lock()
	defer p.startMu.Unlock()
	if p.stream.BaseURL() != "" {
		return nil
	}
	if !p.started {
		return context.Canceled
	}
	return p.stream.Start()
}

// MpvVersion reports the engine's version string, proving libmpv is loaded.
func (p *PlayerService) MpvVersion() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return "", err
	}
	var v string
	if err := p.mpv.GetProperty(ctx, "mpv-version", &v); err != nil {
		return "", err
	}
	return v, nil
}

// Open publishes a remote URL on the loopback proxy and plays it. headers are
// sent upstream on every request — that is where credentials, User-Agent and
// Referer belong. The returned string is the local URL mpv was given.
func (p *PlayerService) Open(rawURL string, headers map[string]string) (string, error) {
	var languages trackLanguages
	if p.trackSettings != nil {
		languages = p.trackSettings().trackLanguages()
	}
	return p.openVideo(playTrack{}, rawURL, headers, QualityState{}, languages, 0, nil, 0, nil, nil)
}

// openVideo is Open for a drive file: the account and file ID on track
// carry across quality switches. start > 0 opens it that many seconds in.
func (p *PlayerService) openVideo(track playTrack, rawURL string, headers map[string]string, quality QualityState, languages trackLanguages, start float64, speed *float64, speedGen uint64, delivery *shortcutDelivery, opened func(int64)) (string, error) {
	if strings.TrimSpace(rawURL) == "" {
		return "", i18n.New("没有可播放的地址")
	}
	p.setLoading(true)
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		p.setLoading(false)
		return "", err
	}
	// Without a render surface mpv cannot initialise its video output and
	// the file dies with a bare "playback failed". Saying why is the whole
	// difference between a bug report and a fix.
	if err := p.ensureSurface(); err != nil {
		p.setLoading(false)
		p.log.Warn("player: video output unavailable", "error", err)
		return "", i18n.New("无法显示视频画面，请重新打开播放器")
	}

	if err := p.ensureProxy(); err != nil {
		p.setLoading(false)
		return "", err
	}
	handle, err := p.stream.Publish(stream.Source{URL: rawURL, Headers: headers})
	if err != nil {
		p.setLoading(false)
		return "", err
	}
	// Serialize replacement with stops, quality switches and track commands.
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	if speed != nil && speedGen != p.speedGen {
		speed = nil
	}
	var previousSpeed float64
	if speed != nil {
		if err := p.mpv.GetProperty(ctx, "speed", &previousSpeed); err != nil {
			p.stream.Unpublish(handle.ID)
			p.setLoading(false)
			return "", err
		}
	}
	if speed != nil {
		if err := p.mpv.SetProperty(ctx, "speed", *speed); err != nil {
			restoreErr := p.mpv.SetProperty(ctx, "speed", previousSpeed)
			p.stream.Unpublish(handle.ID)
			p.setLoading(false)
			return "", errors.Join(err, restoreErr)
		}
	}
	playID, outgoing, err := p.replaceFile(handle, rawURL, quality, languages, start, func() error {
		if !delivery.current() {
			return context.Canceled
		}
		return p.mpv.LoadFile(ctx, handle.URL, start)
	})
	if err != nil {
		if speed != nil {
			err = errors.Join(err, p.mpv.SetProperty(ctx, "speed", previousSpeed))
		}
		p.stream.Unpublish(handle.ID)
		return "", err
	}
	p.resetShifts(ctx)
	paused := delivery != nil && !delivery.unlocked()
	p.setLoadPause(ctx, paused)
	if !paused && delivery != nil && !delivery.unlocked() {
		// Lock may have paused the outgoing file while loadfile was running.
		p.setLoadPause(ctx, true)
	}

	// Register history in load order before exposing the new track to saves.
	p.reportPlayback(outgoing)
	if opened != nil {
		opened(playID)
	}
	p.mu.Lock()
	p.fileID, p.account = track.fileID, track.account
	p.track = track
	p.markDirtyLocked()
	p.mu.Unlock()

	return handle.URL, nil
}

// setLoading marks a play request in flight. DriveService raises it before
// the link lookup so the UI answers the click at once; mpv's file-loaded
// (or a failure, or stop) lowers it.
func (p *PlayerService) setLoading(on bool) {
	p.mu.Lock()
	p.loadSince = time.Time{}
	p.loadStart = 0
	if p.state.Loading != on {
		p.state.Loading = on
		p.markDirtyLocked()
	}
	p.mu.Unlock()
}

// Caller holds loadMu. Only a successful loadfile replaces the old play;
// decode errors after acceptance belong to the new one. Never hold mu across
// the native command or block mpv's event goroutine on it.
func (p *PlayerService) replaceFile(handle stream.Handle, rawURL string, quality QualityState, languages trackLanguages, start float64, load func() error) (int64, playTrack, error) {
	p.mu.Lock()
	p.openEvents = []mpv.Event{}
	p.mu.Unlock()
	err := load()
	p.mu.Lock()
	var outgoing playTrack
	if err == nil {
		p.gen++
		p.fileID, p.account = "", ""
		p.firstLoad, p.restoring = p.loads+1, 0
		p.languages = languages
		p.subs = extSubs{}
		p.dropAudioLocked()
		p.dropSwapLocked()
		p.seek = seekHold{}
		p.seekSaveAt = time.Time{}
		outgoing = p.track.end()
		if p.current.ID != "" {
			p.stream.Unpublish(p.current.ID)
		}
		p.current = handle
		p.state.PlayID = int64(p.gen)
		p.state.Quality = quality
		p.state.Source = rawURL
		p.state.Error = ""
		p.state.EOF = false
		p.state.Loading = true
		p.loadSince = time.Now()
		p.stall.reset(p.loadSince)
		p.loadStart = start
	} else {
		p.state.Loading = false
	}
	playID := p.state.PlayID
	for _, ev := range p.openEvents {
		p.applyEventLocked(ev)
	}
	p.openEvents = nil
	p.markDirtyLocked()
	p.mu.Unlock()
	return playID, outgoing, err
}

// keep-open leaves the last frame paused. A rejected pause change cannot
// undo an accepted loadfile or give the outgoing URL back to mpv.
func (p *PlayerService) setLoadPause(ctx context.Context, paused bool) {
	if err := p.mpv.SetProperty(ctx, "pause", paused); err != nil {
		p.log.Warn("player: could not set pause after load", "error", err)
	}
}

// Called without p.mu, including on replacement and stop.
func (p *PlayerService) reportPlayback(track playTrack) {
	if track.valid && p.onPlayback != nil {
		p.onPlayback(track)
	}
}

func (p *PlayerService) lastPlayed() playTrack {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.track
}

type previewWindow struct {
	ctx     context.Context
	cancel  context.CancelFunc
	handles map[string]stream.Handle
}

// Native IDs are registered before the page can call us. A missing ID therefore
// rejects even a late request, without retaining any previously closed windows.
func (p *PlayerService) registerPreviewWindow(id uint) {
	p.previewMu.Lock()
	defer p.previewMu.Unlock()
	select {
	case <-p.stop:
		return
	default:
	}
	if p.previews == nil {
		p.previews = make(map[previewOwnerKey]*previewWindow)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.previews[previewOwnerKey{windowID: id}] = &previewWindow{ctx: ctx, cancel: cancel}
}

// openPreview publishes one window's read-only resource without touching playback.
// Each request owns its URL, so a late response can be revoked independently.
func (p *PlayerService) openPreview(owner previewOwnerKey, rawURL string, headers map[string]string, contentType string) (string, error) {
	if application.System.IsServer() && owner.clientID == "" {
		return "", context.Canceled
	}
	if strings.TrimSpace(rawURL) == "" {
		return "", i18n.New("没有可播放的地址")
	}
	if err := p.ensureProxy(); err != nil {
		return "", err
	}
	p.previewMu.Lock()
	defer p.previewMu.Unlock()
	select {
	case <-p.stop:
		return "", context.Canceled
	default:
	}
	view := p.previews[owner]
	if view == nil && owner.windowID != 0 {
		return "", context.Canceled
	}
	handle, err := p.stream.PublishPreview(stream.Source{URL: rawURL, Headers: headers, ContentType: contentType})
	if err != nil {
		return "", err
	}
	if view == nil { // Browser client or direct Go caller: no native close hook.
		if p.previews == nil {
			p.previews = make(map[previewOwnerKey]*previewWindow)
		}
		view = &previewWindow{}
		p.previews[owner] = view
	}
	if view.handles == nil {
		view.handles = make(map[string]stream.Handle)
	}
	view.handles[handle.URL] = handle
	return handle.URL, nil
}

// closePreview revokes only the calling window's URL; empty revokes its whole set.
func (p *PlayerService) closePreview(owner previewOwnerKey, url string) {
	p.previewMu.Lock()
	defer p.previewMu.Unlock()
	view := p.previews[owner]
	if view == nil {
		return
	}
	if url == "" {
		view.unpublish(p.stream)
	} else if handle, found := view.handles[url]; found {
		p.stream.Unpublish(handle.ID)
		delete(view.handles, url)
	}
	if len(view.handles) == 0 && view.cancel == nil {
		delete(p.previews, owner)
	}
}

func (p *PlayerService) closePreviewWindow(owner previewOwnerKey) {
	p.previewMu.Lock()
	view := p.previews[owner]
	delete(p.previews, owner)
	p.previewMu.Unlock()
	if view != nil {
		view.cancel()
		view.unpublish(p.stream)
	}
}

// Shutdown can sweep native windows without running their closing hooks.
func (p *PlayerService) closeAllPreviews() {
	p.previewMu.Lock()
	views := p.previews
	p.previews = nil
	p.previewMu.Unlock()
	for _, view := range views {
		if view.cancel != nil {
			view.cancel()
		}
		view.unpublish(p.stream)
	}
}

func (v *previewWindow) unpublish(server *stream.Server) {
	for _, handle := range v.handles {
		server.Unpublish(handle.ID)
	}
	v.handles = nil
}

// TogglePause flips playback and returns the resulting paused flag.
func (p *PlayerService) TogglePause() (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return false, err
	}
	if err := p.mpv.Command(ctx, "cycle", "pause"); err != nil {
		return false, err
	}
	var paused bool
	if err := p.mpv.GetProperty(ctx, "pause", &paused); err != nil {
		return false, err
	}
	return paused, nil
}

// SetPaused forces the paused state.
func (p *PlayerService) SetPaused(paused bool) error {
	return p.withContext(func(ctx context.Context) error {
		return p.mpv.SetProperty(ctx, "pause", paused)
	})
}

// Seek jumps by delta seconds, forward or backward.
func (p *PlayerService) Seek(delta float64) error {
	return p.seekTo("relative", delta)
}

// SeekTo jumps to an absolute position in seconds.
func (p *PlayerService) SeekTo(position float64) error {
	return p.seekTo("absolute", position)
}

// seekTo sends the seek and reports target as the position until mpv has
// actually landed. Between the command and mpv's playback-restart, time-pos
// still describes the old place; showing that for a tick made the progress
// bar jump back to where it was and then forward again.
func (p *PlayerService) seekTo(mode string, amount float64) error {
	p.mu.Lock()
	playID := p.state.PlayID
	p.mu.Unlock()

	// Compose relative seeks in native command order, never across a new play.
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	p.mu.Lock()
	if p.state.PlayID != playID {
		p.mu.Unlock()
		return errNotPlaying
	}
	previous := p.seek
	target := amount
	if mode == "relative" {
		base := p.state.Position
		if previous.pending || previous.awaitingPosition {
			base = previous.target
		}
		target = max(0, base+amount)
		if p.state.Duration > 0 {
			target = min(target, p.state.Duration)
		}
	}
	now := time.Now()
	p.seek = seekHold{pending: true, target: target, since: now, awaitingPosition: true}
	p.stall.jumped(now)
	p.markDirtyLocked()
	p.mu.Unlock()

	err := p.withContext(func(ctx context.Context) error {
		return p.mpv.Command(ctx, "seek", amount, mode)
	})
	p.mu.Lock()
	if err != nil {
		p.seek = previous
		p.markDirtyLocked()
	} else if p.track.record != nil {
		// Stop or replacement can precede the next sample, even on a normal resume.
		p.track.position, p.track.valid = target, true
		p.track.sampledAt, p.track.lastMotion = now, now
		p.track.paused = false
		// A pause property change may still be in flight. Decide at the next sample.
		p.seekSaveAt = time.Now().Add(pausedSeekDelay)
		p.scheduleLocked()
		if p.state.Duration > 0 {
			p.track.duration = p.state.Duration
		}
	}
	p.mu.Unlock()
	return err
}

// maxVolume is the ceiling the UI offers and mpv is configured with:
// the source level, no software gain.
const maxVolume = 100

// SetVolume sets the output volume, clamped to 0–maxVolume.
func (p *PlayerService) SetVolume(volume float64) error {
	volume = min(max(volume, 0), maxVolume)
	return p.withContext(func(ctx context.Context) error {
		return p.mpv.SetProperty(ctx, "volume", volume)
	})
}

// SetMuted silences the output without touching the volume level.
func (p *PlayerService) SetMuted(muted bool) error {
	return p.withContext(func(ctx context.Context) error {
		return p.mpv.SetProperty(ctx, "mute", muted)
	})
}

// SetSpeed sets the playback rate, 1 being normal.
func (p *PlayerService) SetSpeed(speed float64) error {
	if !(speed > 0) {
		return i18n.New("播放速度必须大于 0")
	}
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	err := p.withContext(func(ctx context.Context) error {
		return p.mpv.SetProperty(ctx, "speed", speed)
	})
	if err == nil {
		p.speedGen++
	}
	return err
}

// StopPlayback unloads the current file and revokes its proxy handle.
func (p *PlayerService) StopPlayback() error {
	return p.stopPlayback(0)
}

func (p *PlayerService) stopPlayback(expected int64) error {
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	p.mu.Lock()
	if expected != 0 && p.state.PlayID != expected {
		p.mu.Unlock()
		return nil
	}
	p.gen++
	p.fileID, p.account = "", ""
	p.firstLoad, p.restoring = 0, 0
	p.languages = trackLanguages{}
	p.markDirtyLocked() // snapshotLocked also clears the previous account's quota
	p.subs = extSubs{}
	p.dropAudioLocked()
	p.dropSwapLocked()
	p.seek = seekHold{}
	p.seekSaveAt = time.Time{}
	outgoing := p.track.end()
	p.mu.Unlock()
	p.reportPlayback(outgoing)
	var err error
	if p.mpv.Running() {
		err = p.withContext(func(ctx context.Context) error {
			return p.mpv.Command(ctx, "stop")
		})
	}

	p.mu.Lock()
	if p.current.ID != "" {
		p.stream.Unpublish(p.current.ID)
		p.current = stream.Handle{}
	}
	p.state.PlayID = int64(p.gen)
	p.state.Quality = QualityState{}
	p.state.Source = ""
	p.state.Position = 0
	p.state.Duration = 0
	p.state.Loading = false
	p.loadSince = time.Time{}
	p.loadStart = 0
	p.markDirtyLocked()
	p.mu.Unlock()
	return err
}

// Screenshot saves the picture as shown — subtitles included, at the
// surface's backing resolution — as a PNG in ~/Pictures/PKP, named after
// the playing file and the position, and returns the path. name is the
// drive file's name; mpv's own media-title is the proxy URL's last segment,
// which says nothing. The picture comes from the surface (mpv.Client.Capture)
// rather than mpv's own screenshot-to-file, which on macOS cannot read the
// direct videotoolbox frames hardware decoding produces.
func (p *PlayerService) Screenshot(name string) (string, error) {
	p.mu.Lock()
	state := p.snapshotLocked()
	p.mu.Unlock()
	if state.Duration <= 0 {
		return "", i18n.New("现在没有在播放")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	img, err := p.mpv.Capture(ctx)
	if err != nil {
		return "", err
	}
	dir, err := screenshotDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := screenshotPath(dir, name, state.Position)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", err
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		os.Remove(path)
		return "", err
	}
	return path, nil
}

// screenshotDir is the user's Pictures folder, in a folder of the app's own.
func screenshotDir() (string, error) {
	if runtime.GOOS == "linux" {
		if xdg.UserDirs.Pictures == "" {
			return "", errors.New("XDG Pictures directory is unavailable")
		}
		return filepath.Join(xdg.UserDirs.Pictures, "PKP"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Pictures", "PKP"), nil
}

// RevealScreenshot shows a screenshot in the file manager, selected. The
// path comes back from the page, so only a file of the screenshot folder is
// shown; one moved or deleted since leaves the folder itself to open.
func (p *PlayerService) RevealScreenshot(path string) error {
	dir, err := screenshotDir()
	if err != nil {
		return err
	}
	if filepath.Dir(filepath.Clean(path)) != dir {
		return i18n.New("这不是 PKP 保存的截图")
	}
	if _, err := os.Stat(path); err != nil {
		return revealPath(dir, false)
	}
	return revealPath(path, true)
}

// screenshotPath is "<stem> HH.MM.SS.png" in dir, with " (n)" appended while
// that name is taken: two shots within one second must both survive.
func screenshotPath(dir, name string, position float64) string {
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	if strings.TrimSpace(stem) == "" {
		stem = i18n.T("截图")
	}
	secs := int(position)
	base := fmt.Sprintf("%s %02d.%02d.%02d", download.SafeName(stem, runtime.GOOS), secs/3600, secs/60%60, secs%60)
	path := filepath.Join(dir, base+".png")
	for n := 2; ; n++ {
		if _, err := os.Lstat(path); err != nil {
			return path
		}
		path = filepath.Join(dir, fmt.Sprintf("%s (%d).png", base, n))
	}
}

// TrackList binds mpv's reusable track numbers to the load that supplied them.
type TrackList struct {
	PlayID int64   `json:"playId"`
	LoadID uint64  `json:"loadId"`
	Tracks []Track `json:"tracks"`
}

// Caller holds mu. The link lookup already makes the menu unavailable.
func (p *PlayerService) trackLoadLocked() uint64 {
	if !p.state.Running || p.state.Loading || p.state.Error != "" || p.state.Quality.Switching != "" || !p.tracksSettledLocked() {
		return 0
	}
	return p.loads
}

func (p *PlayerService) tracksSettledLocked() bool {
	return p.firstLoad != 0 && p.loads >= p.firstLoad && p.swap == nil && p.restoring == 0
}

func (p *PlayerService) currentMenuLocked(playID int64, loadID uint64) bool {
	return loadID != 0 && p.state.PlayID == playID && p.trackLoadLocked() == loadID
}

// Tracks reads the identity and the menu in one transaction with loadfile.
func (p *PlayerService) Tracks() (TrackList, error) {
	p.loadMu.Lock()
	defer p.loadMu.Unlock()
	p.mu.Lock()
	play, load := p.state.PlayID, p.trackLoadLocked()
	p.mu.Unlock()
	if load == 0 {
		return TrackList{}, errNotPlaying
	}
	tracks, err := p.readTracks()
	return TrackList{PlayID: play, LoadID: load, Tracks: tracks}, err
}

// Caller holds loadMu, including when restoring tracks before publishing a menu.
func (p *PlayerService) readTracks() ([]Track, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}
	var listed []struct {
		Track
		DemuxChannels string            `json:"demux-channels"`
		Metadata      map[string]string `json:"metadata"`
	}
	if err := p.mpv.GetProperty(ctx, "track-list", &listed); err != nil {
		return nil, err
	}
	tracks := make([]Track, 0, len(listed))
	for _, l := range listed {
		t := l.Track
		if t.Title == "" {
			t.Title = trackTitle(l.Metadata)
		}
		t.Channels = l.DemuxChannels
		tracks = append(tracks, t)
	}
	return tracks, nil
}

// Chapter is one entry of mpv's chapter-list: a named point on the timeline.
type Chapter struct {
	Title string  `json:"title"`
	Time  float64 `json:"time"`
}

// Chapters lists the loaded file's chapters, empty for files without any.
func (p *PlayerService) Chapters() ([]Chapter, error) {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return nil, err
	}
	chapters := []Chapter{}
	if err := p.mpv.GetProperty(ctx, "chapter-list", &chapters); err != nil {
		return nil, err
	}
	return chapters, nil
}

// SelectTrack switches a track only on the play and load listed by Tracks.
// kind is "video", "audio" or "subtitle"; an id below 1 disables that stream.
func (p *PlayerService) SelectTrack(kind string, id int, playID int64, loadID uint64) error {
	p.choiceMu.Lock()
	defer p.choiceMu.Unlock()
	p.loadMu.Lock()
	p.mu.Lock()
	stale := !p.currentMenuLocked(playID, loadID)
	p.mu.Unlock()
	if stale {
		p.loadMu.Unlock()
		return errNotPlaying
	}
	lang, err := p.chooseTrack(kind, id)
	p.loadMu.Unlock()
	if err != nil {
		return err
	}
	if kind == "audio" && p.onAudioTrack != nil {
		p.onAudioTrack()
	}
	if lang != "" {
		return p.onTrackChoice(kind == "subtitle", lang)
	}
	return nil
}

// selectTrack changes mpv only. In particular AI captions hiding native
// subtitles is not an explicit request to disable them in later videos.
func (p *PlayerService) selectTrack(kind string, id int) error {
	var property string
	switch kind {
	case "video":
		property = "vid"
	case "audio":
		property = "aid"
	case "subtitle":
		property = "sid"
	default:
		return i18n.Errorf("不支持的轨道类型「%s」", kind)
	}

	value := any(id)
	if id < 1 {
		value = "no"
	}
	return p.withContext(func(ctx context.Context) error {
		return p.mpv.SetProperty(ctx, property, value)
	})
}

// State returns the latest known player state without touching mpv.
func (p *PlayerService) State() PlayerState {
	p.mu.Lock()
	defer p.mu.Unlock()
	state := p.snapshotLocked()
	state.Running = p.mpv.Running()
	return state
}

// snapshotLocked copies the state with a pending seek's target standing in
// for time-pos, and a switch's held figures for the zeros mpv reports between
// two renditions. Caller holds p.mu.
func (p *PlayerService) snapshotLocked() PlayerState {
	state := p.state
	state.LoadID = p.trackLoadLocked()
	if state.AISubtitles.Quota.Account != p.account {
		state.AISubtitles.Quota = AISubtitleQuota{}
	}
	limit := p.seek.limit
	if limit == 0 {
		limit = seekHoldLimit
	}
	if p.seek.pending && time.Since(p.seek.since) > limit {
		p.seek.pending = false
	}
	if p.seek.pending {
		state.Position = p.seek.target
	}
	if state.Duration == 0 {
		state.Duration = p.held.duration
	}
	if state.Width == 0 {
		state.Width, state.Height = p.held.width, p.held.height
	}
	return state
}

// StreamStats exposes the proxy counters and the upstream throttling signals.
func (p *PlayerService) StreamStats() stream.Stats { return p.stream.Stats() }

func (p *PlayerService) withContext(fn func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := p.ensureRunning(ctx); err != nil {
		return err
	}
	return fn(ctx)
}

// ensureRunning starts mpv if it is not attached, and re-registers the
// property observations, which do not survive a process restart.
func (p *PlayerService) ensureRunning(ctx context.Context) error {
	p.startMu.Lock()
	var rejected SubtitleStyle
	defer func() {
		// Settings commits take native.mu before startMu, never the reverse.
		p.startMu.Unlock()
		if rejected != (SubtitleStyle{}) && p.onStyleFailure != nil {
			p.onStyleFailure(rejected)
		}
	}()

	if !p.started {
		return mpv.ErrNotRunning
	}
	if p.mpv.Running() {
		return nil
	}
	if err := p.mpv.Start(ctx); err != nil {
		return err
	}
	for _, name := range observedProperties {
		if err := p.mpv.ObserveProperty(ctx, name); err != nil {
			_ = p.mpv.Close()
			return fmt.Errorf("observe %s: %w", name, err)
		}
	}

	p.mu.Lock()
	p.state.Running = true
	p.state.Error = ""
	p.markDirtyLocked()
	style := p.state.SubtitleStyle
	p.mu.Unlock()
	// mpv's options outlive a file but not mpv. A style it refuses leaves
	// subtitles as they come, not the player unusable.
	if err := p.applySubtitleStyle(ctx, style); err != nil {
		rejected = style
	}
	return nil
}

func (p *PlayerService) onMpvEvent(ev mpv.Event) {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Property ticks need no buffering until the first lifecycle event.
	if p.openEvents != nil && (ev.Name != mpv.EventPropertyChange || len(p.openEvents) != 0) {
		p.openEvents = append(p.openEvents, ev)
		return
	}
	p.applyEventLocked(ev)
}

func (p *PlayerService) applyEventLocked(ev mpv.Event) {
	switch ev.Name {
	case "property-change":
		buffering := p.state.Buffering
		applyProperty(&p.state, ev.Property, ev.Data)
		switch ev.Property {
		case "time-pos":
			if p.seek.awaitingPosition && !p.seek.pending && string(ev.Data) != "null" {
				p.seek.awaitingPosition = false
			}
			fallthrough
		case "demuxer-cache-duration", "cache-speed", "cache-buffering-state":
			p.scheduleLocked()
			return
		}
		if p.state.Buffering != buffering {
			p.stall.edge(p.state.Buffering, time.Now())
		}
	case "file-loaded":
		p.state.EOF = false
		p.state.Error = ""
		p.state.Loading = false
		p.loadSince = time.Time{}
		p.loadStart = 0
		p.loads++
		if p.swap != nil {
			// The switch's position stands until playback restarts there.
			p.settleSwapLocked()
		} else {
			p.seek.pending = false
			// mpv must not be called from its own event goroutine.
			if p.firstLoad != 0 && (p.languages != (trackLanguages{}) || len(p.subs.items) != 0) {
				p.restoring = p.loads
				go p.selectInitialTracks(p.loads)
			}
		}
	case mpv.EventPlaybackRestart:
		// Subsequent time-pos samples describe the new position.
		p.seek.pending = false
		p.held = heldFigures{}
	case "end-file":
		// A switch replaces the playing rendition, which ends with "stop";
		// its position hold has to outlive that.
		if p.swap == nil {
			p.seek.pending = false
			if ev.Reason != "eof" {
				p.seekSaveAt = time.Time{}
			}
		}
		// A replace first ends the previous file ("stop"); only a failure
		// of the new one ends the load.
		switch ev.Reason {
		case "eof":
			p.state.EOF = true
		case "error":
			if p.swapFailedLocked() {
				break
			}
			p.seekSaveAt = time.Time{}
			p.state.Error = "playback failed"
			if p.stream.Archived(p.current.ID) {
				p.state.Error = errArchivedMessage()
			}
			p.state.Loading = false
			p.loadSince = time.Time{}
			p.loadStart = 0
		}
	case mpv.EventShutdown:
		p.seekSaveAt = time.Time{}
		p.state.Running = false
		p.state.Idle = true
		p.state.Paused = false
		p.state.Loading = false
		p.loadSince = time.Time{}
		p.loadStart = 0
		p.dropAudioLocked()
		p.dropSwapLocked()
		// The render context died with the core; the next stage report has
		// to build a new one.
		p.attached = false
	}
	p.markDirtyLocked()
}

func (p *PlayerService) markDirtyLocked() {
	// State() may observe a new play or track menu before the next event tick.
	p.state.Sequence++
	p.fullState = true
	p.scheduleLocked()
}

// Caller holds mu. The last clean tick and the next change decide under
// the same lock who owns the clock, so an idle player needs no timer.
func (p *PlayerService) scheduleLocked() {
	p.dirty = true
	if p.started && !p.emitting {
		p.emitting = true
		p.wg.Go(p.emitLoop)
	}
}

// Each emitter starts with a full snapshot, including after a quiet pause.
// Metadata changes win over all clock updates coalesced into the same tick.
func (p *PlayerService) nextStateLocked(base uint64) (PlayerState, uint64) {
	p.state.Sequence++
	if base == 0 || p.fullState {
		base = p.state.Sequence
	}
	p.fullState = false
	return p.snapshotLocked(), base
}

func (s *PlayerState) progress(base uint64) PlayerProgress {
	return PlayerProgress{Sequence: s.Sequence, Base: base, Position: s.Position,
		CacheSeconds: s.CacheSeconds, CacheSpeed: s.CacheSpeed, BufferPercent: s.BufferPercent}
}

func (p *PlayerService) emitLoop() {
	var base uint64
	ticker := time.NewTicker(stateInterval)
	defer ticker.Stop()

	for {
		select {
		case <-p.stop:
			return
		case <-ticker.C:
			watching := p.checkStall()
			p.mu.Lock()
			if !p.dirty {
				if !watching {
					p.emitting = false
					p.mu.Unlock()
					return
				}
				p.mu.Unlock()
				continue
			}
			state, nextBase := p.nextStateLocked(base)
			base = nextBase
			// Keep reporting while a seek is in flight, so a stale time-pos
			// never replaces the target on screen.
			p.dirty = p.seek.pending
			p.mu.Unlock()
			p.notePicture(state.displayW, state.displayH)
			p.samplePlayback()

			if app := application.Get(); app != nil {
				if state.Sequence == base {
					state.Running = p.mpv.Running()
					app.Event.Emit(EventPlayerState, state)
				} else {
					app.Event.Emit(EventPlayerProgress, state.progress(base))
				}
			}
		}
	}
}

// Sample and write in the same order as seeks and final saves. A held UI
// position is not a sample, nor is the cached time-pos from before a seek.
func (p *PlayerService) samplePlayback() {
	// Don't delay UI events behind a synchronous native command.
	if !p.loadMu.TryLock() {
		p.mu.Lock()
		p.scheduleLocked()
		p.mu.Unlock()
		return
	}
	defer p.loadMu.Unlock()
	p.mu.Lock()
	fresh := !p.seek.pending && !p.seek.awaitingPosition && !p.state.Seeking
	if !p.seekSaveAt.IsZero() && p.state.Paused && time.Now().Before(p.seekSaveAt) {
		// Don't let a large intermediate jump trigger a periodic save either.
		p.scheduleLocked()
		p.mu.Unlock()
		return
	}
	save := fresh && p.track.observe(p.fileID, p.state)
	if !p.seekSaveAt.IsZero() {
		p.seekSaveAt = time.Time{}
		if p.state.Paused {
			// With no fresh time-pos the accepted target is still authoritative.
			p.track.saved = p.track.position
			save = true
		}
	}
	if !save {
		p.mu.Unlock()
		return
	}
	track := p.track
	p.mu.Unlock()
	p.reportPlayback(track)
}

// applyProperty folds one mpv property-change into the state. mpv sends null
// for most numeric properties while idle, which decodes to the zero value and
// is exactly what the UI should show.
func applyProperty(state *PlayerState, name string, data json.RawMessage) {
	switch name {
	case "pause":
		decode(data, &state.Paused)
	case "time-pos":
		decode(data, &state.Position)
	case "duration":
		decode(data, &state.Duration)
	case "volume":
		decode(data, &state.Volume)
	case "mute":
		decode(data, &state.Muted)
	case "width":
		decode(data, &state.Width)
	case "height":
		decode(data, &state.Height)
	case "dwidth":
		decode(data, &state.displayW)
	case "dheight":
		decode(data, &state.displayH)
	case "speed":
		decode(data, &state.Speed)
	case "media-title":
		decode(data, &state.Title)
	case "demuxer-cache-duration":
		decode(data, &state.CacheSeconds)
	case "paused-for-cache":
		decode(data, &state.Buffering)
	case "cache-buffering-state":
		decode(data, &state.BufferPercent)
	case "cache-speed":
		decode(data, &state.CacheSpeed)
	case "seeking":
		decode(data, &state.Seeking)
	case "eof-reached":
		decode(data, &state.EOF)
	case "core-idle":
		decode(data, &state.Idle)
	// mpv keeps these as float32: -0.3 comes back as -0.30000001.
	case "sub-delay":
		decode(data, &state.SubtitleDelay)
		state.SubtitleDelay = math.Round(state.SubtitleDelay*1000) / 1000
	case "audio-delay":
		decode(data, &state.AudioDelay)
		state.AudioDelay = math.Round(state.AudioDelay*1000) / 1000
	}
}

func decode[T any](data json.RawMessage, out *T) {
	var zero T
	if len(data) == 0 || string(data) == "null" {
		*out = zero
		return
	}
	if err := json.Unmarshal(data, out); err != nil {
		*out = zero
	}
}
