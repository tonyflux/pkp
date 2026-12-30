package services

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/tonyflux/pkp/internal/download"
	"github.com/tonyflux/pkp/internal/drive"
	"github.com/tonyflux/pkp/internal/transferstats"
	"github.com/tonyflux/pkp/internal/upload"
)

func up(account, id, state, updated string) UploadTask {
	return UploadTask{Task: upload.Task{ID: id, Name: id, State: state, UpdatedAt: updated}, Account: account}
}

func down(account, id, state, updated string) DownloadTask {
	return DownloadTask{Task: download.Task{ID: id, Name: id, State: state, UpdatedAt: updated}, Account: account}
}

func itemID(it MenuBarItem) string {
	switch it.Kind {
	case "upload":
		return it.Upload.ID
	case "download":
		return it.Download.ID
	case "cloud":
		return it.Task.ID
	}
	return ""
}

// Build the same per-queue candidates as State, including running fixtures
// that would otherwise be converted to interrupted on journal restore.
func summarize(uploads []UploadTask, downloads []DownloadTask, accounts []Account, cloud cloudRead, arrivals []Arrival) MenuBarState {
	locals := menuLocals{blocked: map[string]bool{}}
	for _, current := range []bool{true, false} {
		for _, a := range accounts {
			if a.Current != current {
				continue
			}
			locals.account(a)
			var down, up transferstats.Index
			for i, t := range downloads {
				if t.Account == a.ID {
					down.Set(t.ID, i, t.State, t.UpdatedAt, t.Error, t.Size, t.Done)
				}
			}
			for i, t := range uploads {
				if t.Account == a.ID {
					up.Set(t.ID, i, t.State, t.UpdatedAt, t.Error, t.Size, t.Done)
				}
			}
			if n, f, id := down.Summary(); id != "" {
				for _, t := range downloads {
					if t.Account == a.ID && t.ID == id {
						locals.download(a, n, f, t.Task)
					}
				}
			}
			if n, f, id := up.Summary(); id != "" {
				for _, t := range uploads {
					if t.Account == a.ID && t.ID == id {
						locals.upload(a, n, f, t.Task)
					}
				}
			}
		}
	}
	return locals.summary(cloud, arrivals)
}

