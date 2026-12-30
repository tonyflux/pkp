// Command pkp is a high-performance third-party PikPak desktop client.
//
// The webview hosts the library and controls; playback is delegated to
// libmpv, linked into the process and rendering into a native view below
// the webview. It is fed through a loopback HTTP proxy so that every
// upstream request carries the headers the CDN requires while mpv itself
// stays oblivious to them.
//
// Nothing here depends on a PikPak library: the API client in internal/drive
// is written against the HTTP contract using the standard library only.
package main

import (
	"cmp"
	"crypto/ed25519"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io/fs"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/tonyflux/pkp/internal/crashlog"
	"github.com/tonyflux/pkp/internal/foldersync"
	"github.com/tonyflux/pkp/internal/services"
	"github.com/tonyflux/pkp/internal/update"
	"github.com/tonyflux/pkp/internal/winframe"
)

//go:embed all:frontend/dist
var assets embed.FS

func init() {
	// Registering events gives the binding generator typed JS/TS APIs for
	// the state streams instead of opaque payloads.
	application.RegisterEvent[services.PlayerState](services.EventPlayerState)
	application.RegisterEvent[services.PlayerProgress](services.EventPlayerProgress)
	application.RegisterEvent[services.IndexProgress](services.EventIndexProgress)
	application.RegisterEvent[services.UploadTask](services.EventUploadState)
	application.RegisterEvent[services.DownloadTask](services.EventDownloadState)
	application.RegisterEvent[foldersync.Overview](services.EventSyncState)
	application.RegisterEvent[application.Void](services.EventAccounts)
	application.RegisterEvent[uint64](services.EventSignInClosed)
	application.RegisterEvent[uint64](services.EventPasswordCommitting)
	application.RegisterEvent[services.OrganizeProgress](services.EventOrganizeProgress)
	application.RegisterEvent[services.RemoveProgress](services.EventRemoveProgress)
	application.RegisterEvent[services.FileBatchProgress](services.EventFileBatchProgress)
	application.RegisterEvent[services.ShortcutProgress](services.EventShortcutProgress)
	// Organize on Import: an account's arrivals changed.
	application.RegisterEvent[services.InboxChanged](services.EventInboxChanged)
	application.RegisterEvent[services.InboxChanged](services.EventArrivalSuggestionsChanged)
	// AI Assistant: a streamed piece of the model's answer.
	application.RegisterEvent[services.AIDelta](services.EventAIDelta)
	// The separate player window: the main window's session mirrored there,
	// the user's requests sent back, and the window going away.
	application.RegisterEvent[services.PlayerSession](services.EventPlayerSession)
	application.RegisterEvent[services.PlayerCommand](services.EventPlayerCommand)
	application.RegisterEvent[uint](services.EventPlayerWindowClosed)
	// The menu bar panel's state, the desktop edge dock's state, and the main window brought back from them.
	application.RegisterEvent[services.MenuBarState](services.EventMenuBarState)
	application.RegisterEvent[uint64](services.EventMenuBarOpen)
	application.RegisterEvent[uint](services.EventMenuBarWithdraw)
	application.RegisterEvent[services.EdgeDockState](services.EventEdgeDockState)
	// App Lock: locked, unlocked, switched on or off.
	application.RegisterEvent[services.AppLockState](services.EventAppLockState)
	// UI Language: every window switches together.
	application.RegisterEvent[services.LanguageState](services.EventLanguageState)
	// The menu bar's items that act on the page (appmenu.go).
	application.RegisterEvent[string](eventMenuCommand)
	application.RegisterEvent[services.UpdateState](services.EventUpdateState)
	application.RegisterEvent[application.Void](services.EventExternalOpen)
}

// defaultTelemetryAPI hosts usage statistics and optional crash feedback.
// PKP_TELEMETRY_API and PKP_CRASH_API override them independently.
const defaultTelemetryAPI = "https://telemetry.pkpapp.cc"

// PikPak serves subtitle node discovery beside the drive API. A local
// development deployment may override it without changing the account API.
const defaultSubsrelayAPI = "https://api-drive.mypikpak.com"

func subsrelayAPI() string {
	if api, ok := os.LookupEnv("PKP_SUBSRELAY_API"); ok {
		return api
	}
	return defaultSubsrelayAPI
}

