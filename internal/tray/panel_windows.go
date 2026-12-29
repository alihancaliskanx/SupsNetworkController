//go:build windows

package tray

import (
	"encoding/json"
	"fmt"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/sups/SupsNetworkController/internal/daemon"
	"golang.org/x/sys/windows"
)

const (
	panelW = 900
	panelH = 580

	wmPaint          = 0x000F
	wmEraseBkgnd     = 0x0014
	wmSetFont        = 0x0030
	wmSetIcon        = 0x0080
	wmCtlColorEdit   = 0x0133
	wmCtlColorStatic = 0x0138
	wmMouseMove      = 0x0200
	wmSetCursor      = 0x0020
	wmPanelRefresh   = wmApp + 10
	wmPanelLogsReady = wmApp + 11

	wsOverlapped   = 0x00000000
	wsCaption      = 0x00C00000
	wsSysMenu      = 0x00080000
	wsMinimizeBox  = 0x00020000
	wsVisible      = 0x10000000
	wsChild        = 0x40000000
	wsVScroll      = 0x00200000
	wsClipChildren = 0x02000000

	esMultiline   = 0x0004
	esAutoVScroll = 0x0040
	esAutoHScroll = 0x0080
	esReadOnly    = 0x0800

	swHide    = 0
	swShow    = 5
	swRestore = 9

	smCxScreen = 0
	smCyScreen = 1

	iconSmall              = 0
	iconBig                = 1
	dwmwaImmersiveDarkMode = 20

	transparentBk = 1
	srccopy       = 0x00CC0020
	dtLeft        = 0x00000000
	dtCenter      = 0x00000001
	dtRight       = 0x00000002
	dtVCenter     = 0x00000004
	dtSingleLine  = 0x00000020
	dtEndEllipsis = 0x00008000
	dtNoPrefix    = 0x00000800

	idcArrow = 32512
	idcHand  = 32649

	fwRegular  = 400
	fwMedium   = 500
	fwSemiBold = 600

	// RGB hex palette (used directly by GDI+ argb(), converted via bgr() for GDI text/brushes)
	hexBg         = 0x16171B
	hexSidebar    = 0x111216
	hexSurface    = 0x1D1F24
	hexSurfaceHi  = 0x252830
	hexHover      = 0x2C303A
	hexBorder     = 0x2B2E37
	hexBorderHi   = 0x3A3E4A
	hexInputBg    = 0x131418
	hexConsoleBg  = 0x0F1013
	hexText       = 0xF2F3F5
	hexMuted      = 0x8F94A0
	hexDim        = 0x5E636E
	hexPrimaryBtn = 0xECEEF2
	hexPrimaryHov = 0xFFFFFF
	hexPrimaryInk = 0x121316
	hexGreen      = 0x22C55E
	hexAmber      = 0xF59E0B
	hexRed        = 0xEF4444
	hexRedBg      = 0x2B1B1E
	hexRedBorder  = 0x5C2B30
)

func bgr(rgb uint32) uint32 {
	r := (rgb >> 16) & 0xFF
	g := (rgb >> 8) & 0xFF
	b := rgb & 0xFF
	return b<<16 | g<<8 | r
}

var (
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procDwmSetWindowAttr     = dwmapi.NewProc("DwmSetWindowAttribute")
	procShowWindow           = user32.NewProc("ShowWindow")
	procSendMessageW         = user32.NewProc("SendMessageW")
	procInvalidateRect       = user32.NewProc("InvalidateRect")
	procBeginPaint           = user32.NewProc("BeginPaint")
	procEndPaint             = user32.NewProc("EndPaint")
	procFillRect             = user32.NewProc("FillRect")
	procDrawTextW            = user32.NewProc("DrawTextW")
	procGetClientRect        = user32.NewProc("GetClientRect")
	procAdjustWindowRectEx   = user32.NewProc("AdjustWindowRectEx")
	procGetSystemMetrics     = user32.NewProc("GetSystemMetrics")
	procLoadCursorW          = user32.NewProc("LoadCursorW")
	procSetCursor            = user32.NewProc("SetCursor")
	procSetWindowTextW       = user32.NewProc("SetWindowTextW")
	procGetWindowTextW       = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW = user32.NewProc("GetWindowTextLengthW")
	procGetFocus             = user32.NewProc("GetFocus")
	procMoveWindow           = user32.NewProc("MoveWindow")
	procCreateCompatibleDC   = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBmp  = gdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC             = gdi32.NewProc("DeleteDC")
	procDeleteObject         = gdi32.NewProc("DeleteObject")
	procSelectObject         = gdi32.NewProc("SelectObject")
	procBitBlt               = gdi32.NewProc("BitBlt")
	procCreateSolidBrush     = gdi32.NewProc("CreateSolidBrush")
	procSetBkMode            = gdi32.NewProc("SetBkMode")
	procSetBkColor           = gdi32.NewProc("SetBkColor")
	procSetTextColor         = gdi32.NewProc("SetTextColor")
	procCreateFontW          = gdi32.NewProc("CreateFontW")
)

type rect struct {
	left, top, right, bottom int32
}

func (r rect) contains(x, y int32) bool {
	return x >= r.left && x < r.right && y >= r.top && y < r.bottom
}

