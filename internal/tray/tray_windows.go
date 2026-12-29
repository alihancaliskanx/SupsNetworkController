//go:build windows

package tray

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/sups/SupsNetworkController/internal/daemon"
	"golang.org/x/sys/windows"
)

const (
	wmApp        = 0x8000
	wmTrayIcon   = wmApp + 1
	wmRefreshUI  = wmApp + 2
	wmNull       = 0x0000
	wmDestroy       = 0x0002
	wmCommand       = 0x0111
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfChecked   = 0x00000008
	mfGrayed    = 0x00000001

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	idOpenPanel     = 1000
	idSystemProxy   = 1001
	idSystemNormal  = 1002
	idToggleNoDPI   = 1003
	idSaveDefaults  = 1004
	idApplyDefaults = 1005
	idOpenLogs      = 1006
	idExit          = 1007
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type point struct {
	x, y int32
}

type msg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW          = user32.NewProc("RegisterClassExW")
	procCreateWindowExW           = user32.NewProc("CreateWindowExW")
	procDefWindowProcW            = user32.NewProc("DefWindowProcW")
	procDestroyWindow             = user32.NewProc("DestroyWindow")
	procGetMessageW               = user32.NewProc("GetMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procPostMessageW              = user32.NewProc("PostMessageW")
	procPostQuitMessage           = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu           = user32.NewProc("CreatePopupMenu")
	procAppendMenuW               = user32.NewProc("AppendMenuW")
	procDestroyMenu               = user32.NewProc("DestroyMenu")
	procTrackPopupMenu            = user32.NewProc("TrackPopupMenu")
	procGetCursorPos              = user32.NewProc("GetCursorPos")
	procSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	procCreateIconFromResourceEx  = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon               = user32.NewProc("DestroyIcon")
	procFindWindowW               = user32.NewProc("FindWindowW")
	procGetWindowLongPtrW         = user32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW         = user32.NewProc("SetWindowLongPtrW")
	procSetWindowPos              = user32.NewProc("SetWindowPos")
	procGetDpiForWindow           = user32.NewProc("GetDpiForWindow")
	procShellNotifyIconW          = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW          = kernel32.NewProc("GetModuleHandleW")
)

type app struct {
	client *daemon.Client
	hwnd   windows.Handle
	icons  map[IconKind]windows.Handle

	mu     sync.RWMutex
	status *daemon.StatusReport
	stopCh chan struct{}
}

var activeApp *app

func Run(openPanel bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	mutexName, _ := windows.UTF16PtrFromString("Local\\SupsNetworkControllerTray")
	hMutex, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			if hMutex != 0 {
				_ = windows.CloseHandle(hMutex)
			}
			if openPanel {
				OpenDashboardSync()
			}
			return nil
		}
		return err
	}
	defer windows.CloseHandle(hMutex)

	a := &app{
		client: daemon.NewClient(daemon.DefaultControlAddr),
		icons:  make(map[IconKind]windows.Handle),
		stopCh: make(chan struct{}),
	}
	for _, k := range []IconKind{IconGray, IconGreen, IconBlue, IconAmber} {
		h, err := loadPNGIcon(PNGBytes(k))
		if err != nil {
			return err
		}
		a.icons[k] = h
	}
	defer func() {
		for _, h := range a.icons {
			_, _, _ = procDestroyIcon.Call(uintptr(h))
		}
	}()

	activeApp = a

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("SupsNetworkControllerTrayClass")
	wndName, _ := windows.UTF16PtrFromString("SupsNetworkControllerTray")

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(wndProc),
		hInstance:     windows.Handle(hInst),
		lpszClassName: className,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW failed: %w", err)
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(wndName)),
		0, 0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %w", err)
	}
	a.hwnd = windows.Handle(hwnd)

	a.pollOnce()
	a.updateTrayIcon(nimAdd)
	defer a.removeTrayIcon()

	if openPanel {
		OpenDashboard()
	}

	go a.pollLoop()

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	close(a.stopCh)
	return nil
}