func TestMenuBarSummaryPicksWhatNeedsTheUser(t *testing.T) {
	accounts := []Account{{ID: "a"}, {ID: "b", Current: true}, {ID: "c", NeedsPassword: true}}
	const t1, t2, t3 = "2026-10-16T10:00:00+08:00", "2026-10-16T11:00:00+08:00", "2026-10-16T03:30:00Z"

	cases := []struct {
		name      string
		uploads   []UploadTask
		downloads []DownloadTask
		cloud     cloudRead
		item      string
		blocked   bool
		running   int
		attention int
		state     string
	}{
		{
			name:      "the account on screen's moving transfer before another account's",
			uploads:   []UploadTask{up("a", "u-a", upload.StateUploading, t1), up("b", "u-b", upload.StateUploading, t1)},
			downloads: []DownloadTask{down("a", "d-a", download.StateDownloading, t1)},
			item:      "u-b", running: 3, state: "",
		},
		{
			name:      "moving beats a failure, the failure is still counted",
			uploads:   []UploadTask{up("b", "failed", upload.StateFailed, t2)},
			downloads: []DownloadTask{down("a", "moving", download.StateDownloading, t1)},
			item:      "moving", running: 1, attention: 1,
		},
		{
			name: "the newest failure or interruption, across accounts and kinds",
			uploads: []UploadTask{
				up("b", "old", upload.StateFailed, t1),
				up("a", "newest", upload.StateInterrupted, t2),
			},
			// 03:30Z is 11:30+08:00: later than t2 although the text sorts first.
			downloads: []DownloadTask{down("a", "utc", download.StateFailed, t3)},
			item:      "utc", attention: 3,
		},
		{
			name:    "an account that needs signing in marks its transfer blocked",
			uploads: []UploadTask{up("c", "parked", upload.StateInterrupted, t1)},
			item:    "parked", blocked: true, attention: 1,
		},
		{
			name:      "cancelled and done need nothing",
			uploads:   []UploadTask{up("b", "x", upload.StateCancelled, t1), up("b", "y", upload.StateDone, t2)},
			downloads: []DownloadTask{down("b", "z", download.StateCancelled, t1)},
			item:      "",
		},
		{
			name:    "a moving cloud task before local ones that only wait",
			uploads: []UploadTask{up("b", "queued", upload.StateQueued, t1)},
			cloud: cloudRead{read: true, tasks: []TaskSummary{
				{ID: "pending", Phase: drive.PhasePending, Account: "a"},
				{ID: "cloud", Phase: drive.PhaseRunning, Account: "a"},
			}},
			item: "cloud", running: 3, state: "ok",
		},
		{
			name:      "waiting before paused; paused still counts as under way",
			downloads: []DownloadTask{down("b", "paused", download.StatePaused, t1), down("a", "queued", download.StateQueued, t1)},
			item:      "queued", running: 2,
		},
		{
			name:  "a cloud read that failed for an account is unknown, not zero",
			cloud: cloudRead{read: true, failed: true},
			item:  "", state: "unknown",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := summarize(tc.uploads, tc.downloads, accounts, tc.cloud, nil)
			if got := itemID(s.Item); got != tc.item {
				t.Errorf("item = %q, want %q", got, tc.item)
			}
			if s.Item.Blocked != tc.blocked {
				t.Errorf("blocked = %v, want %v", s.Item.Blocked, tc.blocked)
			}
			if s.Running != tc.running || s.Attention != tc.attention {
				t.Errorf("running, attention = %d, %d; want %d, %d", s.Running, s.Attention, tc.running, tc.attention)
			}
			if s.Inbox != 0 || s.InboxItem != nil {
				t.Errorf("inbox = %d, %+v without arrivals", s.Inbox, s.InboxItem)
			}
			if s.Cloud != tc.state {
				t.Errorf("cloud = %q, want %q", s.Cloud, tc.state)
			}
			if s.Account != "b" {
				t.Errorf("account = %q, want the current one", s.Account)
			}
		})
	}
}