type paintStruct struct {
	hdc         windows.Handle
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

type hitItem struct {
	id string
	rc rect
}

type panelApp struct {
	client *daemon.Client
	hwnd   windows.Handle
	dpi    int32

	addrEdit windows.Handle
	logEdit  windows.Handle

	brEditBg    windows.Handle
	brConsoleBg windows.Handle

	fHero  windows.Handle
	fTitle windows.Handle
	fBody  windows.Handle
	fBold  windows.Handle
	fSmall windows.Handle
	fMono  windows.Handle

	mu        sync.RWMutex
	status    *daemon.StatusReport
	activeTab string // "status" | "logs" | "startup"
	logTab    string // "service" | "sing-box" | "nodpi"
	logText   string
	toast     string
	toastKind string // "ok" | "warn" | "err"
	busy      bool
	hoverID   string
	hits      []hitItem
	addrInit  bool
	stopCh    chan struct{}
}

var activePanel *panelApp

func (p *panelApp) s(px int32) int32 {
	if p.dpi <= 0 {
		return px
	}
	return (px*p.dpi + 48) / 96
}

func RunPanel() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	mutexName, _ := windows.UTF16PtrFromString("Local\\SupsNetworkControllerPanel")
	hMutex, err := windows.CreateMutex(nil, false, mutexName)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			if hMutex != 0 {
				_ = windows.CloseHandle(hMutex)
			}
			focusExistingPanel()
			return nil
		}
		return err
	}
	defer windows.CloseHandle(hMutex)

	gdipToken := gdipStart()
	defer gdipShutdown(gdipToken)

	p := &panelApp{
		client:    daemon.NewClient(daemon.DefaultControlAddr),
		dpi:       96,
		activeTab: "status",
		logTab:    "service",
		stopCh:    make(chan struct{}),
	}
	activePanel = p

	hInst, _, _ := procGetModuleHandleW.Call(0)
	className, _ := windows.UTF16PtrFromString("SupsNetworkControllerPanelClass")
	title, _ := windows.UTF16PtrFromString("SupsNetworkController")
	arrowCur, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(panelWndProc),
		hInstance:     windows.Handle(hInst),
		hCursor:       windows.Handle(arrowCur),
		lpszClassName: className,
	}
	if r, _, err := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); r == 0 {
		return fmt.Errorf("RegisterClassExW failed: %w", err)
	}

	const style = wsOverlapped | wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren
	wr := rect{0, 0, panelW, panelH}
	_, _, _ = procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&wr)), style, 0, 0)
	winW := wr.right - wr.left
	winH := wr.bottom - wr.top
	scrW, _, _ := procGetSystemMetrics.Call(smCxScreen)
	scrH, _, _ := procGetSystemMetrics.Call(smCyScreen)
	posX := (int32(scrW) - winW) / 2
	posY := (int32(scrH) - winH) / 2
	if posX < 0 {
		posX = 40
	}
	if posY < 0 {
		posY = 40
	}

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		style,
		uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW failed: %w", err)
	}
	p.hwnd = windows.Handle(hwnd)

	if procGetDpiForWindow.Find() == nil {
		if d, _, _ := procGetDpiForWindow.Call(hwnd); d >= 96 {
			p.dpi = int32(d)
			if p.dpi != 96 {
				wr = rect{0, 0, p.s(panelW), p.s(panelH)}
				_, _, _ = procAdjustWindowRectEx.Call(uintptr(unsafe.Pointer(&wr)), style, 0, 0)
				winW = wr.right - wr.left
				winH = wr.bottom - wr.top
				posX = (int32(scrW) - winW) / 2
				posY = (int32(scrH) - winH) / 2
				_, _, _ = procMoveWindow.Call(hwnd, uintptr(posX), uintptr(posY), uintptr(winW), uintptr(winH), 0)
			}
		}
	}

	dark := uint32(1)
	if procDwmSetWindowAttr.Find() == nil {
		_, _, _ = procDwmSetWindowAttr.Call(hwnd, dwmwaImmersiveDarkMode, uintptr(unsafe.Pointer(&dark)), unsafe.Sizeof(dark))
	}
	if hIcon, err := loadPNGIcon(PNGBytes(IconGreen)); err == nil {
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, uintptr(hIcon))
		_, _, _ = procSendMessageW.Call(hwnd, wmSetIcon, iconBig, uintptr(hIcon))
		defer procDestroyIcon.Call(uintptr(hIcon))
	}

	p.initResources(windows.Handle(hInst))
	defer p.destroyResources()

	p.pollStatus()
	p.syncChildControls()
	_, _, _ = procShowWindow.Call(hwnd, swShow)
	_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)

	go p.pollLoop()

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
	}
	close(p.stopCh)
	return nil
}

func (p *panelApp) initResources(hInst windows.Handle) {
	p.fHero = makeFont("Segoe UI Variable Display", p.s(23), fwSemiBold)
	p.fTitle = makeFont("Segoe UI Variable Text", p.s(15), fwSemiBold)
	p.fBold = makeFont("Segoe UI Variable Text", p.s(14), fwSemiBold)
	p.fBody = makeFont("Segoe UI Variable Text", p.s(14), fwRegular)
	p.fSmall = makeFont("Segoe UI Variable Text", p.s(12), fwRegular)
	p.fMono = makeFont("Consolas", p.s(13), fwRegular)

	b1, _, _ := procCreateSolidBrush.Call(uintptr(bgr(hexInputBg)))
	b2, _, _ := procCreateSolidBrush.Call(uintptr(bgr(hexConsoleBg)))
	p.brEditBg = windows.Handle(b1)
	p.brConsoleBg = windows.Handle(b2)

	editClass, _ := windows.UTF16PtrFromString("EDIT")
	empty, _ := windows.UTF16PtrFromString("")

	hAddr, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(editClass)), uintptr(unsafe.Pointer(empty)),
		wsChild|wsVisible|esAutoHScroll,
		uintptr(p.s(540)), uintptr(p.s(318)), uintptr(p.s(200)), uintptr(p.s(26)),
		uintptr(p.hwnd), 2001, uintptr(hInst), 0,
	)
	p.addrEdit = windows.Handle(hAddr)
	_, _, _ = procSendMessageW.Call(hAddr, wmSetFont, uintptr(p.fMono), 1)

	hLog, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(editClass)), uintptr(unsafe.Pointer(empty)),
		wsChild|esMultiline|esReadOnly|wsVScroll|esAutoVScroll,
		uintptr(p.s(226)), uintptr(p.s(116)), uintptr(p.s(644)), uintptr(p.s(438)),
		uintptr(p.hwnd), 2002, uintptr(hInst), 0,
	)
	p.logEdit = windows.Handle(hLog)
	_, _, _ = procSendMessageW.Call(hLog, wmSetFont, uintptr(p.fMono), 1)
}

func (p *panelApp) destroyResources() {
	for _, h := range []windows.Handle{p.fHero, p.fTitle, p.fBold, p.fBody, p.fSmall, p.fMono, p.brEditBg, p.brConsoleBg} {
		if h != 0 {
			_, _, _ = procDeleteObject.Call(uintptr(h))
		}
	}
}

func makeFont(face string, height int32, weight int32) windows.Handle {
	f, _ := windows.UTF16PtrFromString(face)
	h, _, _ := procCreateFontW.Call(
		uintptr(-height), 0, 0, 0, uintptr(weight),
		0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(f)),
	)
	return windows.Handle(h)
}

func (p *panelApp) pollStatus() {
	st, err := p.client.Status()
	p.mu.Lock()
	if err == nil {
		p.status = st
	} else {
		p.status = nil
	}
	p.mu.Unlock()
}

func (p *panelApp) pollLoop() {
	t := time.NewTicker(2500 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-p.stopCh:
			return
		case <-t.C:
			p.pollStatus()
			_, _, _ = procPostMessageW.Call(uintptr(p.hwnd), wmPanelRefresh, 0, 0)
		}
	}
}

