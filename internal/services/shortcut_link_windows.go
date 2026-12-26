package services

import (
	"bytes"
	"embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed shortcuticons/*.ico
var shortcutIcons embed.FS

type shortcutPlatform struct {
	exe   string
	icons map[string]string
}

func (b *shortcutBatch) shortcutData(category, key string) ([]byte, error) {
	if b.icons == nil {
		b.icons = make(map[string]string)
		if exe, err := os.Executable(); err == nil {
			b.exe = shortcutPath(exe)
		}
	}
	if b.exe == "" {
		return nil, errShortcutSave
	}
	icon, checked := b.icons[category]
	if !checked {
		name := "shortcut-v1-" + category + ".ico"
		data, err := shortcutIcons.ReadFile("shortcuticons/" + category + ".ico")
		if err == nil && installShortcutIcon(b.private, name, data) == nil {
			icon = filepath.Join(b.config, name)
		}
		b.icons[category] = icon // Cache failures too, but only for this batch.
	}
	if icon == "" {
		return nil, errShortcutSave
	}
	return shellLink(b.exe, icon, shortcutArg+key)
}

// Serialize only local icon I/O, never COM or the cloud lookups between items.
var shortcutIconMu sync.Mutex

func installShortcutIcon(root *os.Root, name string, data []byte) error {
	shortcutIconMu.Lock()
	defer shortcutIconMu.Unlock()
	stale, err := checkShortcutIcon(root, name, data)
	if stale == nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return publishShortcutIcon(root, name, data, stale)
}

func publishShortcutIcon(root *os.Root, name string, data []byte, stale os.FileInfo) error {
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	h, err := openPublishHandle(dir, ".pkp-"+randomLocalID(), windows.FILE_CREATE,
		windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, windows.FILE_WRITE_DATA|windows.DELETE, windows.FILE_SHARE_READ)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err = windows.WriteFile(h, data, &n, nil); err == nil && int(n) != len(data) {
		err = errShortcutSave
	}
	if err != nil {
		return errors.Join(err, deleteIconHandle(h))
	}
	if stale != nil {
		err = retireShortcutIcon(dir, name, stale)
	}
	if err == nil {
		err = renameHandleExclusive(h, dir, name)
	}
	if err == nil {
		return nil
	}
	if cleanup := deleteIconHandle(h); cleanup != nil {
		return errors.Join(err, cleanup)
	}
	// Another publisher may have won either race. Never repair a replacement here.
	if bad, check := checkShortcutIcon(root, name, data); check == nil && bad == nil {
		return nil
	}
	return err
}

// Only a single-link regular file with incorrect bytes is eligible for repair.
func checkShortcutIcon(root *os.Root, name string, data []byte) (stale os.FileInfo, err error) {
	// os.Root may resolve an in-root symlink. Reject the directory entry itself.
	entry, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !entry.Mode().IsRegular() {
		return nil, errShortcutSave
	}
	f, err := root.OpenFile(name, os.O_RDONLY|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, entry) || !shortcutSingleLink(f, info) {
		return nil, errShortcutSave
	}
	if info.Size() == int64(len(data)) {
		buf := make([]byte, len(data))
		if _, err := io.ReadFull(f, buf); err != nil {
			return nil, err
		}
		if bytes.Equal(buf, data) {
			return nil, nil
		}
	}
	return info, nil
}

// Pin the exact damaged file before deleting it. A late arrival at the vacated
// name is protected by the subsequent no-replace rename.
func retireShortcutIcon(dir *os.File, name string, stale os.FileInfo) error {
	h, err := openPublishHandle(dir, name, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT,
		windows.DELETE|windows.FILE_READ_ATTRIBUTES, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), name)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !os.SameFile(info, stale) || info.Size() != stale.Size() || !info.ModTime().Equal(stale.ModTime()) ||
		!info.Mode().IsRegular() || !shortcutSingleLink(f, info) {
		return errShortcutSave
	}
	return deleteIconHandle(h)
}

func deleteIconHandle(h windows.Handle) error {
	remove := byte(1)
	return windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
}

// Explorer puts the actual .lnk location in STARTUPINFO, not argv. Capture
// before Wails forwards argv to an existing instance. Never infer it from cwd.
func init() {
	if len(os.Args) != 2 || !strings.HasPrefix(os.Args[1], shortcutArg) || !validShortcutKey(os.Args[1][len(shortcutArg):]) {
		return
	}
	const titleIsLinkName = 0x800
	var si windows.StartupInfo
	if windows.GetStartupInfo(&si) == nil && si.Flags&titleIsLinkName != 0 && si.Title != nil {
		path := shortcutPath(windows.UTF16PtrToString(si.Title))
		if strings.EqualFold(filepath.Ext(path), ".lnk") {
			os.Args[1] = path
		}
	}
}

