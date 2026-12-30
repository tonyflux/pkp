package main

import (
	"strings"

	"github.com/tonyflux/pkp/internal/i18n"
)

type startupAction int

const (
	startupFailed startupAction = iota
	startupClosed
	startupRetry
	startupRestart
	startupLogs
	startupQuit
	startupBack
)

func (a startupAction) label() string {
	switch a {
	case startupRetry:
		return i18n.T("重新加载页面")
	case startupRestart:
		return i18n.T("重启 PKP")
	case startupLogs:
		return i18n.T("查看诊断信息")
	case startupQuit:
		return i18n.T("退出 PKP")
	case startupBack:
		return i18n.T("返回")
	default:
		return i18n.T("关闭提示")
	}
}

type startupDialog struct {
	title, message string
	actions        []startupAction
}

func recoveryDialog(diagnostic string) startupDialog {
	title := i18n.T("PKP 主窗口加载失败")
	if strings.Contains(diagnostic, "WebView2 unavailable") {
		// Navigation can't work without a controller. Never make restart the default.
		return startupDialog{title, i18n.T("WebView2 无法恢复主窗口。建议重启 PKP。"), []startupAction{startupRestart, startupLogs, startupQuit, startupClosed}}
	}
	return startupDialog{title, i18n.T("主窗口仍未就绪。请尝试重新加载页面或重启 PKP。"), []startupAction{startupRetry, startupRestart, startupLogs, startupQuit, startupClosed}}
}

const startupFirstID int32 = 100 // Outside the Win32 standard button IDs.

func startupTaskResult(d startupDialog, hr, id int32) startupAction {
	if hr < 0 {
		return startupFailed
	}
	if id == 2 { // IDCANCEL: Escape, Alt+F4 or window close
		return startupClosed
	}
	if id < startupFirstID || int(id-startupFirstID) >= len(d.actions) {
		return startupFailed
	}
	return d.actions[id-startupFirstID]
}

// The Windows TaskDialog fallback uses two Yes/No branches. Cancel/close
// always dismisses; a failed MessageBox (zero) is never a button press.
func startupFallbackChoice(d startupDialog, result startupAction, prompt func(string) int32) startupAction {
	if result != startupFailed {
		return result
	}
	const cancel, yes, no = 2, 6, 7 // winuser.h: IDCANCEL, IDYES, IDNO
	options := func(y, n string) string {
		return i18n.F("是：%s\n否：%s\n取消：%s", y, n, startupClosed.label())
	}
	first := startupRestart.label()
	if d.actions[0] == startupRetry {
		first = i18n.T("重新加载页面或重启 PKP")
	}
	var y, n startupAction
	switch prompt(d.message + "\n\n" + options(first, i18n.T("查看诊断信息或退出 PKP"))) {
	case yes:
		if d.actions[0] == startupRestart {
			return startupRestart
		}
		y, n = startupRetry, startupRestart
	case no:
		y, n = startupLogs, startupQuit
	case cancel:
		return startupClosed
	default:
		return startupFailed
	}
	switch prompt(options(y.label(), n.label())) {
	case yes:
		return y
	case no:
		return n
	case cancel:
		return startupClosed
	default:
		return startupFailed
	}
}