func TestMenuBarSummaryCountsArrivalsBelowLocalAttention(t *testing.T) {
	accounts := []Account{{ID: "a"}, {ID: "b", Current: true}}
	arrival := func(account, id, state, at string) Arrival {
		return Arrival{ID: id, Account: account, State: state, CompletedAt: at, Source: "cloud", HasSuggestions: true}
	}
	arrivals := []Arrival{
		arrival("a", "a-newest", ArrivalNew, "2026-10-16T12:00:00+08:00"),
		arrival("b", "b-old", ArrivalNew, "2026-10-16T09:00:00+08:00"),
		// 02:30Z is 10:30+08:00: the on-screen account's newest.
		arrival("b", "b-new", ArrivalNew, "2026-10-16T02:30:00Z"),
		arrival("b", "b-done", ArrivalOrganized, "2026-10-16T13:00:00+08:00"),
		arrival("b", "b-dismissed", ArrivalDismissed, "2026-10-16T13:00:00+08:00"),
		arrival("gone", "gone", ArrivalNew, "2026-10-16T13:00:00+08:00"),
		{ID: "no-suggestions", Account: "b", State: ArrivalNew, CompletedAt: "2026-10-16T14:00:00+08:00"},
	}

	s := summarize(nil, nil, accounts, cloudRead{}, arrivals)
	if s.Inbox != 3 {
		t.Errorf("inbox = %d, want the 3 new arrivals of accounts still here", s.Inbox)
	}
	if s.InboxItem == nil || s.InboxItem.ID != "b-new" {
		t.Errorf("inbox item = %+v, want the on-screen account's newest", s.InboxItem)
	}
	if s.Item.Kind != "" || s.Attention != 0 {
		t.Errorf("arrivals changed the transfer item: %+v", s)
	}
	if !attentionOn(s) || badgeLabel(s) != "PKP，有 3 个新文件待整理" {
		t.Errorf("dot, label = %v, %q; want the arrivals named", attentionOn(s), badgeLabel(s))
	}

	// Only another account has some: its newest.
	s = summarize(nil, nil, accounts, cloudRead{}, arrivals[:1])
	if s.InboxItem == nil || s.InboxItem.ID != "a-newest" {
		t.Errorf("inbox item = %+v, want a-newest", s.InboxItem)
	}

	// A stopped transfer outranks them: the item and the label are its.
	s = summarize([]UploadTask{up("a", "failed", upload.StateFailed, "2026-10-16T08:00:00+08:00")}, nil, accounts, cloudRead{}, arrivals)
	if itemID(s.Item) != "failed" || s.Attention != 1 || s.Inbox != 3 {
		t.Errorf("item, attention, inbox = %q, %d, %d", itemID(s.Item), s.Attention, s.Inbox)
	}
	if !attentionOn(s) || badgeLabel(s) != "PKP，1 项传输需要处理" {
		t.Errorf("dot, label = %v, %q; want the transfer first", attentionOn(s), badgeLabel(s))
	}

	// A moving transfer only: no dot; with arrivals the dot is theirs.
	moving := []UploadTask{up("b", "moving", upload.StateUploading, "2026-10-16T08:00:00+08:00")}
	if s = summarize(moving, nil, accounts, cloudRead{}, nil); attentionOn(s) {
		t.Error("a moving transfer lit the dot")
	}
	if s = summarize(moving, nil, accounts, cloudRead{}, arrivals); !attentionOn(s) || badgeLabel(s) != "PKP，有 3 个新文件待整理" {
		t.Errorf("dot, label = %v, %q", attentionOn(s), badgeLabel(s))
	}
}

func TestMenuBarIgnoresArrivalsWithoutSuggestions(t *testing.T) {
	s := summarize(nil, nil, []Account{{ID: "a", Current: true}}, cloudRead{}, []Arrival{{ID: "unknown", Account: "a", State: ArrivalNew}})
	if s.Inbox != 0 || s.InboxItem != nil || attentionOn(s) {
		t.Fatalf("an arrival without suggestions prompted the user: %+v", s)
	}
}

func TestRecoveryQuitDecision(t *testing.T) {
	for _, restart := range []bool{false, true} {
		m := NewMenuBarService(&DriveService{configDir: t.TempDir()}, nil, nil)
		if !m.BeginRecovery(nil) {
			t.Fatal("recovery decision rejected")
		}
		m.QuitForRecovery(restart, func() { t.Error("approved quit reported as cancelled") })
		if m.RestartRequested() || m.queueQuit(&quitIntent{install: func() error { return nil }}) {
			t.Fatal("a pending decision authorized restart or admitted an installer")
		}
		if !m.shouldQuit(false) || m.RestartRequested() != restart {
			t.Fatalf("wrong action after recovery confirmation: restart=%v", restart)
		}
		if !m.shouldQuit(true) || m.RestartRequested() {
			t.Fatal("system shutdown must override a restart")
		}
	}
}

func TestCancelledRecoveryCannotRestartOnLaterQuit(t *testing.T) {
	m := NewMenuBarService(&DriveService{configDir: t.TempDir()}, nil, nil)
	cancelled := 0
	m.BeginRecovery(nil)
	m.QuitForRecovery(true, func() { cancelled++ })
	m.asking = true
	if m.shouldQuit(false) || m.RestartRequested() {
		t.Fatal("second quit bypassed an open warning")
	}
	m.answerQuit(quitDeclined)
	if cancelled != 1 || !m.shouldQuit(false) || m.RestartRequested() {
		t.Fatal("cancel did not restore the recovery UI or leaked restart into a later quit")
	}
}