// version is the app version, set by the Makefile from Info.plist
// (-X main.version=…); a build without it reports "unknown".
var version string

// licensePublicKey is the base64-encoded 32-byte Ed25519 public key used to
// verify signed /.pkp/license.json roaming documents (-X main.licensePublicKey=…).
var licensePublicKey string

func identityAPI() string {
	if api, ok := os.LookupEnv("PKP_IDENTITY_API"); ok {
		return api
	}
	if releaseBuild {
		return defaultTelemetryAPI
	}
	return ""
}

func licenseAPI() string {
	if api, ok := os.LookupEnv("PKP_LICENSE_API"); ok {
		return api
	}
	if releaseBuild {
		return defaultTelemetryAPI
	}
	return ""
}

func parseLicensePublicKey() ed25519.PublicKey {
	raw := os.Getenv("PKP_LICENSE_PUBLIC_KEY")
	if raw == "" {
		raw = licensePublicKey
	}
	if raw == "" {
		return nil
	}
	key, err := base64.StdEncoding.DecodeString(raw)
	if err != nil || len(key) != ed25519.PublicKeySize {
		slog.Warn("license: invalid Ed25519 public key configured")
		return nil
	}
	return ed25519.PublicKey(key)
}

func telemetryAPI() string {
	if api := os.Getenv("PKP_TELEMETRY_API"); api != "" || !releaseBuild {
		return api
	}
	return defaultTelemetryAPI
}

func crashFeedbackAPI() string {
	if api, ok := os.LookupEnv("PKP_CRASH_API"); ok {
		return api
	}
	if releaseBuild {
		return defaultTelemetryAPI
	}
	return ""
}

// instanceID names the one PKP process allowed per config dir: the bundle id
// plus a digest of the dir, or the bare bundle id when there is none.
func instanceID(configDir string) string {
	if configDir == "" {
		return "com.pkp.desktop"
	}
	sum := sha256.Sum256([]byte(configDir))
	if runtime.GOOS == "linux" {
		// Every well-known D-Bus name element must start with a letter.
		return "com.pkp.desktop.profile_" + hex.EncodeToString(sum[:6])
	}
	return "com.pkp.desktop." + hex.EncodeToString(sum[:6])
}

func acquireUpdateInstallLock(hold func() (func(), error), notify func(), record func(string, error)) (release func(), ok bool, err error) {
	release, err = hold()
	if err == nil {
		return release, true, nil
	}
	if errors.Is(err, update.ErrInstallInProgress) {
		notify()
		return nil, false, nil
	}
	record("update install lock", err)
	return nil, false, err
}

