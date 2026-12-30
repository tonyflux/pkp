// Package crashlog saves fatal diagnostics locally without uploading them.
package crashlog

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

const monitorArg = "--pkp-crash-monitor"
const monitorEnv = "PKP_INTERNAL_CRASH_MONITOR"
const startupMarkerEnv = "PKP_INTERNAL_CRASH_STARTUP"

var startupOnce sync.Once

// Recorder forwards fatal errors to a separate process, which survives a crash.
type Recorder struct {
	pipe     *os.File
	done     chan error
	mu       sync.Mutex
	ready    map[string]bool
	terminal bool
}

// RunMonitor handles the private helper invocation before the app is started.
func RunMonitor() bool {
	if len(os.Args) != 2 || os.Args[1] != monitorArg || os.Getenv(monitorEnv) != "1" {
		return false
	}
	monitor(os.Stdin, os.Getenv("PKP_INTERNAL_CRASH_VERSION"), os.Getenv("PKP_INTERNAL_CRASH_PID"))
	return true
}

// Start registers Go's fatal output and starts the helper. Normal exits create no report.
func Start(version string) (*Recorder, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	monitor, err := monitorExecutable(exe)
	if err != nil {
		return nil, err
	}
	read, write, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(monitor, monitorArg)
	for _, key := range []string{"HOME", "LOCALAPPDATA", "USERPROFILE", "SYSTEMROOT", "WINDIR", "TMPDIR", "TMP", "TEMP", "XDG_CACHE_HOME"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Env = append(cmd.Env, monitorEnv+"=1", "PKP_INTERNAL_CRASH_VERSION="+version,
		"PKP_INTERNAL_CRASH_PID="+strconv.Itoa(os.Getpid()), startupMarkerEnv+"="+startupMarker)
	cmd.Stdin = read
	if runtime.GOOS != "windows" {
		cmd.Stderr = os.Stderr
	}
	err = cmd.Start()
	if err != nil && runtime.GOOS == "darwin" && monitor != exe {
		// A damaged helper must not cost the host its crash reporting.
		fallback := exec.Command(exe, monitorArg)
		fallback.Env, fallback.Stdin, fallback.Stderr = cmd.Env, read, cmd.Stderr
		cmd = fallback
		err = cmd.Start()
	}
	if err != nil {
		read.Close()
		write.Close()
		return nil, err
	}
	read.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if err = debug.SetCrashOutput(write, debug.CrashOptions{}); err != nil {
		write.Close()
		<-done
		return nil, err
	}
	return &Recorder{pipe: write, done: done}, nil
}

const (
	windowPrefix  = "Window: "
	startupPrefix = "Startup:" // same width: the monitor peeks before reading any fatal output
)

// StartupFailure records the first failed attempt in this process. Keep the
// monitor listening for a later fatal error, which needs its own report.
func (r *Recorder) StartupFailure(diagnostic string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.terminal {
		startupOnce.Do(func() {
			_, _ = fmt.Fprintln(r.pipe, startupPrefix+strconv.Quote(diagnostic))
		})
	}
}

// Window sends only fixed labels to the helper. It keeps the last few events in
// memory so even a runtime panic that bypasses Record gets window context.
func (r *Recorder) Window(name, event string, quitting bool) {
	if r == nil {
		return
	}
	label := name
	switch name {
	case "app", "main", "menubar", "edgedock", "player":
	default:
		if !strings.HasPrefix(name, "viewer-") {
			return
		}
		label = "viewer"
	}
	// Keep the page's readiness with the recorder so explicit show/hide
	// operations and native notifications use the same state, also on reload.
	r.mu.Lock()
	defer r.mu.Unlock()
	switch event {
	case "created", "loading":
		delete(r.ready, name)
	case "ready":
		if r.ready == nil {
			r.ready = make(map[string]bool)
		}
		r.ready[name] = true
	case "loaded", "show", "focus", "hide", "visible", "hidden", "closing", "recovering", "shutdown":
	default:
		return
	}
	_, _ = fmt.Fprintf(r.pipe, windowPrefix+"%s %s ready=%t quitting=%t\n", label, event, r.ready[name] || event == "shutdown", quitting)
	if event == "closing" && label == "viewer" {
		delete(r.ready, name)
	}
}

// Record adds an error that is about to terminate the process without panicking.
func (r *Recorder) Record(stage string, err error) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// The monitor copies everything after this point verbatim into the fatal log.
	r.terminal = true
	_, _ = fmt.Fprintf(r.pipe, "%s: %v\n", stage, err)
}