func (p *panelApp) fetchLogsAsync() {
	p.mu.RLock()
	name := p.logTab
	p.mu.RUnlock()

	go func() {
		resp, err := p.client.HTTP.Get(p.client.BaseURL + "/logs?name=" + url.QueryEscape(name))
		text := "(failed to load logs)"
		if err == nil {
			var payload struct {
				Text string `json:"text"`
			}
			if json.NewDecoder(resp.Body).Decode(&payload) == nil {
				if payload.Text == "" {
					text = "(no log output)"
				} else {
					text = strings.ReplaceAll(payload.Text, "\n", "\r\n")
				}
			}
			_ = resp.Body.Close()
		}
		p.mu.Lock()
		p.logText = text
		p.mu.Unlock()
		_, _, _ = procPostMessageW.Call(uintptr(p.hwnd), wmPanelLogsReady, 0, 0)
	}()
}

func (p *panelApp) syncChildControls() {
	p.mu.RLock()
	tab := p.activeTab
	st := p.status
	initDone := p.addrInit
	p.mu.RUnlock()

	if tab == "status" {
		_, _, _ = procShowWindow.Call(uintptr(p.addrEdit), swShow)
		_, _, _ = procShowWindow.Call(uintptr(p.logEdit), swHide)
		if st != nil && st.Addr != "" {
			focused, _, _ := procGetFocus.Call()
			if windows.Handle(focused) != p.addrEdit || !initDone {
				setWinText(p.addrEdit, st.Addr)
				p.mu.Lock()
				p.addrInit = true
				p.mu.Unlock()
			}
		}
	} else if tab == "logs" {
		_, _, _ = procShowWindow.Call(uintptr(p.addrEdit), swHide)
		_, _, _ = procShowWindow.Call(uintptr(p.logEdit), swShow)
	} else {
		_, _, _ = procShowWindow.Call(uintptr(p.addrEdit), swHide)
		_, _, _ = procShowWindow.Call(uintptr(p.logEdit), swHide)
	}
}

func (p *panelApp) doPost(path string, payload any) {
	p.mu.Lock()
	if p.busy {
		p.mu.Unlock()
		return
	}
	p.busy = true
	p.toast = "Applying..."
	p.toastKind = ""
	p.mu.Unlock()
	_, _, _ = procInvalidateRect.Call(uintptr(p.hwnd), 0, 0)

	go func() {
		res, err := p.client.Post(path, payload)
		p.pollStatus()
		p.mu.Lock()
		p.busy = false
		if err != nil {
			p.toast = "Service unreachable"
			p.toastKind = "err"
		} else if !res.OK {
			p.toast = res.Error
			p.toastKind = "err"
		} else if res.Warning != "" {
			p.toast = res.Warning
			p.toastKind = "warn"
		} else {
			p.toast = res.Message
			p.toastKind = "ok"
		}
		tab := p.activeTab
		p.mu.Unlock()
		_, _, _ = procPostMessageW.Call(uintptr(p.hwnd), wmPanelRefresh, 0, 0)
		if tab == "logs" {
			p.fetchLogsAsync()
		}
	}()
}

func (p *panelApp) handleClick(x, y int32) {
	var hitID string
	for _, h := range p.hits {
		if h.rc.contains(x, y) {
			hitID = h.id
			break
		}
	}
	if hitID == "" {
		return
	}

	p.mu.RLock()
	st := p.status
	p.mu.RUnlock()

	switch hitID {
	case "nav-status":
		p.setTab("status")
	case "nav-tor":
		p.setTab("tor")
	case "nav-logs":
		p.setTab("logs")
		p.fetchLogsAsync()
	case "nav-startup":
		p.setTab("startup")
	case "tor-start-stop":
		if st != nil && st.Tor.Active {
			p.doPost("/tor/stop", nil)
		} else {
			mode := "direct"
			if st != nil && st.Tor.ExitWant == "proxy" {
				mode = "proxy"
			}
			p.doPost("/tor/exit", map[string]string{"mode": mode})
		}
	case "sw-tor-exit":
		mode := "proxy"
		if st != nil && st.Tor.Exit == "proxy" {
			mode = "direct"
		}
		p.doPost("/tor/exit", map[string]string{"mode": mode})
	case "tor-newip":
		p.doPost("/tor/newip", nil)
	case "tor-rot-0":
		p.doPost("/tor/rotate", map[string]int{"seconds": 0})
	case "tor-rot-30":
		p.doPost("/tor/rotate", map[string]int{"seconds": 30})
	case "tor-rot-60":
		p.doPost("/tor/rotate", map[string]int{"seconds": 60})
	case "tor-rot-300":
		p.doPost("/tor/rotate", map[string]int{"seconds": 300})
	case "log-tor":
		p.setLogTab("tor")
	case "hero-btn", "sw-system":
		mode := "proxy"
		if st != nil && st.System.Want == "proxy" {
			mode = "normal"
		}
		p.doPost("/system", map[string]string{"mode": mode})
	case "sw-nodpi":
		mode := "on"
		if st != nil && st.NoDPI.Want == "on" {
			mode = "off"
		}
		p.doPost("/nodpi", map[string]string{"mode": mode})
	case "addr-save":
		addr := strings.TrimSpace(getWinText(p.addrEdit))
		p.doPost("/addr", map[string]string{"addr": addr})
	case "sw-def-sys":
		val := "proxy"
		if st != nil && st.Defaults.System == "proxy" {
			val = "normal"
		}
		p.doPost("/defaults/set", map[string]string{"key": "system", "value": val})
	case "sw-def-nodpi":
		val := "on"
		if st != nil && st.Defaults.NoDPI == "on" {
			val = "off"
		}
		p.doPost("/defaults/set", map[string]string{"key": "nodpi", "value": val})
	case "sw-def-tor-exit":
		val := "proxy"
		if st != nil && st.Defaults.TorExit == "proxy" {
			val = "direct"
		}
		p.doPost("/defaults/set", map[string]string{"key": "tor-exit", "value": val})
	case "def-rot-0":
		p.doPost("/defaults/set", map[string]string{"key": "rotate", "value": "off"})
	case "def-rot-30":
		p.doPost("/defaults/set", map[string]string{"key": "rotate", "value": "30"})
	case "def-rot-60":
		p.doPost("/defaults/set", map[string]string{"key": "rotate", "value": "60"})
	case "def-rot-300":
		p.doPost("/defaults/set", map[string]string{"key": "rotate", "value": "300"})
	case "def-save":
		p.doPost("/defaults/save", nil)
	case "def-apply":
		p.doPost("/defaults/apply", nil)
	case "log-service":
		p.setLogTab("service")
	case "log-sing-box":
		p.setLogTab("sing-box")
	case "log-nodpi":
		p.setLogTab("nodpi")
	case "log-refresh":
		p.fetchLogsAsync()
	}
}

func (p *panelApp) setTab(tab string) {
	p.mu.Lock()
	p.activeTab = tab
	p.mu.Unlock()
	p.syncChildControls()
	_, _, _ = procInvalidateRect.Call(uintptr(p.hwnd), 0, 0)
}