func TestRecoveryQuitRejectedDuringUpdate(t *testing.T) {
	m := &MenuBarService{}
	installed, cancelled := false, false
	m.queueQuit(&quitIntent{install: func() error { installed = true; return nil }})
	if m.queueQuit(&quitIntent{restart: true}) {
		t.Fatal("recovery replaced an accepted installer")
	}
	if m.BeginRecovery(func() { cancelled = true }) {
		t.Fatal("recovery opened over the installer")
	}
	m.QuitForRecovery(true, func() { cancelled = true })
	if !m.approveQuit() || !installed || cancelled || m.RestartRequested() {
		t.Fatal("recovery rejection changed the update's quit decision")
	}
}

func TestRecoverySuspendedUntilQuitCancelled(t *testing.T) {
	for _, reason := range []string{"ordinary", "install", "install failed", "shutdown"} {
		t.Run(reason, func(t *testing.T) {
			m := &MenuBarService{}
			resumed, aborted := 0, 0
			resume := func() {
				resumed++
				if !m.BeginRecovery(nil) {
					t.Fatal("quit did not release the dialog")
				}
			}
			if reason != "ordinary" {
				m.queueQuit(&quitIntent{install: func() error {
					if m.BeginRecovery(resume) || m.shouldQuit(false) {
						t.Fatal("opened another modal during installer handoff")
					}
					return errors.New("installer declined")
				}, cancel: func() { aborted++ }})
				if m.BeginRecovery(resume) {
					t.Fatal("recovery bypassed a queued update")
				}
			}
			m.asking = true
			if m.BeginRecovery(resume) || m.shouldQuit(false) || resumed != 0 {
				t.Fatal("question was not exclusive")
			}
			switch reason {
			case "shutdown":
				if !m.shouldQuit(true) || aborted != 1 || resumed != 0 || m.BeginRecovery(resume) {
					t.Fatal("system quit interrupted or reopened recovery")
				}
				return
			case "install failed":
				if m.approveQuit() || aborted != 0 {
					t.Fatal("failed installer was aborted twice or forced quit")
				}
			default:
				m.answerQuit(quitDeclined)
				if reason == "install" && aborted != 1 {
					t.Fatal("recovery displaced the installer's cancellation")
				}
			}
			if resumed != 1 || m.shouldQuit(false) || m.BeginRecovery(resume) {
				t.Fatal("cancelled quit did not restore exactly one recovery")
			}
		})
	}
}

func TestRecoveryUnavailableWaitsForExplicitOpen(t *testing.T) {
	for _, reason := range []string{"recovery", "confirmation"} {
		t.Run(reason, func(t *testing.T) {
			m := NewMenuBarService(nil, nil, nil)
			resumed := 0
			reopen := func() { resumed++ }
			if !m.BeginRecovery(reopen) || m.shouldQuit(false) {
				t.Fatal("another quit bypassed recovery")
			}
			if reason == "confirmation" {
				m.QuitForRecovery(true, reopen)
				m.asking = true
				m.answerQuit(quitUnavailable)
			} else {
				m.EndRecovery(reopen)
			}
			if resumed != 0 || m.RestartRequested() || m.quitting.Load() {
				t.Fatal("dialog failure restarted, quit or automatically reopened")
			}
			m.Open("app", "", "")
			m.Open("app", "", "")
			if resumed != 1 || !m.BeginRecovery(reopen) || !m.shouldQuit(true) || m.EndRecovery(nil) {
				t.Fatal("reopen was lost, duplicated or survived shutdown")
			}
		})
	}
}

func TestRecoveryCompetesWithInstall(t *testing.T) {
	m := &MenuBarService{}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var recovery, update bool
	wg.Go(func() { <-start; recovery = m.BeginRecovery(nil) })
	wg.Go(func() { <-start; update = m.queueQuit(&quitIntent{install: func() error { return nil }}) })
	close(start)
	wg.Wait()
	if recovery == update {
		t.Fatalf("expected one modal owner; recovery=%v update=%v", recovery, update)
	}
}