func main() {
	waitForRestartParent()
	if crashlog.RunMonitor() {
		return
	}
	if runUpdateWatcher() {
		return
	}
	if runInstallBusyNotice() {
		return
	}
	releaseInstallLock, ok, err := acquireUpdateInstallLock(
		holdUpdateInstallLock,
		notifyUpdateInstallInProgress,
		func(stage string, recErr error) {
			if c, cErr := crashlog.Start(cmp.Or(version, "unknown")); cErr == nil && c != nil {
				c.Record(stage, recErr)
				c.Close()
			}
		},
	)
	if err != nil {
		log.Fatal(err)
	}
	if !ok {
		return
	}
	defer releaseInstallLock()

	crashes, crashErr := crashlog.Start(cmp.Or(version, "unknown"))
	if crashErr != nil {
		log.Printf("crash reporting unavailable: %v", crashErr)
	}
	defer crashes.Close()
	if runtime.GOOS == "windows" && crashes != nil {
		out := log.Writer()
		log.SetOutput(webViewLog{out, crashes})
		defer log.SetOutput(out)
	}
	player := services.NewPlayerService(services.PlayerOptions{})

	library := services.NewDriveService(services.DriveOptions{
		// The default profile is drive.AndroidProfile; see THIRD_PARTY.md for
		// public comparison evidence and the maintainer's reuse confirmation.
		ConfigDir:        os.Getenv("PKP_CONFIG_DIR"),
		APIBaseURL:       os.Getenv("PKP_DRIVE_API"),
		AuthBaseURL:      os.Getenv("PKP_AUTH_API"),
		SubsrelayURL:     subsrelayAPI(),
		IdentityAPIURL:   identityAPI(),
		PersonalAPIURL:   "https://personal.pkpapp.cc",
		LicenseAPIURL:    licenseAPI(),
		LicensePublicKey: parseLicensePublicKey(),
	}, player)
	// UI Language before anything Go says reaches the user.
	library.ApplyLanguage()
	appearance := services.NewAppearanceService(os.Getenv("PKP_CONFIG_DIR"))
	// Closing the window keeps PKP in the menu bar; quitting asks first when
	// local transfers or unsubmitted input would be lost.
	menu := services.NewMenuBarService(library, player, crashes)
	// App Lock: with it on, PKP starts locked; while it holds, the
	// pages' calls into Go wait at the gate below.
	lock := services.NewAppLockService(library, player, menu)
	// System Notifications: transfers, cloud adds and runs that end while the user is
	// elsewhere are told by the system.
	notify := services.NewNotifyService(library, menu, lock)
	// Anonymous Usage Statistics: default-on daily active installations with opt-out, never feature activity.
	telemetry := services.NewTelemetryService(library, telemetryAPI(), cmp.Or(version, "unknown"))
	library.SetOnSignIn(telemetry.RecordActivity)
	crashFeedback := services.NewCrashFeedbackService(library, crashFeedbackAPI())
	updates := services.NewUpdateService(library, menu, lock, cmp.Or(version, "unknown"), releaseBuild)
	external := services.NewExternalOpenService()
	workingDir, _ := os.Getwd()
	lan := services.NewLANService(library)

	// The config dir names this profile's single instance and keeps the last
	// normal frame beside the settings. Without one the window is still
	// placed; nothing is remembered.
	configDir, configErr := services.ResolveConfigDir(os.Getenv("PKP_CONFIG_DIR"))
	edgeDockDir := ""
	if configErr == nil {
		edgeDockDir = configDir
	}
	edgeDock := services.NewEdgeDockService(library, player, menu, lock, edgeDockDir)

	// Give Wails the document root so it needn't walk every embedded asset
	// looking for index.html before creating the first WebView.
	dist, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		crashes.Record("frontend assets", err)
		log.Fatal(err)
	}
	var frame *winframe.Keeper
	app := newApplication(application.Options{
		Name:        "pkp",
		Description: "High-performance PikPak desktop client",
		RawMessageHandler: func(window application.Window, message string, _ *application.OriginInfo) {
			if window.Name() == "main" {
				frame.StartupMessage(message)
			}
		},
		ErrorHandler: func(err error) {
			if runtime.GOOS == "windows" && frame != nil {
				checkWindowRecovery(frame, err.Error())
			}
			recordWindowError(crashes, err)
			slog.Error("wails", "error", err)
		},
		Services: []application.Service{
			application.NewService(player),
			application.NewService(library),
			// Also serves the custom wallpaper to the page, under its route.
			application.NewServiceWithOptions(appearance, application.ServiceOptions{Route: services.AppearanceRoute}),
			application.NewService(menu),
			application.NewService(lock),
			application.NewService(notify),
			application.NewService(telemetry),
			application.NewService(crashFeedback),
			application.NewService(updates),
			application.NewService(external),
			application.NewService(lan),
			application.NewService(edgeDock),
		},
		Assets: application.AssetOptions{
			Handler: pageAssets(application.AssetFileServerFS(dist), func() mainDocument { return frame }, func(name string, page uint) {
				crashes.Window(name, "loading", false)
				switch name {
				case "menubar":
					menu.PanelLoading()
				case "edgedock":
					edgeDock.PageLoading()
				}
			}),
			Middleware: services.LockGate(lock),
		},
		ShouldQuit: menu.ShouldQuit,
		PostShutdown: func() {
			if menu.RestartRequested() {
				restartPKP()
			}
		},
		// Opening PKP again while it runs brings the running one's window
		// back instead of a second process over the same journals. One per
		// config dir: PKP_CONFIG_DIR keeps a test profile apart.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: instanceID(configDir),
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if len(data.Args) <= 1 {
					menu.Open("app", "", "")
					return
				}
				external.OpenArgs(data.Args, data.WorkingDir)
			},
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		Linux: application.LinuxOptions{
			ApplicationID: "com.pkp.desktop",
			ProgramName:   "pkp",
		},
	})

	watchCrashWindows(app, crashes)
	window := application.NewWindow(application.WebviewWindowOptions{
		Name:  "main",
		Title: "PKP",
		// The frame is decided by winframe once the screens are known; the
		// window stays hidden until then so it never jumps. This size is
		// only what an unplaceable window falls back to.
		Hidden: true,
		Width:  1100,
		Height: 760,
		Mac: application.MacWindow{
			InvisibleTitleBarHeight: 50,
			Backdrop:                application.MacBackdropTranslucent,
			TitleBar:                application.MacTitleBarHiddenInset,
		},
		// Opaque until a page shows the stage: on Windows the webview turns
		// see-through only then (PlayerService.followStage), since a
		// transparent WebView2 draws no backdrop-filter blur.
		BackgroundColour: application.NewRGB(14, 16, 24),
		URL:              "/",
		// Files dragged from Finder onto a [data-file-drop-target] element
		// arrive as WindowFilesDropped below.
		EnableFileDrop: true,
	})
	app.Window.Add(window) // winframe starts it once the application loop is running.

	// First, before the player's and the frame keeper's closing hooks: a
	// close that only hides the window must not reach them.
	menu.Attach(app, window)
	lock.Attach(app, window)
	edgeDock.Attach(app)
	services.AttachWindowThemeSync(app)
	notify.Attach(app)
	updates.Attach(app)
	external.Attach(app, menu, workingDir)
	// The macOS menu bar, in UI Language; its page commands bring the window
	// back first, as the Dock does.
	attachAppMenu(app, func() { menu.Open("app", "", "") })

	framePath := ""
	if configErr == nil {
		framePath = filepath.Join(configDir, winframe.FileName)
	} else {
		slog.Warn("window: frame will not be remembered", "error", configErr)
	}
	var usable atomic.Uint64
	frame = winframe.Attach(app, window, framePath, slog.Default(), winframe.PageHooks{
		Loading: func(page uint) {
			usable.Store(0)
			menu.MainPageLoading(page)
			external.PageLoading(page)
		},
		Placed: menu.MainWindowReady, Hidden: menu.MainHidden, Locked: lock.Locked,
		Suspended: external.PageSuspended,
		Usable: func(page uint, surface string) {
			crashes.Window("main", "ready", false)
			if surface != "locked" {
				external.PageReady(page)
			}
			if surface == "visible" {
				usable.Store(uint64(page))
				go menu.ResumeMainOpens(page)
			}
		},
		Failed: func(diagnostic string) {
			crashes.StartupFailure(diagnostic)
			recoverMainWindow(app, menu, frame, diagnostic)
		},
	})
	menu.SetPageUsable(func(page uint) bool { return page != 0 && usable.Load() == uint64(page) })
	menu.SetMainWake(frame.Wake)
	app.Event.On(services.EventAppLockState, func(*application.CustomEvent) { frame.Wake(0) })

	// A drop on the file list uploads into the folder the list shows, of the
	// account it shows. The target element names them in data-upload-parent
	// (empty is the root) and data-upload-account; the queue's own events
	// carry the outcome to the page.
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		target := event.Context().DropTargetDetails()
		if target == nil {
			return
		}
		parent, ok := target.Attributes["data-upload-parent"]
		if !ok {
			return
		}
		account := target.Attributes["data-upload-account"]
		result, err := library.UploadFiles(account, event.Context().DroppedFiles(), parent)
		if err != nil {
			log.Printf("upload: %v", err)
			return
		}
		for _, failure := range result.Failed {
			log.Printf("upload: %s: %s", failure.Name, failure.Error)
		}
	})

	// The video surface lives inside this window's content view, below the
	// webview, unless the separate player window has borrowed it. The service
	// cannot look the window up on its own.
	player.AttachWindow(window)

	// The page's own image loads (thumbnails, avatars) are WebKit's, not Go's, so
	// Network & Proxy has to be told to the WKWebView as well. It exists only
	// once the window's runtime reports in — ApplicationStarted still races
	// the native window's creation — and applying it again is harmless, so
	// a reopened window is covered too.
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		library.AttachWebview(window)
	})

	// Queue before Run; delivery waits for ApplicationStarted, and then for
	// the page to stage each request and acknowledge it.
	external.OpenArgs(os.Args, workingDir)

	if err := app.Run(); err != nil {
		crashes.Record("application run", err)
		log.Fatal(err)
	}
}