func (p *panelApp) setLogTab(name string) {
	p.mu.Lock()
	p.logTab = name
	p.mu.Unlock()
	p.fetchLogsAsync()
	_, _, _ = procInvalidateRect.Call(uintptr(p.hwnd), 0, 0)
}

func (p *panelApp) paint() {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(uintptr(p.hwnd), uintptr(unsafe.Pointer(&ps)))
	if hdc == 0 {
		return
	}
	defer procEndPaint.Call(uintptr(p.hwnd), uintptr(unsafe.Pointer(&ps)))

	var cr rect
	_, _, _ = procGetClientRect.Call(uintptr(p.hwnd), uintptr(unsafe.Pointer(&cr)))
	w, h := cr.right-cr.left, cr.bottom-cr.top
	if w <= 0 || h <= 0 {
		return
	}

	memDC, _, _ := procCreateCompatibleDC.Call(hdc)
	bmp, _, _ := procCreateCompatibleBmp.Call(hdc, uintptr(w), uintptr(h))
	oldBmp, _, _ := procSelectObject.Call(memDC, bmp)
	defer func() {
		_, _, _ = procSelectObject.Call(memDC, oldBmp)
		_, _, _ = procDeleteObject.Call(bmp)
		_, _, _ = procDeleteDC.Call(memDC)
	}()

	dc := windows.Handle(memDC)
	_, _, _ = procSetBkMode.Call(uintptr(dc), transparentBk)
	g := newGdipCanvas(dc)
	defer g.Close()

	p.mu.RLock()
	st := p.status
	tab := p.activeTab
	logTab := p.logTab
	toast := p.toast
	toastKind := p.toastKind
	hoverID := p.hoverID
	p.mu.RUnlock()

	p.hits = p.hits[:0]

	// Canvas & sidebar
	fillSolid(dc, rect{0, 0, w, h}, bgr(hexBg))
	sideW := p.s(192)
	fillSolid(dc, rect{0, 0, sideW, h}, bgr(hexSidebar))
	fillSolid(dc, rect{sideW - 1, 0, sideW, h}, bgr(hexBorder))

	// Sidebar brand
	dotHex := uint32(hexDim)
	svcSub := "Offline"
	if st != nil && st.ServiceRunning {
		svcSub = "Service active"
		if st.System.Tunnel || st.NoDPI.Active {
			dotHex = hexGreen
		} else if st.System.Want == "proxy" {
			dotHex = hexAmber
		}
	} else {
		dotHex = hexRed
	}
	g.Circle(float32(p.s(20)), float32(p.s(27)), float32(p.s(9)), argb(dotHex, 255))
	drawText(dc, "SupsNetwork", rect{p.s(38), p.s(18), sideW - p.s(12), p.s(36)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, svcSub, rect{p.s(38), p.s(35), sideW - p.s(12), p.s(50)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)

	// Navigation rail (Windows 11 Settings style with subtle 3px left bar)
	navs := []struct {
		id, tab, label string
	}{
		{"nav-status", "status", "Connection"},
		{"nav-tor", "tor", "Tor"},
		{"nav-logs", "logs", "Logs"},
		{"nav-startup", "startup", "Startup"},
	}
	for i, n := range navs {
		y := p.s(76 + int32(i)*40)
		rc := rect{p.s(12), y, sideW - p.s(12), y + p.s(34)}
		p.hits = append(p.hits, hitItem{id: n.id, rc: rc})
		if tab == n.tab {
			g.RoundRect(rc, float32(p.s(6)), argb(hexSurface, 255), 0, 0)
			bar := rect{rc.left + p.s(2), rc.top + p.s(8), rc.left + p.s(5), rc.bottom - p.s(8)}
			g.RoundRect(bar, float32(p.s(2)), argb(hexPrimaryBtn, 255), 0, 0)
			drawText(dc, n.label, rect{rc.left + p.s(16), rc.top, rc.right - p.s(8), rc.bottom}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
		} else {
			if hoverID == n.id {
				g.RoundRect(rc, float32(p.s(6)), argb(hexSurface, 140), 0, 0)
			}
			drawText(dc, n.label, rect{rc.left + p.s(16), rc.top, rc.right - p.s(8), rc.bottom}, p.fBody, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
		}
	}

	// Sidebar footer
	fillSolid(dc, rect{p.s(16), h - p.s(68), sideW - p.s(16), h - p.s(67)}, bgr(hexBorder))
	protoText := "Direct"
	if st != nil && st.System.Tunnel {
		if st.System.UDP {
			protoText = "SOCKS5 + UDP"
		} else {
			protoText = "HTTP"
		}
	}
	drawText(dc, "Transport", rect{p.s(18), h - p.s(56), sideW - p.s(16), h - p.s(40)}, p.fSmall, bgr(hexDim), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, protoText, rect{p.s(18), h - p.s(38), sideW - p.s(16), h - p.s(20)}, p.fMono, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)

	// Main workspace content
	padX := p.s(28)
	left := sideW + padX
	right := w - padX

	switch tab {
	case "status":
		p.paintStatusView(dc, g, left, right, h, st, toast, toastKind, hoverID)
	case "tor":
		p.paintTorView(dc, g, left, right, h, st, toast, toastKind, hoverID)
	case "logs":
		p.paintLogsView(dc, g, left, right, h, logTab, toast, toastKind, hoverID)
	case "startup":
		p.paintStartupView(dc, g, left, right, st, toast, toastKind, hoverID)
	}

	_, _, _ = procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (p *panelApp) paintStatusView(dc windows.Handle, g *gdipCanvas, left, right, h int32, st *daemon.StatusReport, toast, toastKind, hoverID string) {
	// Clean header (no heavy box)
	title := "Service Offline"
	sub := "Start the SupsNetworkController service to manage the tunnel."
	btnLabel := "Connect"
	btnDanger := false
	dotHex := uint32(hexRed)

	if st != nil && st.ServiceRunning {
		if st.System.Tunnel {
			dotHex = hexGreen
			title = "Connected via Proxy"
			proto := "HTTP"
			if st.System.UDP {
				proto = "SOCKS5 + UDP"
			}
			nd := "NoDPI off"
			if st.NoDPI.Active {
				nd = "NoDPI on"
			}
			sub = fmt.Sprintf("%s  ·  %s  ·  DoT 1.1.1.1  ·  %s", st.Addr, proto, nd)
			btnLabel = "Disconnect"
			btnDanger = true
		} else if st.System.Want == "proxy" {
			dotHex = hexAmber
			title = "Waiting for Proxy"
			sub = fmt.Sprintf("%s is unreachable — retrying every 5s", st.Addr)
			btnLabel = "Use Direct"
		} else if st.NoDPI.Active {
			dotHex = hexGreen
			title = "Direct + NoDPI"
			sub = "Proxy off  ·  TCP/443 TLS ClientHello split active"
			btnLabel = "Connect Proxy"
		} else {
			dotHex = hexDim
			title = "Direct Connection"
			sub = "Traffic uses the default Windows interface"
			btnLabel = "Connect Proxy"
		}
	}

	g.Circle(float32(left), float32(p.s(36)), float32(p.s(10)), argb(dotHex, 255))
	drawText(dc, title, rect{left + p.s(20), p.s(24), right - p.s(146), p.s(54)}, p.fHero, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, sub, rect{left + p.s(20), p.s(56), right - p.s(146), p.s(74)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	heroBtn := rect{right - p.s(132), p.s(30), right, p.s(66)}
	p.hits = append(p.hits, hitItem{id: "hero-btn", rc: heroBtn})
	if btnDanger {
		bg := uint32(hexRedBg)
		if hoverID == "hero-btn" {
			bg = 0x3A2226
		}
		g.RoundRect(heroBtn, float32(p.s(7)), argb(bg, 255), argb(hexRedBorder, 255), 1)
		drawText(dc, btnLabel, heroBtn, p.fBold, bgr(hexRed), dtCenter|dtVCenter|dtSingleLine)
	} else {
		bg := uint32(hexPrimaryBtn)
		if hoverID == "hero-btn" {
			bg = hexPrimaryHov
		}
		g.RoundRect(heroBtn, float32(p.s(7)), argb(bg, 255), 0, 0)
		drawText(dc, btnLabel, heroBtn, p.fBold, bgr(hexPrimaryInk), dtCenter|dtVCenter|dtSingleLine)
	}

	// Unified Settings list (Windows 11 Fluent style: one clean surface, hairline dividers)
	listTop := p.s(102)
	rowH := p.s(76)
	listBot := listTop + rowH*3
	g.RoundRect(rect{left, listTop, right, listBot}, float32(p.s(10)), argb(hexSurface, 255), argb(hexBorder, 255), 1)

	sysOn := st != nil && st.System.Want == "proxy"
	ndOn := st != nil && st.NoDPI.Want == "on"

	// Row 1: System Tunnel
	r1 := rect{left, listTop, right, listTop + rowH}
	drawText(dc, "System Proxy Tunnel", rect{r1.left + p.s(20), r1.top + p.s(16), r1.right - p.s(90), r1.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Route all TCP and UDP traffic through WinTun with DNS over TLS", rect{r1.left + p.s(20), r1.top + p.s(39), r1.right - p.s(90), r1.top + p.s(58)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw1 := rect{r1.right - p.s(66), r1.top + p.s(26), r1.right - p.s(20), r1.top + p.s(50)}
	p.hits = append(p.hits, hitItem{id: "sw-system", rc: sw1})
	drawSmoothSwitch(g, sw1, sysOn, hoverID == "sw-system")

	fillSolid(dc, rect{left + p.s(20), r1.bottom - 1, right - p.s(20), r1.bottom}, bgr(hexBorder))

	// Row 2: NoDPI
	r2 := rect{left, listTop + rowH, right, listTop + rowH*2}
	drawText(dc, "NoDPI (TLS ClientHello Split)", rect{r2.left + p.s(20), r2.top + p.s(16), r2.right - p.s(90), r2.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Split TLS records on TCP/443 for Discord and auto-learn blocked hosts", rect{r2.left + p.s(20), r2.top + p.s(39), r2.right - p.s(90), r2.top + p.s(58)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw2 := rect{r2.right - p.s(66), r2.top + p.s(26), r2.right - p.s(20), r2.top + p.s(50)}
	p.hits = append(p.hits, hitItem{id: "sw-nodpi", rc: sw2})
	drawSmoothSwitch(g, sw2, ndOn, hoverID == "sw-nodpi")

	fillSolid(dc, rect{left + p.s(20), r2.bottom - 1, right - p.s(20), r2.bottom}, bgr(hexBorder))

	// Row 3: Upstream Proxy Address
	r3 := rect{left, listTop + rowH*2, right, listBot}
	reachTxt, reachCol := "Not configured", bgr(hexMuted)
	if st != nil && st.Addr != "" {
		if st.ProxyReachable {
			reachTxt, reachCol = "Reachable", bgr(hexGreen)
		} else {
			reachTxt, reachCol = "Unreachable", bgr(hexRed)
		}
	}
	drawText(dc, "Proxy Endpoint", rect{r3.left + p.s(20), r3.top + p.s(16), r3.left + p.s(240), r3.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, reachTxt, rect{r3.left + p.s(20), r3.top + p.s(39), r3.left + p.s(240), r3.top + p.s(58)}, p.fSmall, reachCol, dtLeft|dtVCenter|dtSingleLine)

	editBox := rect{r3.right - p.s(296), r3.top + p.s(20), r3.right - p.s(94), r3.top + p.s(56)}
	g.RoundRect(editBox, float32(p.s(6)), argb(hexInputBg, 255), argb(hexBorderHi, 255), 1)
	_, _, _ = procMoveWindow.Call(uintptr(p.addrEdit), uintptr(editBox.left+p.s(10)), uintptr(editBox.top+p.s(8)), uintptr(editBox.right-editBox.left-p.s(20)), uintptr(editBox.bottom-editBox.top-p.s(14)), 1)

	saveBtn := rect{r3.right - p.s(84), editBox.top, r3.right - p.s(20), editBox.bottom}
	p.hits = append(p.hits, hitItem{id: "addr-save", rc: saveBtn})
	drawFlatBtn(dc, g, saveBtn, "Save", p.fBold, hoverID == "addr-save", false)

	// Quiet telemetry strip below
	telTop := listBot + p.s(22)
	telBot := telTop + p.s(76)
	g.RoundRect(rect{left, telTop, right, telBot}, float32(p.s(10)), argb(hexSurface, 255), argb(hexBorder, 255), 1)

	sbPID, ndPID, defTxt := "-", "-", "normal / off"
	if st != nil {
		if st.System.PID > 0 {
			sbPID = fmt.Sprintf("%d", st.System.PID)
		}
		if st.NoDPI.PID > 0 {
			ndPID = fmt.Sprintf("%d", st.NoDPI.PID)
		}
		defTxt = fmt.Sprintf("%s / %s", st.Defaults.System, st.Defaults.NoDPI)
	}
	cols := [][2]string{
		{"Adapter", "SupsNetTun"},
		{"DNS", "1.1.1.1:853"},
		{"sing-box PID", sbPID},
		{"NoDPI PID", ndPID},
		{"Boot Defaults", defTxt},
	}
	colW := (right - left - p.s(32)) / int32(len(cols))
	for i, c := range cols {
		cx := left + p.s(16) + int32(i)*colW
		if i > 0 {
			fillSolid(dc, rect{cx - p.s(8), telTop + p.s(18), cx - p.s(7), telBot - p.s(18)}, bgr(hexBorder))
		}
		drawText(dc, c[0], rect{cx, telTop + p.s(16), cx + colW - p.s(12), telTop + p.s(34)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
		drawText(dc, c[1], rect{cx, telTop + p.s(38), cx + colW - p.s(12), telTop + p.s(58)}, p.fMono, bgr(hexText), dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
	}

	// Bottom feedback line
	p.paintToast(dc, left, right, h-p.s(38), toast, toastKind)
}

func (p *panelApp) paintLogsView(dc windows.Handle, g *gdipCanvas, left, right, h int32, logTab, toast, toastKind, hoverID string) {
	drawText(dc, "Logs", rect{left, p.s(22), left + p.s(160), p.s(54)}, p.fHero, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	p.paintToast(dc, left+p.s(170), right, p.s(32), toast, toastKind)

	y := p.s(66)
	tabs := []struct {
		id, name, label string
	}{
		{"log-service", "service", "Service"},
		{"log-sing-box", "sing-box", "sing-box"},
		{"log-nodpi", "nodpi", "NoDPI Relay"},
		{"log-tor", "tor", "Tor"},
	}
	tx := left
	for _, tb := range tabs {
		tw := p.s(98)
		rc := rect{tx, y, tx + tw, y + p.s(32)}
		p.hits = append(p.hits, hitItem{id: tb.id, rc: rc})
		drawFlatBtn(dc, g, rc, tb.label, p.fSmall, hoverID == tb.id, logTab == tb.name)
		tx += tw + p.s(8)
	}
	refRc := rect{right - p.s(86), y, right, y + p.s(32)}
	p.hits = append(p.hits, hitItem{id: "log-refresh", rc: refRc})
	drawFlatBtn(dc, g, refRc, "Refresh", p.fSmall, hoverID == "log-refresh", false)

	boxRc := rect{left, y + p.s(44), right, h - p.s(24)}
	g.RoundRect(boxRc, float32(p.s(8)), argb(hexConsoleBg, 255), argb(hexBorder, 255), 1)
	_, _, _ = procMoveWindow.Call(uintptr(p.logEdit), uintptr(boxRc.left+p.s(10)), uintptr(boxRc.top+p.s(10)), uintptr(boxRc.right-boxRc.left-p.s(20)), uintptr(boxRc.bottom-boxRc.top-p.s(20)), 1)
}

func (p *panelApp) paintStartupView(dc windows.Handle, g *gdipCanvas, left, right int32, st *daemon.StatusReport, toast, toastKind, hoverID string) {
	subText := "Built-in defaults — toggle options below or save current live state."
	if st != nil && st.Defaults.Saved {
		subText = "Saved defaults — applied automatically whenever the Windows service starts."
	}
	drawText(dc, "Startup Defaults", rect{left, p.s(22), right - p.s(160), p.s(54)}, p.fHero, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, subText, rect{left, p.s(56), right, p.s(74)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	listTop := p.s(92)
	rowH := p.s(70)
	listBot := listTop + rowH*4
	g.RoundRect(rect{left, listTop, right, listBot}, float32(p.s(10)), argb(hexSurface, 255), argb(hexBorder, 255), 1)

	defProxy := st != nil && st.Defaults.System == "proxy"
	defNoDPI := st != nil && st.Defaults.NoDPI == "on"
	defTorProxy := st != nil && st.Defaults.TorExit == "proxy"
	defRot := 0
	if st != nil {
		defRot = st.Defaults.Rotate
	}

	r1 := rect{left, listTop, right, listTop + rowH}
	drawText(dc, "Start with System Proxy", rect{r1.left + p.s(20), r1.top + p.s(14), r1.right - p.s(90), r1.top + p.s(34)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Enable transparent proxy tunnel on boot when the proxy answers", rect{r1.left + p.s(20), r1.top + p.s(36), r1.right - p.s(90), r1.top + p.s(54)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw1 := rect{r1.right - p.s(66), r1.top + p.s(23), r1.right - p.s(20), r1.top + p.s(47)}
	p.hits = append(p.hits, hitItem{id: "sw-def-sys", rc: sw1})
	drawSmoothSwitch(g, sw1, defProxy, hoverID == "sw-def-sys")
	fillSolid(dc, rect{left + p.s(20), r1.bottom - 1, right - p.s(20), r1.bottom}, bgr(hexBorder))

	r2 := rect{left, listTop + rowH, right, listTop + rowH*2}
	drawText(dc, "Start with NoDPI", rect{r2.left + p.s(20), r2.top + p.s(14), r2.right - p.s(90), r2.top + p.s(34)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Launch the TLS ClientHello split relay automatically on boot", rect{r2.left + p.s(20), r2.top + p.s(36), r2.right - p.s(90), r2.top + p.s(54)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw2 := rect{r2.right - p.s(66), r2.top + p.s(23), r2.right - p.s(20), r2.top + p.s(47)}
	p.hits = append(p.hits, hitItem{id: "sw-def-nodpi", rc: sw2})
	drawSmoothSwitch(g, sw2, defNoDPI, hoverID == "sw-def-nodpi")
	fillSolid(dc, rect{left + p.s(20), r2.bottom - 1, right - p.s(20), r2.bottom}, bgr(hexBorder))

	r3 := rect{left, listTop + rowH*2, right, listTop + rowH*3}
	drawText(dc, "Tor Exit via Upstream Proxy", rect{r3.left + p.s(20), r3.top + p.s(14), r3.right - p.s(90), r3.top + p.s(34)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Default Tor relay path on boot (Off = direct, On = via proxy)", rect{r3.left + p.s(20), r3.top + p.s(36), r3.right - p.s(90), r3.top + p.s(54)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw3 := rect{r3.right - p.s(66), r3.top + p.s(23), r3.right - p.s(20), r3.top + p.s(47)}
	p.hits = append(p.hits, hitItem{id: "sw-def-tor-exit", rc: sw3})
	drawSmoothSwitch(g, sw3, defTorProxy, hoverID == "sw-def-tor-exit")
	fillSolid(dc, rect{left + p.s(20), r3.bottom - 1, right - p.s(20), r3.bottom}, bgr(hexBorder))

	r4 := rect{left, listTop + rowH*3, right, listBot}
	drawText(dc, "Tor Auto-Rotation on Boot", rect{r4.left + p.s(20), r4.top + p.s(14), r4.left + p.s(260), r4.top + p.s(34)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Default periodic NEWNYM interval when service starts", rect{r4.left + p.s(20), r4.top + p.s(36), r4.left + p.s(320), r4.top + p.s(54)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	presets := []struct {
		id, label string
		sec       int
	}{
		{"def-rot-0", "Off", 0},
		{"def-rot-30", "30s", 30},
		{"def-rot-60", "60s", 60},
		{"def-rot-300", "5m", 300},
	}
	bw := p.s(54)
	bx := r4.right - p.s(20) - int32(len(presets))*bw - int32(len(presets)-1)*p.s(6)
	for _, pr := range presets {
		rc := rect{bx, r4.top + p.s(19), bx + bw, r4.top + p.s(51)}
		p.hits = append(p.hits, hitItem{id: pr.id, rc: rc})
		drawFlatBtn(dc, g, rc, pr.label, p.fSmall, hoverID == pr.id, defRot == pr.sec)
		bx += bw + p.s(6)
	}

	actY := listBot + p.s(18)
	bSave := rect{left, actY, left + p.s(176), actY + p.s(36)}
	bApply := rect{bSave.right + p.s(10), actY, bSave.right + p.s(154), actY + p.s(36)}
	p.hits = append(p.hits, hitItem{id: "def-save", rc: bSave}, hitItem{id: "def-apply", rc: bApply})
	drawFlatBtn(dc, g, bSave, "Save Current State", p.fBody, hoverID == "def-save", false)
	bg := uint32(hexPrimaryBtn)
	if hoverID == "def-apply" {
		bg = hexPrimaryHov
	}
	g.RoundRect(bApply, float32(p.s(7)), argb(bg, 255), 0, 0)
	drawText(dc, "Apply Now", bApply, p.fBold, bgr(hexPrimaryInk), dtCenter|dtVCenter|dtSingleLine)

	p.paintToast(dc, left, right, actY+p.s(48), toast, toastKind)
}

func (p *panelApp) paintTorView(dc windows.Handle, g *gdipCanvas, left, right, h int32, st *daemon.StatusReport, toast, toastKind, hoverID string) {
	torActive := st != nil && st.Tor.Active
	dotHex := uint32(hexDim)
	title := "Tor Stopped"
	sub := "SOCKS5 127.0.0.1:9050  ·  Not running"
	btnLabel := "Start Tor"
	btnDanger := false
	if torActive {
		dotHex = hexGreen
		title = "Tor Running"
		ipStr := "fetching IP..."
		if st.Tor.IP != "" {
			ipStr = st.Tor.IP
		}
		sub = fmt.Sprintf("SOCKS5 127.0.0.1:9050  ·  Exit: %s  ·  IP: %s", st.Tor.Exit, ipStr)
		btnLabel = "Stop Tor"
		btnDanger = true
	} else if st != nil && st.Tor.Bin == "" {
		sub = "tor.exe not found — place Tor Expert Bundle next to SupsNetworkController.exe"
	}

	g.Circle(float32(left), float32(p.s(36)), float32(p.s(10)), argb(dotHex, 255))
	drawText(dc, title, rect{left + p.s(20), p.s(24), right - p.s(146), p.s(54)}, p.fHero, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, sub, rect{left + p.s(20), p.s(56), right - p.s(146), p.s(74)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	actBtn := rect{right - p.s(132), p.s(30), right, p.s(66)}
	p.hits = append(p.hits, hitItem{id: "tor-start-stop", rc: actBtn})
	if btnDanger {
		bg := uint32(hexRedBg)
		if hoverID == "tor-start-stop" {
			bg = 0x3A2226
		}
		g.RoundRect(actBtn, float32(p.s(7)), argb(bg, 255), argb(hexRedBorder, 255), 1)
		drawText(dc, btnLabel, actBtn, p.fBold, bgr(hexRed), dtCenter|dtVCenter|dtSingleLine)
	} else {
		bg := uint32(hexPrimaryBtn)
		if hoverID == "tor-start-stop" {
			bg = hexPrimaryHov
		}
		g.RoundRect(actBtn, float32(p.s(7)), argb(bg, 255), 0, 0)
		drawText(dc, btnLabel, actBtn, p.fBold, bgr(hexPrimaryInk), dtCenter|dtVCenter|dtSingleLine)
	}

	listTop := p.s(102)
	rowH := p.s(76)
	listBot := listTop + rowH*3
	g.RoundRect(rect{left, listTop, right, listBot}, float32(p.s(10)), argb(hexSurface, 255), argb(hexBorder, 255), 1)

	exitProxy := st != nil && st.Tor.Exit == "proxy"
	r1 := rect{left, listTop, right, listTop + rowH}
	drawText(dc, "Reach Tor via Upstream Proxy", rect{r1.left + p.s(20), r1.top + p.s(16), r1.right - p.s(90), r1.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "When enabled, Tor connects to its first relay through HTTPSProxy", rect{r1.left + p.s(20), r1.top + p.s(39), r1.right - p.s(90), r1.top + p.s(58)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	sw1 := rect{r1.right - p.s(66), r1.top + p.s(26), r1.right - p.s(20), r1.top + p.s(50)}
	p.hits = append(p.hits, hitItem{id: "sw-tor-exit", rc: sw1})
	drawSmoothSwitch(g, sw1, exitProxy, hoverID == "sw-tor-exit")

	fillSolid(dc, rect{left + p.s(20), r1.bottom - 1, right - p.s(20), r1.bottom}, bgr(hexBorder))

	r2 := rect{left, listTop + rowH, right, listTop + rowH*2}
	drawText(dc, "Tor Identity (NEWNYM)", rect{r2.left + p.s(20), r2.top + p.s(16), r2.right - p.s(160), r2.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Request a fresh circuit and new exit IP via ControlPort 9051", rect{r2.left + p.s(20), r2.top + p.s(39), r2.right - p.s(160), r2.top + p.s(58)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)
	newBtn := rect{r2.right - p.s(132), r2.top + p.s(20), r2.right - p.s(20), r2.top + p.s(56)}
	p.hits = append(p.hits, hitItem{id: "tor-newip", rc: newBtn})
	drawFlatBtn(dc, g, newBtn, "New IP", p.fBold, hoverID == "tor-newip", false)

	fillSolid(dc, rect{left + p.s(20), r2.bottom - 1, right - p.s(20), r2.bottom}, bgr(hexBorder))

	r3 := rect{left, listTop + rowH*2, right, listBot}
	drawText(dc, "Auto IP Rotation", rect{r3.left + p.s(20), r3.top + p.s(16), r3.left + p.s(220), r3.top + p.s(38)}, p.fBold, bgr(hexText), dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Periodically send SIGNAL NEWNYM on a timer", rect{r3.left + p.s(20), r3.top + p.s(39), r3.left + p.s(260), r3.top + p.s(58)}, p.fSmall, bgr(hexMuted), dtLeft|dtVCenter|dtSingleLine)

	curRot := 0
	if st != nil {
		curRot = st.Tor.Rotate
	}
	presets := []struct {
		id, label string
		sec       int
	}{
		{"tor-rot-0", "Off", 0},
		{"tor-rot-30", "30s", 30},
		{"tor-rot-60", "60s", 60},
		{"tor-rot-300", "5m", 300},
	}
	bw := p.s(54)
	bx := r3.right - p.s(20) - int32(len(presets))*bw - int32(len(presets)-1)*p.s(6)
	for _, pr := range presets {
		rc := rect{bx, r3.top + p.s(22), bx + bw, r3.top + p.s(54)}
		p.hits = append(p.hits, hitItem{id: pr.id, rc: rc})
		drawFlatBtn(dc, g, rc, pr.label, p.fSmall, hoverID == pr.id, curRot == pr.sec)
		bx += bw + p.s(6)
	}

	p.paintToast(dc, left, right, h-p.s(38), toast, toastKind)
}

func (p *panelApp) paintToast(dc windows.Handle, left, right, y int32, toast, kind string) {
	if toast == "" {
		return
	}
	tc := bgr(hexMuted)
	switch kind {
	case "ok":
		tc = bgr(hexGreen)
	case "warn":
		tc = bgr(hexAmber)
	case "err":
		tc = bgr(hexRed)
	}
	drawText(dc, toast, rect{left, y, right, y + p.s(20)}, p.fSmall, tc, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)
}

func drawFlatBtn(dc windows.Handle, g *gdipCanvas, rc rect, label string, font windows.Handle, hover, active bool) {
	bg, bd, fg := uint32(hexSurfaceHi), uint32(hexBorderHi), bgr(hexText)
	if active {
		bg, bd, fg = hexPrimaryBtn, hexPrimaryBtn, bgr(hexPrimaryInk)
	} else if hover {
		bg = hexHover
	}
	g.RoundRect(rc, 6, argb(bg, 255), argb(bd, 255), 1)
	drawText(dc, label, rc, font, fg, dtCenter|dtVCenter|dtSingleLine)
}

func drawSmoothSwitch(g *gdipCanvas, rc rect, on, hover bool) {
	h := float32(rc.bottom - rc.top)
	bg, bd := uint32(hexSurfaceHi), uint32(hexBorderHi)
	knob := uint32(0xC9CDD6)
	if hover && !on {
		bg = hexHover
	}
	if on {
		bg, bd, knob = hexGreen, hexGreen, 0xFFFFFF
	}
	g.RoundRect(rc, h/2, argb(bg, 255), argb(bd, 255), 1)
	pad := float32(3.5)
	kd := h - pad*2
	kx := float32(rc.left) + pad
	if on {
		kx = float32(rc.right) - pad - kd
	}
	g.Circle(kx, float32(rc.top)+pad, kd, argb(knob, 255))
}

func fillSolid(dc windows.Handle, rc rect, color uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(color))
	_, _, _ = procFillRect.Call(uintptr(dc), uintptr(unsafe.Pointer(&rc)), br)
	_, _, _ = procDeleteObject.Call(br)
}

func drawText(dc windows.Handle, s string, rc rect, font windows.Handle, color uint32, flags uint32) {
	u, err := windows.UTF16FromString(s)
	if err != nil || len(u) == 0 {
		return
	}
	oldFont, _, _ := procSelectObject.Call(uintptr(dc), uintptr(font))
	_, _, _ = procSetTextColor.Call(uintptr(dc), uintptr(color))
	_, _, _ = procDrawTextW.Call(uintptr(dc), uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&rc)), uintptr(flags|dtNoPrefix))
	_, _, _ = procSelectObject.Call(uintptr(dc), oldFont)
}

func setWinText(hwnd windows.Handle, s string) {
	u, _ := windows.UTF16PtrFromString(s)
	_, _, _ = procSetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(u)))
}

func getWinText(hwnd windows.Handle) string {
	n, _, _ := procGetWindowTextLengthW.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	_, _, _ = procGetWindowTextW.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), n+1)
	return windows.UTF16ToString(buf)
}

func panelWndProc(hwnd windows.Handle, message uint32, wParam, lParam uintptr) uintptr {
	p := activePanel
	switch message {
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		if p != nil {
			p.paint()
		}
		return 0
	case wmCtlColorEdit:
		if p != nil {
			_, _, _ = procSetTextColor.Call(wParam, uintptr(bgr(hexText)))
			_, _, _ = procSetBkColor.Call(wParam, uintptr(bgr(hexInputBg)))
			return uintptr(p.brEditBg)
		}
	case wmCtlColorStatic:
		if p != nil && windows.Handle(lParam) == p.logEdit {
			_, _, _ = procSetTextColor.Call(wParam, uintptr(bgr(hexText)))
			_, _, _ = procSetBkColor.Call(wParam, uintptr(bgr(hexConsoleBg)))
			return uintptr(p.brConsoleBg)
		}
	case wmMouseMove:
		if p != nil {
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			var hit string
			for _, h := range p.hits {
				if h.rc.contains(x, y) {
					hit = h.id
					break
				}
			}
			p.mu.Lock()
			changed := p.hoverID != hit
			p.hoverID = hit
			p.mu.Unlock()
			if changed {
				_, _, _ = procInvalidateRect.Call(uintptr(hwnd), 0, 0)
			}
		}
		return 0
	case wmSetCursor:
		if p != nil && (lParam&0xFFFF) == 1 {
			p.mu.RLock()
			over := p.hoverID != ""
			p.mu.RUnlock()
			if over {
				cur, _, _ := procLoadCursorW.Call(0, idcHand)
				_, _, _ = procSetCursor.Call(cur)
				return 1
			}
		}
	case wmLButtonUp:
		if p != nil {
			x := int32(int16(lParam & 0xFFFF))
			y := int32(int16((lParam >> 16) & 0xFFFF))
			p.handleClick(x, y)
		}
		return 0
	case wmPanelRefresh:
		if p != nil {
			p.syncChildControls()
			_, _, _ = procInvalidateRect.Call(uintptr(hwnd), 0, 0)
		}
		return 0
	case wmPanelLogsReady:
		if p != nil {
			p.mu.RLock()
			txt := p.logText
			p.mu.RUnlock()
			setWinText(p.logEdit, txt)
		}
		return 0
	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(message), wParam, lParam)
	return r
}

func focusExistingPanel() {
	title, _ := windows.UTF16PtrFromString("SupsNetworkController")
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
	if hwnd != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
		_, _, _ = procSetForegroundWindow.Call(hwnd)
	}
}