var (
	linkOLE    = windows.NewLazySystemDLL("ole32.dll")
	linkInit   = linkOLE.NewProc("CoInitializeEx")
	linkDone   = linkOLE.NewProc("CoUninitialize")
	linkCreate = linkOLE.NewProc("CoCreateInstance")
	linkStream = linkOLE.NewProc("CreateStreamOnHGlobal")
)

type linkCOM struct{ table *[21]uintptr }

//go:uintptrescapes
func (o *linkCOM) call(slot int, args ...uintptr) int32 {
	r, _, _ := syscall.SyscallN(o.table[slot], append([]uintptr{uintptr(unsafe.Pointer(o))}, args...)...)
	return int32(r)
}

var desktopRefresh desktopRefresher

// Explorer can miss a new .lnk even after SHCNE_CREATE.
func shortcutsCreated(directory string) {
	desktop, err := windows.KnownFolderPath(windows.FOLDERID_Desktop, windows.KF_FLAG_DONT_VERIFY)
	if err == nil {
		desktopRefresh.request(directory, desktop, refreshDesktop)
	}
}

// Hold the apartment on its OS thread. RPC_E_CHANGED_MODE means the host
// already owns the apartment and must be the one to uninitialize it.
func enterLinkCOM() func() {
	runtime.LockOSThread()
	hr, _, _ := linkInit.Call(0, windows.COINIT_APARTMENTTHREADED)
	if uint32(hr) == 0x80010106 {
		return runtime.UnlockOSThread
	}
	if int32(hr) < 0 {
		runtime.UnlockOSThread()
		return nil
	}
	return func() {
		linkDone.Call()
		runtime.UnlockOSThread()
	}
}

func refreshDesktop() {
	leave := enterLinkCOM()
	if leave == nil {
		return
	}
	defer leave()
	class, _ := windows.GUIDFromString("{9BA05972-F6A8-11CF-A442-00A0C90A8F39}") // ShellWindows
	iid, _ := windows.GUIDFromString("{85CB6900-4D95-11CF-960C-0080C7F4EE85}")   // IShellWindows
	var shell, disp, browser *linkCOM
	if hr, _, _ := linkCreate.Call(uintptr(unsafe.Pointer(&class)), 0, 4, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&shell))); int32(hr) < 0 {
		return
	}
	defer shell.call(2)
	var hwnd int32
	location := [3]uint64{3} // VARIANT(VT_I4, CSIDL_DESKTOP)
	var root [3]uint64
	// IShellWindows::FindWindowSW(SWC_DESKTOP, SWFO_NEEDDISPATCH).
	if shell.call(15, uintptr(unsafe.Pointer(&location)), uintptr(unsafe.Pointer(&root)), 8, uintptr(unsafe.Pointer(&hwnd)), 1, uintptr(unsafe.Pointer(&disp))) != 0 || disp == nil {
		return
	}
	defer disp.call(2)
	iid, _ = windows.GUIDFromString("{D30C1661-CDAF-11D0-8A3E-00C04FC9E26E}") // IWebBrowser2
	if disp.call(0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&browser))) >= 0 {
		defer browser.call(2)
		browser.call(12) // Refresh
	}
}

// IPersistStream keeps publication on the same pinned, exclusive-create path
// as .pkp. IPersistFile.Save would reopen a mutable path and overwrite it.
func shellLink(exe, icon, args string) ([]byte, error) {
	leave := enterLinkCOM()
	if leave == nil {
		return nil, errShortcutSave
	}
	defer leave()
	class := windows.GUID{Data1: 0x21401, Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	iid := class
	iid.Data1 = 0x214f9 // IShellLinkW
	var link, persist *linkCOM
	if hr, _, _ := linkCreate.Call(uintptr(unsafe.Pointer(&class)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&link))); int32(hr) < 0 {
		return nil, errShortcutSave
	}
	defer link.call(2)
	iid.Data1 = 0x109 // IPersistStream
	if link.call(20, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(exe)))) < 0 ||
		link.call(11, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(args)))) < 0 ||
		link.call(17, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(icon))), 0) < 0 ||
		link.call(0, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&persist))) < 0 {
		return nil, errShortcutSave
	}
	defer persist.call(2)
	var v *linkCOM
	if hr, _, _ := linkStream.Call(0, 1, uintptr(unsafe.Pointer(&v))); int32(hr) < 0 {
		return nil, errShortcutSave
	}
	defer v.call(2)
	var size uint64
	if persist.call(6, uintptr(unsafe.Pointer(v)), 0) < 0 || v.call(5, 0, 2, uintptr(unsafe.Pointer(&size))) < 0 ||
		size == 0 || size > maxLinkSize || v.call(5, 0, 0, 0) < 0 {
		return nil, errShortcutSave
	}
	data := make([]byte, size)
	var n uint32
	if v.call(3, uintptr(unsafe.Pointer(&data[0])), uintptr(size), uintptr(unsafe.Pointer(&n))) < 0 || uint64(n) != size {
		return nil, errShortcutSave
	}
	return data, nil
}