// Close detaches the runtime output and waits for the helper to finish.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	_ = debug.SetCrashOutput(nil, debug.CrashOptions{})
	_ = r.pipe.Close()
	<-r.done
}

func monitor(input io.Reader, version, pid string) {
	in := bufio.NewReader(input)
	var recent [12]string
	next := 0
	for {
		prefix, _ := in.Peek(len(windowPrefix))
		if len(prefix) == 0 {
			return // EOF with only window events is a normal exit.
		}
		startup := bytes.Equal(prefix, []byte(startupPrefix))
		if !startup && !bytes.Equal(prefix, []byte(windowPrefix)) {
			writeReport(in, version, pid, "", &recent, next)
			return
		}
		line, err := in.ReadString('\n')
		if err != nil {
			return
		}
		if startup {
			if diagnostic, err := strconv.Unquote(strings.TrimSuffix(line[len(startupPrefix):], "\n")); err == nil {
				writeReport(strings.NewReader("startup: main window not ready\n"+diagnostic+"\n"), version, pid, os.Getenv(startupMarkerEnv), &recent, next)
			}
			continue
		}
		recent[next] = line
		next = (next + 1) % len(recent)
	}
}

func writeReport(in io.Reader, version, pid, marker string, recent *[12]string, next int) {
	file, err := createReport(time.Now(), marker)
	if err != nil {
		fmt.Fprintf(os.Stderr, "crash report: %v\n", err)
		_, _ = io.Copy(io.Discard, in)
		return
	}
	if version == "" {
		version = "unknown"
	}
	_, err = fmt.Fprintf(file, "PKP crash report\nTime: %s\nVersion: %s\nOS/arch: %s/%s\nGo: %s\nProcess: %s\n\n", time.Now().Format(time.RFC3339), version, runtime.GOOS, runtime.GOARCH, runtime.Version(), pid)
	for i := range recent {
		if line := recent[(next+i)%len(recent)]; err == nil && line != "" {
			_, err = io.WriteString(file, line)
		}
	}
	if err == nil {
		_, err = io.Copy(file, in)
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if marker != "" {
		if err == nil {
			err = os.Rename(file.Name(), strings.TrimSuffix(file.Name(), ".tmp"))
		}
		if err != nil {
			_ = os.Remove(file.Name())
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "crash report: %v\n", err)
		_, _ = io.Copy(io.Discard, in)
	}
}

func createReport(now time.Time, marker string) (*os.File, error) {
	name := "PKP-Crash-" + now.Format("20060102-150405") + "-*" + marker + ".log"
	// A restarted app may already be scanning. Publish bounded startup reports
	// only when complete; keep fatal output streaming to disk as it arrives.
	if marker != "" {
		name += ".tmp"
	}
	desktop, desktopErr := desktopDir()
	if desktopErr == nil && desktop != "" {
		if file, err := os.CreateTemp(desktop, name); err == nil {
			return file, nil
		} else {
			desktopErr = err
		}
	}
	cache, err := os.UserCacheDir()
	if err == nil && cache != "" {
		dir := filepath.Join(cache, "pkp", "crash-reports")
		if err = os.MkdirAll(dir, 0700); err == nil {
			return os.CreateTemp(dir, name)
		}
	}
	return nil, fmt.Errorf("desktop: %v; cache: %v", desktopErr, err)
}