func TestRecoveryKeepsDraftWarningUntilNewDocument(t *testing.T) {
	m := &MenuBarService{main: &menuWindowRecorder{}, drive: &DriveService{}}
	ctx := previewTestContext(m.main)
	m.MainPageLoading(1)
	m.SetUnsaved(ctx, 1, "draft")
	m.MainPageLoading(2) // reserved, but navigation has not issued a GET
	m.SetUnsaved(ctx, 1, "")
	if quitQuestion(nil, nil, m.unsaved) == "" {
		t.Fatal("recovery quit could silently discard the draft")
	}
	m.SetUnsaved(ctx, 2, "")
	if quitQuestion(nil, nil, m.unsaved) != "" {
		t.Fatal("warning outlived replacement document")
	}
}

func TestMenuBarDeferredWorkspaceOpen(t *testing.T) {
	main := &menuWindowRecorder{}
	m := NewMenuBarService(&DriveService{}, nil, nil)
	m.main, m.dispatch = main, func(fn func()) { fn() }
	var ready, watched uint
	m.SetMainWake(func(page uint) {
		if watched == 0 && (len(main.calls) != 0 || main.wakes != 0) {
			t.Fatal("watcher started after window display or delivery")
		}
		watched = page
	})
	m.SetPageUsable(func(page uint) bool { return page == ready })
	m.hidden.Store(true)
	m.MainPageLoading(1)
	m.MainWindowReady(1)
	if !m.MainHidden() || watched != 0 {
		t.Fatal("hidden startup armed a workspace timer")
	}
	m.Open("files", "", "")
	ctx := previewTestContext(main)
	if watched != 1 || m.MainHidden() || m.NextOpen(ctx, 1) != nil {
		t.Fatal("wake skipped the timer or exposed an early delivery")
	}
	before := main.wakes
	m.ResumeMainOpens(2)
	if main.wakes != before {
		t.Fatal("a different document resumed the queue")
	}
	ready = 1
	m.ResumeMainOpens(1)
	if got := m.NextOpen(ctx, 1); main.wakes != before+1 || got == nil || got.Target != "files" {
		t.Fatal("workspace failed to receive the pending destination")
	}
}

func TestMenuBarQuitAsksOnlyWhenSomethingStops(t *testing.T) {
	cases := []struct {
		name      string
		uploads   []UploadTask
		downloads []DownloadTask
		unsaved   string
		want      []string
	}{
		{
			name:      "finished, failed and paused transfers do not stop",
			uploads:   []UploadTask{up("a", "1", upload.StateDone, ""), up("a", "2", upload.StateFailed, "")},
			downloads: []DownloadTask{down("a", "3", download.StatePaused, ""), down("a", "4", download.StateInterrupted, "")},
			want:      nil,
		},
		{
			name:      "one download, in the design's words",
			downloads: []DownloadTask{down("a", "1", download.StateDownloading, "")},
			want:      []string{"还有 1 项下载正在电脑上进行，退出会直接中断；云端离线任务不受影响。"},
		},
		{
			name:      "queued ones stop too, every account's",
			uploads:   []UploadTask{up("a", "1", upload.StateQueued, ""), up("b", "2", upload.StateUploading, "")},
			downloads: []DownloadTask{down("b", "3", download.StateQueued, "")},
			want:      []string{"1 项下载和 2 项上传正在电脑上进行", "云端离线任务不受影响"},
		},
		{
			name:    "unsubmitted input alone",
			unsaved: "云添加的链接",
			want:    []string{"云添加的链接还没提交，退出的话不会保留。"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := quitQuestion(tc.uploads, tc.downloads, tc.unsaved)
			if tc.want == nil {
				if got != "" {
					t.Fatalf("asked %q, want no question", got)
				}
				return
			}
			for _, part := range tc.want {
				if !strings.Contains(got, part) {
					t.Errorf("question %q lacks %q", got, part)
				}
			}
		})
	}
}