func loadPNGIcon(data []byte) (windows.Handle, error) {
	if len(data) == 0 {
		return 0, fmt.Errorf("empty icon data")
	}
	h, _, err := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		1,
		0x00030000,
		32, 32, 0,
	)
	if h == 0 {
		return 0, fmt.Errorf("CreateIconFromResourceEx failed: %w", err)
	}
	return windows.Handle(h), nil
}

func (a *app) pollOnce() {
	st, err := a.client.Status()
	a.mu.Lock()
	if err == nil {
		a.status = st
	} else {
		a.status = nil
	}
	a.mu.Unlock()
}

func (a *app) pollLoop() {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-a.stopCh:
			return
		case <-t.C:
			a.pollOnce()
			_, _, _ = procPostMessageW.Call(uintptr(a.hwnd), wmRefreshUI, 0, 0)
		}
	}
}

func (a *app) currentVisual() (IconKind, string) {
	a.mu.RLock()
	st := a.status
	a.mu.RUnlock()

	if st == nil || !st.ServiceRunning {
		return IconGray, "SupsNetworkController - Service offline"
	}
	if st.System.Want == "proxy" && !st.System.Tunnel {
		return IconAmber, fmt.Sprintf("SupsNetworkController - Waiting for %s", st.Addr)
	}
	if st.System.Tunnel && st.NoDPI.Active {
		mode := "HTTP"
		if st.System.UDP {
			mode = "SOCKS5+UDP"
		}
		return IconGreen, fmt.Sprintf("SupsNetworkController - Proxy (%s) + NoDPI", mode)
	}
	if st.System.Tunnel {
		mode := "HTTP"
		if st.System.UDP {
			mode = "SOCKS5+UDP"
		}
		return IconBlue, fmt.Sprintf("SupsNetworkController - Proxy (%s)", mode)
	}
	if st.NoDPI.Active {
		return IconBlue, "SupsNetworkController - Normal + NoDPI"
	}
	return IconGray, "SupsNetworkController - Normal"
}

func (a *app) updateTrayIcon(action uint32) {
	kind, tip := a.currentVisual()
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmTrayIcon
	nid.hIcon = a.icons[kind]
	copyUTF16(nid.szTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid)))
}

