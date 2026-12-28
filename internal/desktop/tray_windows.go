package desktop

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32     = windows.NewLazySystemDLL("user32.dll")
	shell32    = windows.NewLazySystemDLL("shell32.dll")
	module     = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	notifyIcon = shell32.NewProc("Shell_NotifyIconW")
	post       = user32.NewProc("PostMessageW")
	defProc    = user32.NewProc("DefWindowProcW")
	wndProc    = windows.NewCallback(trayProc)
	trays      sync.Map // HWND -> *tray, accessed only on the owning thread
)

const (
	wmClose      = 0x10
	wmCancelMode = 0x1f
	wmLeftUp     = 0x202
	wmRightUp    = 0x205
	wmTray       = 0x8001 // WM_APP + 1
	menuShow     = 1
	menuQuit     = 2
	nimAdd       = 0
	nimDelete    = 2
)

// Win32 WNDCLASSW, MSG and NOTIFYICONDATAW with native pointer alignment.
type windowClass struct {
	style                uint32
	proc                 uintptr
	classBytes, winBytes int32
	instance, icon       uintptr
	cursor, background   uintptr
	menu, name           *uint16
}

type point struct{ x, y int32 }

type message struct {
	hwnd           uintptr
	id             uint32
	wparam, lparam uintptr
	time           uint32
	point          point
	private        uint32
}

type notifyData struct {
	size                uint32
	hwnd                uintptr
	id, flags, callback uint32
	icon                uintptr
	tip                 [128]uint16
	state, mask         uint32
	info                [256]uint16
	version             uint32
	title               [64]uint16
	infoFlags           uint32
	guid                windows.GUID
	balloonIcon         uintptr
}

type tray struct {
	show, quit     func()
	icon           notifyData
	taskbarCreated uintptr
	menu           uintptr
}

// StartTray owns a hidden top-level window, independent of Wails' UI thread.
// On failure the caller should keep the main window visible.
func StartTray(show, quit func()) (stop func(), err error) {
	if show == nil || quit == nil {
		return nil, errors.New("缺少托盘操作")
	}
	t := &tray{show: show, quit: quit}
	ready := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := t.run(ready); err != nil {
			ready <- err
		}
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return sync.OnceFunc(func() {
		select {
		case <-done:
			return
		default:
		}
		// Close an active popup before requesting shutdown of its message loop.
		post.Call(t.icon.hwnd, wmCancelMode, 0, 0)
		post.Call(t.icon.hwnd, wmClose, 0, 0)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}), nil
}

// pointer returns a UTF-16 pointer for literals and the executable path.
func pointer(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

func (t *tray) run(ready chan<- error) error {
	instance, _, _ := module.Call(0)
	wc := windowClass{instance: instance, proc: wndProc, name: pointer("CodexGateway.Tray")}
	atom, _, err := user32.NewProc("RegisterClassW").Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		return err
	}
	defer user32.NewProc("UnregisterClassW").Call(atom, instance)

	// A message-only window would miss TaskbarCreated after Explorer restarts.
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(0, atom, 0, 0x80000000, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return err
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	t.taskbarCreated, _, _ = user32.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(pointer("TaskbarCreated"))))
	t.menu, _, err = user32.NewProc("CreatePopupMenu").Call()
	if t.menu == 0 {
		return err
	}
	defer user32.NewProc("DestroyMenu").Call(t.menu)
	for i, label := range []string{"显示窗口", "退出网关"} {
		ok, _, err := user32.NewProc("AppendMenuW").Call(t.menu, 0, uintptr(i+1), uintptr(unsafe.Pointer(pointer(label))))
		if ok == 0 {
			return err
		}
	}

	var icon uintptr
	if path, err := os.Executable(); err == nil {
		shell32.NewProc("ExtractIconExW").Call(uintptr(unsafe.Pointer(pointer(path))), 0, 0, uintptr(unsafe.Pointer(&icon)), 1)
	}
	if icon != 0 {
		defer user32.NewProc("DestroyIcon").Call(icon)
	} else {
		// Shared IDI_APPLICATION when running a development build without resources.
		icon, _, _ = user32.NewProc("LoadIconW").Call(0, 32512)
	}
	t.icon = notifyData{
		size: uint32(unsafe.Sizeof(t.icon)), hwnd: hwnd, id: 1,
		flags: 1 | 2 | 4, callback: wmTray, icon: icon, // NIF_MESSAGE | NIF_ICON | NIF_TIP
	}
	tip, _ := windows.UTF16FromString("Codex Gateway")
	copy(t.icon.tip[:], tip)
	trays.Store(hwnd, t)
	defer trays.Delete(hwnd)
	if !t.addIcon() {
		return errors.New("无法添加系统托盘图标")
	}
	defer notifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(&t.icon)))
	ready <- nil

	get := user32.NewProc("GetMessageW")
	dispatch := user32.NewProc("DispatchMessageW")
	var m message
	for {
		result, _, _ := get.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(result) <= 0 {
			return nil
		}
		dispatch.Call(uintptr(unsafe.Pointer(&m)))
	}
}

func (t *tray) addIcon() bool {
	ok, _, _ := notifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(&t.icon)))
	return ok != 0
}

func trayProc(hwnd, msg, wp, lp uintptr) uintptr {
	if v, ok := trays.Load(hwnd); ok {
		t := v.(*tray)
		switch msg {
		case wmClose:
			user32.NewProc("PostQuitMessage").Call(0)
			return 0
		case t.taskbarCreated:
			if msg != 0 && !t.addIcon() {
				go t.show()
			}
			return 0
		case wmTray:
			switch lp {
			case wmLeftUp:
				go t.show()
			case wmRightUp:
				switch t.popup() {
				case menuShow:
					go t.show()
				case menuQuit:
					go t.quit()
				}
			}
			return 0
		}
	}
	r, _, _ := defProc.Call(hwnd, msg, wp, lp)
	return r
}

func (t *tray) popup() uintptr {
	var pos point
	user32.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pos)))
	user32.NewProc("SetForegroundWindow").Call(t.icon.hwnd)
	const flags = 0x100 | 0x80 | 2 // TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON
	cmd, _, _ := user32.NewProc("TrackPopupMenu").Call(t.menu, flags, uintptr(pos.x), uintptr(pos.y), 0, t.icon.hwnd, 0)
	post.Call(t.icon.hwnd, 0, 0, 0) // WM_NULL lets Explorer dismiss the next popup correctly.
	return cmd
}