func (a *app) removeTrayIcon() {
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = 1
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (a *app) showMenu() {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	a.mu.RLock()
	st := a.status
	a.mu.RUnlock()

	appendMenu(hMenu, mfString, idOpenPanel, "Open Control Panel")
	appendMenu(hMenu, mfSeparator, 0, "")

	if st == nil || !st.ServiceRunning {
		appendMenu(hMenu, mfString|mfGrayed, 0, "Service: offline")
	} else {
		proxyLine := fmt.Sprintf("Proxy: %s", st.Addr)
		if st.Addr == "" {
			proxyLine = "Proxy: not set"
		} else if !st.ProxyReachable {
			proxyLine += " (unreachable)"
		} else if st.System.Tunnel && st.System.UDP {
			proxyLine += " (SOCKS5+UDP)"
		} else if st.System.Tunnel {
			proxyLine += " (HTTP)"
		}
		appendMenu(hMenu, mfString|mfGrayed, 0, proxyLine)
		appendMenu(hMenu, mfSeparator, 0, "")

		sysProxyFlags := uint32(mfString)
		sysNormalFlags := uint32(mfString)
		if st.System.Want == "proxy" {
			sysProxyFlags |= mfChecked
		} else {
			sysNormalFlags |= mfChecked
		}
		nodpiFlags := uint32(mfString)
		if st.NoDPI.Want == "on" {
			nodpiFlags |= mfChecked
		}

		appendMenu(hMenu, sysProxyFlags, idSystemProxy, "System: Proxy")
		appendMenu(hMenu, sysNormalFlags, idSystemNormal, "System: Normal")
		appendMenu(hMenu, nodpiFlags, idToggleNoDPI, "NoDPI (Discord / TLS Split)")
		appendMenu(hMenu, mfSeparator, 0, "")
		appendMenu(hMenu, mfString, idSaveDefaults, "Save Current as Defaults")
		appendMenu(hMenu, mfString, idApplyDefaults, "Apply Saved Defaults")
	}

	appendMenu(hMenu, mfSeparator, 0, "")
	appendMenu(hMenu, mfString, idOpenLogs, "Open Data / Logs Folder")
	appendMenu(hMenu, mfSeparator, 0, "")
	appendMenu(hMenu, mfString, idExit, "Exit Tray")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(uintptr(a.hwnd))
	_, _, _ = procTrackPopupMenu.Call(hMenu, tpmRightButton|tpmBottomAlign, uintptr(pt.x), uintptr(pt.y), 0, uintptr(a.hwnd), 0)
	_, _, _ = procPostMessageW.Call(uintptr(a.hwnd), wmNull, 0, 0)
}

func (a *app) handleCommand(id uint16) {
	switch id {
	case idOpenPanel:
		OpenDashboard()
	case idSystemProxy:
		go a.postAndRefresh("/system", map[string]string{"mode": "proxy"})
	case idSystemNormal:
		go a.postAndRefresh("/system", map[string]string{"mode": "normal"})
	case idToggleNoDPI:
		mode := "on"
		a.mu.RLock()
		if a.status != nil && a.status.NoDPI.Want == "on" {
			mode = "off"
		}
		a.mu.RUnlock()
		go a.postAndRefresh("/nodpi", map[string]string{"mode": mode})
	case idSaveDefaults:
		go a.postAndRefresh("/defaults/save", nil)
	case idApplyDefaults:
		go a.postAndRefresh("/defaults/apply", nil)
	case idOpenLogs:
		pd := os.Getenv("ProgramData")
		if pd == "" {
			pd = `C:\ProgramData`
		}
		_ = exec.Command("explorer.exe", filepath.Join(pd, "SupsNetworkController")).Start()
	case idExit:
		_, _, _ = procDestroyWindow.Call(uintptr(a.hwnd))
	}
}

func (a *app) postAndRefresh(path string, payload any) {
	_, _ = a.client.Post(path, payload)
	a.pollOnce()
	_, _, _ = procPostMessageW.Call(uintptr(a.hwnd), wmRefreshUI, 0, 0)
}

func appendMenu(hMenu uintptr, flags uint32, id uintptr, text string) {
	var ptr uintptr
	if text != "" {
		p, _ := windows.UTF16PtrFromString(text)
		ptr = uintptr(unsafe.Pointer(p))
	}
	_, _, _ = procAppendMenuW.Call(hMenu, uintptr(flags), id, ptr)
}

func copyUTF16(dst []uint16, s string) {
	u, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	if len(u) > len(dst) {
		u = u[:len(dst)]
		u[len(u)-1] = 0
	}
	copy(dst, u)
}

func wndProc(hwnd windows.Handle, message uint32, wParam, lParam uintptr) uintptr {
	switch message {
	case wmTrayIcon:
		switch lParam {
		case wmLButtonDblClk:
			OpenDashboard()
		case wmRButtonUp, wmLButtonUp:
			if activeApp != nil {
				activeApp.showMenu()
			}
		}
		return 0
	case wmRefreshUI:
		if activeApp != nil {
			activeApp.updateTrayIcon(nimModify)
		}
		return 0
	case wmCommand:
		if activeApp != nil {
			activeApp.handleCommand(uint16(wParam & 0xFFFF))
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}

const (
	dashboardWidth  = 920
	dashboardHeight = 600
	gwlStyle        = ^uintptr(15) // -16
	wsThickFrame    = 0x00040000
	wsMaximizeBox   = 0x00010000
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoZOrder     = 0x0004
	swpFrameChanged = 0x0020
)

func OpenDashboard() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = exec.Command(exe, "--panel").Start()
}

func OpenDashboardSync() {
	OpenDashboard()
}
