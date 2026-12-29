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
	opaqueBk      = 2
	srccopy       = 0x00CC0020
	psSolid       = 0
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

	// Win32 COLORREF is 0x00BBGGRR
	colBg         = 0x00131111
	colSidebar    = 0x00191616
	colSurface    = 0x001F1B1B
	colSurface2   = 0x00272222
	colHover      = 0x00332C2C
	colBorder     = 0x00302A2A
	colBorderHi   = 0x00453E3E
	colText       = 0x00F5F4F4
	colMuted      = 0x00A39898
	colDim        = 0x00736868
	colAccent     = 0x0081B910 // #10B981
	colAccentBg   = 0x00243112
	colAccentText = 0x00172106
	colWarn       = 0x000B9EF5 // #F59E0B
	colWarnBg     = 0x00142736
	colDanger     = 0x004444EF // #EF4444
	colDangerBg   = 0x001C1B33
	colConsoleBg  = 0x000E0C0C
)

var (
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")
	dwmapi = windows.NewLazySystemDLL("dwmapi.dll")

	procDwmSetWindowAttr      = dwmapi.NewProc("DwmSetWindowAttribute")
	procShowWindow            = user32.NewProc("ShowWindow")
	procSendMessageW          = user32.NewProc("SendMessageW")
	procInvalidateRect        = user32.NewProc("InvalidateRect")
	procBeginPaint            = user32.NewProc("BeginPaint")
	procEndPaint              = user32.NewProc("EndPaint")
	procFillRect              = user32.NewProc("FillRect")
	procDrawTextW             = user32.NewProc("DrawTextW")
	procGetClientRect         = user32.NewProc("GetClientRect")
	procAdjustWindowRectEx    = user32.NewProc("AdjustWindowRectEx")
	procGetSystemMetrics      = user32.NewProc("GetSystemMetrics")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procSetCursor             = user32.NewProc("SetCursor")
	procSetWindowTextW        = user32.NewProc("SetWindowTextW")
	procGetWindowTextW        = user32.NewProc("GetWindowTextW")
	procGetWindowTextLengthW  = user32.NewProc("GetWindowTextLengthW")
	procGetFocus              = user32.NewProc("GetFocus")
	procMoveWindow            = user32.NewProc("MoveWindow")
	procCreateCompatibleDC    = gdi32.NewProc("CreateCompatibleDC")
	procCreateCompatibleBmp   = gdi32.NewProc("CreateCompatibleBitmap")
	procDeleteDC              = gdi32.NewProc("DeleteDC")
	procDeleteObject          = gdi32.NewProc("DeleteObject")
	procSelectObject          = gdi32.NewProc("SelectObject")
	procBitBlt                = gdi32.NewProc("BitBlt")
	procCreateSolidBrush      = gdi32.NewProc("CreateSolidBrush")
	procCreatePen             = gdi32.NewProc("CreatePen")
	procRoundRect             = gdi32.NewProc("RoundRect")
	procEllipse               = gdi32.NewProc("Ellipse")
	procSetBkMode             = gdi32.NewProc("SetBkMode")
	procSetBkColor            = gdi32.NewProc("SetBkColor")
	procSetTextColor          = gdi32.NewProc("SetTextColor")
	procCreateFontW           = gdi32.NewProc("CreateFontW")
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
	activeTab string // "overview" | "logs" | "defaults"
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

	p := &panelApp{
		client:    daemon.NewClient(daemon.DefaultControlAddr),
		dpi:       96,
		activeTab: "overview",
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
	p.fHero = makeFont("Segoe UI", p.s(22), fwSemiBold)
	p.fTitle = makeFont("Segoe UI", p.s(15), fwSemiBold)
	p.fBold = makeFont("Segoe UI", p.s(14), fwSemiBold)
	p.fBody = makeFont("Segoe UI", p.s(14), fwRegular)
	p.fSmall = makeFont("Segoe UI", p.s(12), fwRegular)
	p.fMono = makeFont("Consolas", p.s(13), fwRegular)

	b1, _, _ := procCreateSolidBrush.Call(colBg)
	b2, _, _ := procCreateSolidBrush.Call(colConsoleBg)
	p.brEditBg = windows.Handle(b1)
	p.brConsoleBg = windows.Handle(b2)

	editClass, _ := windows.UTF16PtrFromString("EDIT")
	empty, _ := windows.UTF16PtrFromString("")

	hAddr, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(editClass)), uintptr(unsafe.Pointer(empty)),
		wsChild|wsVisible|esAutoHScroll,
		uintptr(p.s(596)), uintptr(p.s(226)), uintptr(p.s(186)), uintptr(p.s(28)),
		uintptr(p.hwnd), 2001, uintptr(hInst), 0,
	)
	p.addrEdit = windows.Handle(hAddr)
	_, _, _ = procSendMessageW.Call(hAddr, wmSetFont, uintptr(p.fMono), 1)

	hLog, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(editClass)), uintptr(unsafe.Pointer(empty)),
		wsChild|esMultiline|esReadOnly|wsVScroll|esAutoVScroll,
		uintptr(p.s(222)), uintptr(p.s(112)), uintptr(p.s(656)), uintptr(p.s(446)),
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

	if tab == "overview" {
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
	p.toast = "Working..."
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
	case "nav-overview":
		p.setTab("overview")
	case "nav-logs":
		p.setTab("logs")
		p.fetchLogsAsync()
	case "nav-defaults":
		p.setTab("defaults")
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
	case "def-save":
		p.doPost("/defaults/save", nil)
	case "def-apply":
		p.doPost("/defaults/apply", nil)
	case "def-sys-normal":
		p.doPost("/defaults/set", map[string]string{"key": "system", "value": "normal"})
	case "def-sys-proxy":
		p.doPost("/defaults/set", map[string]string{"key": "system", "value": "proxy"})
	case "def-nodpi-off":
		p.doPost("/defaults/set", map[string]string{"key": "nodpi", "value": "off"})
	case "def-nodpi-on":
		p.doPost("/defaults/set", map[string]string{"key": "nodpi", "value": "on"})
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

	p.mu.RLock()
	st := p.status
	tab := p.activeTab
	logTab := p.logTab
	toast := p.toast
	toastKind := p.toastKind
	hoverID := p.hoverID
	p.mu.RUnlock()

	p.hits = p.hits[:0]

	// Main background + sidebar
	fillSolid(dc, rect{0, 0, w, h}, colBg)
	sideW := p.s(200)
	fillSolid(dc, rect{0, 0, sideW, h}, colSidebar)
	fillSolid(dc, rect{sideW - 1, 0, sideW, h}, colBorder)

	// Brand header
	dotCol := uint32(colDim)
	svcLabel := "Service offline"
	if st != nil && st.ServiceRunning {
		svcLabel = "Service running"
		if st.System.Tunnel || st.NoDPI.Active {
			dotCol = colAccent
		} else if st.System.Want == "proxy" {
			dotCol = colWarn
		}
	} else {
		dotCol = colDanger
	}
	drawRoundBox(dc, rect{p.s(16), p.s(18), p.s(44), p.s(46)}, p.s(7), colSurface2, colBorderHi)
	drawCircle(dc, p.s(25), p.s(27), p.s(10), dotCol)
	drawText(dc, "SupsNetwork", rect{p.s(54), p.s(16), sideW - p.s(10), p.s(34)}, p.fBold, colText, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, svcLabel, rect{p.s(54), p.s(33), sideW - p.s(10), p.s(48)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	fillSolid(dc, rect{p.s(14), p.s(60), sideW - p.s(14), p.s(61)}, colBorder)

	// Sidebar navigation
	navs := []struct {
		id, tab, label string
	}{
		{"nav-overview", "overview", "Overview"},
		{"nav-logs", "logs", "Logs"},
		{"nav-defaults", "defaults", "Boot Defaults"},
	}
	for i, n := range navs {
		y := p.s(74 + int32(i)*38)
		rc := rect{p.s(12), y, sideW - p.s(12), y + p.s(32)}
		p.hits = append(p.hits, hitItem{id: n.id, rc: rc})
		bg := uint32(colSidebar)
		bd := uint32(colSidebar)
		tc := uint32(colMuted)
		if tab == n.tab {
			bg, bd, tc = colSurface2, colBorder, colText
		} else if hoverID == n.id {
			bg, bd, tc = colSurface, colSurface, colText
		}
		drawRoundBox(dc, rc, p.s(6), bg, bd)
		drawText(dc, n.label, rect{rc.left + p.s(12), rc.top, rc.right - p.s(8), rc.bottom}, p.fBody, tc, dtLeft|dtVCenter|dtSingleLine)
	}

	// Sidebar bottom meta
	fillSolid(dc, rect{p.s(14), h - p.s(92), sideW - p.s(14), h - p.s(91)}, colBorder)
	sysVal, ndVal, protoVal := "-", "-", "-"
	if st != nil && st.ServiceRunning {
		if st.System.Tunnel {
			sysVal = "proxy"
			if st.System.UDP {
				protoVal = "SOCKS5+UDP"
			} else {
				protoVal = "HTTP"
			}
		} else {
			sysVal = st.System.Want
			protoVal = "direct"
		}
		if st.NoDPI.Active {
			ndVal = "on"
		} else {
			ndVal = "off"
		}
	}
	drawKV(dc, rect{p.s(16), h - p.s(82), sideW - p.s(16), h - p.s(62)}, "System", sysVal, p.fSmall, p.fMono)
	drawKV(dc, rect{p.s(16), h - p.s(58), sideW - p.s(16), h - p.s(38)}, "NoDPI", ndVal, p.fSmall, p.fMono)
	drawKV(dc, rect{p.s(16), h - p.s(34), sideW - p.s(16), h - p.s(14)}, "Transport", protoVal, p.fSmall, p.fMono)

	// Topbar
	topH := p.s(48)
	fillSolid(dc, rect{sideW, topH - 1, w, topH}, colBorder)
	viewTitle := "Overview"
	if tab == "logs" {
		viewTitle = "Logs"
	} else if tab == "defaults" {
		viewTitle = "Boot Defaults"
	}
	drawText(dc, viewTitle, rect{sideW + p.s(22), 0, sideW + p.s(220), topH}, p.fTitle, colText, dtLeft|dtVCenter|dtSingleLine)
	if toast != "" {
		tc := uint32(colMuted)
		switch toastKind {
		case "ok":
			tc = colAccent
		case "warn":
			tc = colWarn
		case "err":
			tc = colDanger
		}
		drawText(dc, toast, rect{sideW + p.s(230), 0, w - p.s(22), topH}, p.fSmall, tc, dtRight|dtVCenter|dtSingleLine|dtEndEllipsis)
	}

	switch tab {
	case "overview":
		p.paintOverview(dc, sideW, topH, w, h, st, hoverID)
	case "logs":
		p.paintLogs(dc, sideW, topH, w, logTab, hoverID)
	case "defaults":
		p.paintDefaults(dc, sideW, topH, w, st, hoverID)
	}

	_, _, _ = procBitBlt.Call(hdc, 0, 0, uintptr(w), uintptr(h), memDC, 0, 0, srccopy)
}

func (p *panelApp) paintOverview(dc windows.Handle, sideW, topH, w, h int32, st *daemon.StatusReport, hoverID string) {
	pad := p.s(20)
	left := sideW + pad
	right := w - pad

	// Hero card
	heroRc := rect{left, topH + p.s(16), right, topH + p.s(118)}
	drawRoundBox(dc, heroRc, p.s(10), colSurface, colBorder)

	heroTitle := "Service Offline"
	heroSub := "Start the SupsNetworkController Windows service to control the tunnel."
	btnLabel := "Connect Proxy"
	btnBg, btnBd, btnFg := uint32(colAccent), uint32(colAccent), uint32(colAccentText)
	tag1, tag1Ok := "", false
	tag2, tag2Ok := "", false
	tag3, tag3Ok := "NoDPI Off", false

	if st != nil && st.ServiceRunning {
		if st.System.Tunnel {
			heroTitle = "Connected via Proxy"
			heroSub = "System traffic is routed through " + st.Addr
			btnLabel = "Disconnect"
			btnBg, btnBd, btnFg = colDangerBg, colDanger, colDanger
			if st.System.UDP {
				tag1 = "SOCKS5 + UDP"
			} else {
				tag1 = "HTTP CONNECT"
			}
			tag1Ok = true
			tag2, tag2Ok = "DoT 1.1.1.1", true
		} else if st.System.Want == "proxy" {
			heroTitle = "Waiting for Proxy"
			heroSub = "Proxy unreachable; watchdog retries every 5s."
			btnLabel = "Switch to Normal"
			btnBg, btnBd, btnFg = colSurface2, colBorderHi, colText
			tag1 = "Waiting"
		} else {
			if st.NoDPI.Active {
				heroTitle = "Direct + NoDPI"
				heroSub = "Proxy off; TCP/443 uses TLS ClientHello splitting."
			} else {
				heroTitle = "Direct Connection"
				heroSub = "All traffic uses the default Windows interface."
			}
		}
		if st.NoDPI.Active {
			tag3, tag3Ok = "NoDPI Active", true
		}
	}

	drawText(dc, heroTitle, rect{heroRc.left + p.s(18), heroRc.top + p.s(12), heroRc.right - p.s(160), heroRc.top + p.s(38)}, p.fHero, colText, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, heroSub, rect{heroRc.left + p.s(18), heroRc.top + p.s(40), heroRc.right - p.s(160), heroRc.top + p.s(58)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine|dtEndEllipsis)

	tx := heroRc.left + p.s(18)
	ty := heroRc.top + p.s(68)
	for _, tg := range []struct {
		s  string
		ok bool
	}{{tag1, tag1Ok}, {tag2, tag2Ok}, {tag3, tag3Ok}} {
		if tg.s == "" {
			continue
		}
		tw := p.s(int32(len(tg.s))*7 + 20)
		trc := rect{tx, ty, tx + tw, ty + p.s(22)}
		bg, bd, fg := uint32(colSurface2), uint32(colBorder), uint32(colMuted)
		if tg.ok {
			bg, bd, fg = colAccentBg, colAccent, colAccent
		}
		drawRoundBox(dc, trc, p.s(5), bg, bd)
		drawText(dc, tg.s, trc, p.fSmall, fg, dtCenter|dtVCenter|dtSingleLine)
		tx += tw + p.s(8)
	}

	heroBtn := rect{heroRc.right - p.s(146), heroRc.top + p.s(33), heroRc.right - p.s(18), heroRc.top + p.s(69)}
	p.hits = append(p.hits, hitItem{id: "hero-btn", rc: heroBtn})
	if hoverID == "hero-btn" && btnBg == colSurface2 {
		btnBg = colHover
	}
	drawRoundBox(dc, heroBtn, p.s(7), btnBg, btnBd)
	drawText(dc, btnLabel, heroBtn, p.fBold, btnFg, dtCenter|dtVCenter|dtSingleLine)

	// Two columns below hero
	colTop := heroRc.bottom + p.s(14)
	colBot := h - pad
	gap := p.s(14)
	leftW := (right - left - gap) * 53 / 100
	leftCard := rect{left, colTop, left + leftW, colBot}
	rightCard := rect{left + leftW + gap, colTop, right, colBot}

	drawRoundBox(dc, leftCard, p.s(10), colSurface, colBorder)
	drawRoundBox(dc, rightCard, p.s(10), colSurface, colBorder)

	// Left card: Tunnel & Bypass
	drawText(dc, "TUNNEL & BYPASS", rect{leftCard.left + p.s(16), leftCard.top + p.s(14), leftCard.right - p.s(16), leftCard.top + p.s(30)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)

	sysOn := st != nil && st.System.Want == "proxy"
	ndOn := st != nil && st.NoDPI.Want == "on"

	r1Top := leftCard.top + p.s(42)
	drawText(dc, "System Proxy Tunnel", rect{leftCard.left + p.s(16), r1Top, leftCard.right - p.s(72), r1Top + p.s(20)}, p.fBold, colText, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Route all TCP/UDP via WinTun", rect{leftCard.left + p.s(16), r1Top + p.s(20), leftCard.right - p.s(72), r1Top + p.s(36)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	sw1 := rect{leftCard.right - p.s(60), r1Top + p.s(6), leftCard.right - p.s(16), r1Top + p.s(30)}
	p.hits = append(p.hits, hitItem{id: "sw-system", rc: sw1})
	drawSwitch(dc, sw1, sysOn)

	fillSolid(dc, rect{leftCard.left + p.s(16), r1Top + p.s(46), leftCard.right - p.s(16), r1Top + p.s(47)}, colBorder)

	r2Top := r1Top + p.s(58)
	drawText(dc, "NoDPI (TLS Split)", rect{leftCard.left + p.s(16), r2Top, leftCard.right - p.s(72), r2Top + p.s(20)}, p.fBold, colText, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Split ClientHello on TCP/443", rect{leftCard.left + p.s(16), r2Top + p.s(20), leftCard.right - p.s(72), r2Top + p.s(36)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	sw2 := rect{leftCard.right - p.s(60), r2Top + p.s(6), leftCard.right - p.s(16), r2Top + p.s(30)}
	p.hits = append(p.hits, hitItem{id: "sw-nodpi", rc: sw2})
	drawSwitch(dc, sw2, ndOn)

	fillSolid(dc, rect{leftCard.left + p.s(16), r2Top + p.s(48), leftCard.right - p.s(16), r2Top + p.s(49)}, colBorder)

	sbPID, ndPID, upStr := "-", "-", "-"
	if st != nil {
		if st.System.PID > 0 {
			sbPID = fmt.Sprintf("%d", st.System.PID)
		}
		if st.NoDPI.PID > 0 {
			ndPID = fmt.Sprintf("%d", st.NoDPI.PID)
		}
		if st.NoDPI.Active {
			if st.NoDPI.Upstream != "" {
				upStr = st.NoDPI.Upstream
			} else {
				upStr = "direct"
			}
		}
	}
	ky := r2Top + p.s(60)
	for _, kv := range [][2]string{
		{"WinTun Adapter", "SupsNetTun"},
		{"DNS Resolver", "1.1.1.1:853 (DoT)"},
		{"sing-box PID", sbPID},
		{"NoDPI Relay PID", ndPID},
		{"Relay Upstream", upStr},
	} {
		drawKV(dc, rect{leftCard.left + p.s(16), ky, leftCard.right - p.s(16), ky + p.s(22)}, kv[0], kv[1], p.fSmall, p.fMono)
		ky += p.s(26)
	}

	// Right card: Upstream Proxy + Boot Defaults
	drawText(dc, "UPSTREAM PROXY", rect{rightCard.left + p.s(16), rightCard.top + p.s(14), rightCard.right - p.s(100), rightCard.top + p.s(30)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	reachTxt, reachCol := "Not set", uint32(colMuted)
	if st != nil && st.Addr != "" {
		if st.ProxyReachable {
			reachTxt, reachCol = "Reachable", colAccent
		} else {
			reachTxt, reachCol = "Unreachable", colDanger
		}
	}
	drawText(dc, reachTxt, rect{rightCard.right - p.s(105), rightCard.top + p.s(14), rightCard.right - p.s(16), rightCard.top + p.s(30)}, p.fSmall, reachCol, dtRight|dtVCenter|dtSingleLine)

	// Border around native EDIT control + Save button
	editBox := rect{rightCard.left + p.s(16), rightCard.top + p.s(42), rightCard.right - p.s(86), rightCard.top + p.s(76)}
	drawRoundBox(dc, editBox, p.s(6), colBg, colBorderHi)
	_, _, _ = procMoveWindow.Call(uintptr(p.addrEdit), uintptr(editBox.left+p.s(8)), uintptr(editBox.top+p.s(7)), uintptr(editBox.right-editBox.left-p.s(16)), uintptr(editBox.bottom-editBox.top-p.s(12)), 1)

	saveBtn := rect{rightCard.right - p.s(78), editBox.top, rightCard.right - p.s(16), editBox.bottom}
	p.hits = append(p.hits, hitItem{id: "addr-save", rc: saveBtn})
	drawRoundBox(dc, saveBtn, p.s(6), colAccent, colAccent)
	drawText(dc, "Save", saveBtn, p.fBold, colAccentText, dtCenter|dtVCenter|dtSingleLine)

	drawText(dc, "SOCKS5 UDP is detected automatically;", rect{rightCard.left + p.s(16), editBox.bottom + p.s(10), rightCard.right - p.s(16), editBox.bottom + p.s(26)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "falls back to HTTP CONNECT otherwise.", rect{rightCard.left + p.s(16), editBox.bottom + p.s(26), rightCard.right - p.s(16), editBox.bottom + p.s(42)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)

	// Boot defaults summary in right card
	divY := rightCard.bottom - p.s(154)
	fillSolid(dc, rect{rightCard.left + p.s(16), divY, rightCard.right - p.s(16), divY + 1}, colBorder)
	drawText(dc, "SAVED BOOT DEFAULTS", rect{rightCard.left + p.s(16), divY + p.s(14), rightCard.right - p.s(16), divY + p.s(30)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)

	defSys, defND := "-", "-"
	if st != nil {
		defSys = st.Defaults.System
		defND = st.Defaults.NoDPI
	}
	drawKV(dc, rect{rightCard.left + p.s(16), divY + p.s(38), rightCard.right - p.s(16), divY + p.s(60)}, "Default Mode", defSys, p.fSmall, p.fMono)
	drawKV(dc, rect{rightCard.left + p.s(16), divY + p.s(64), rightCard.right - p.s(16), divY + p.s(86)}, "Default NoDPI", defND, p.fSmall, p.fMono)

	btnY := rightCard.bottom - p.s(48)
	halfW := (rightCard.right - rightCard.left - p.s(40)) / 2
	bSave := rect{rightCard.left + p.s(16), btnY, rightCard.left + p.s(16) + halfW, btnY + p.s(32)}
	bApply := rect{bSave.right + p.s(8), btnY, rightCard.right - p.s(16), btnY + p.s(32)}
	p.hits = append(p.hits, hitItem{id: "def-save", rc: bSave}, hitItem{id: "def-apply", rc: bApply})
	drawBtn(dc, bSave, "Save Current", p.fSmall, hoverID == "def-save", false)
	drawBtn(dc, bApply, "Apply Saved", p.fSmall, hoverID == "def-apply", false)
}

func (p *panelApp) paintLogs(dc windows.Handle, sideW, topH, w int32, logTab, hoverID string) {
	left := sideW + p.s(20)
	y := topH + p.s(16)
	tabs := []struct {
		id, name, label string
	}{
		{"log-service", "service", "Service"},
		{"log-sing-box", "sing-box", "sing-box"},
		{"log-nodpi", "nodpi", "NoDPI Relay"},
	}
	tx := left
	for _, tb := range tabs {
		tw := p.s(96)
		rc := rect{tx, y, tx + tw, y + p.s(30)}
		p.hits = append(p.hits, hitItem{id: tb.id, rc: rc})
		drawBtn(dc, rc, tb.label, p.fSmall, hoverID == tb.id, logTab == tb.name)
		tx += tw + p.s(8)
	}
	refRc := rect{w - p.s(106), y, w - p.s(20), y + p.s(30)}
	p.hits = append(p.hits, hitItem{id: "log-refresh", rc: refRc})
	drawBtn(dc, refRc, "Refresh", p.fSmall, hoverID == "log-refresh", false)

	boxRc := rect{left, y + p.s(42), w - p.s(20), p.s(panelH) - p.s(20)}
	drawRoundBox(dc, boxRc, p.s(8), colConsoleBg, colBorder)
	_, _, _ = procMoveWindow.Call(uintptr(p.logEdit), uintptr(boxRc.left+p.s(8)), uintptr(boxRc.top+p.s(8)), uintptr(boxRc.right-boxRc.left-p.s(16)), uintptr(boxRc.bottom-boxRc.top-p.s(16)), 1)
}

func (p *panelApp) paintDefaults(dc windows.Handle, sideW, topH, w int32, st *daemon.StatusReport, hoverID string) {
	left := sideW + p.s(20)
	right := w - p.s(20)
	y := topH + p.s(18)
	gap := p.s(14)
	cw := (right - left - gap) / 2

	c1 := rect{left, y, left + cw, y + p.s(132)}
	c2 := rect{c1.right + gap, y, right, y + p.s(132)}
	drawRoundBox(dc, c1, p.s(10), colSurface, colBorder)
	drawRoundBox(dc, c2, p.s(10), colSurface, colBorder)

	drawText(dc, "ON BOOT: SYSTEM MODE", rect{c1.left + p.s(16), c1.top + p.s(14), c1.right - p.s(16), c1.top + p.s(30)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Applied when the Windows service starts.", rect{c1.left + p.s(16), c1.top + p.s(34), c1.right - p.s(16), c1.top + p.s(52)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)

	drawText(dc, "ON BOOT: NODPI", rect{c2.left + p.s(16), c2.top + p.s(14), c2.right - p.s(16), c2.top + p.s(30)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, "Start TLS ClientHello split automatically.", rect{c2.left + p.s(16), c2.top + p.s(34), c2.right - p.s(16), c2.top + p.s(52)}, p.fSmall, colMuted, dtLeft|dtVCenter|dtSingleLine)

	bw := (cw - p.s(40)) / 2
	defSysNormal := st == nil || st.Defaults.System != "proxy"
	defNoDPIOn := st != nil && st.Defaults.NoDPI == "on"

	bSN := rect{c1.left + p.s(16), c1.top + p.s(76), c1.left + p.s(16) + bw, c1.top + p.s(110)}
	bSP := rect{bSN.right + p.s(8), c1.top + p.s(76), c1.right - p.s(16), c1.top + p.s(110)}
	p.hits = append(p.hits, hitItem{id: "def-sys-normal", rc: bSN}, hitItem{id: "def-sys-proxy", rc: bSP})
	drawBtn(dc, bSN, "Normal", p.fBody, hoverID == "def-sys-normal", defSysNormal)
	drawBtn(dc, bSP, "Proxy", p.fBody, hoverID == "def-sys-proxy", !defSysNormal)

	bNO := rect{c2.left + p.s(16), c2.top + p.s(76), c2.left + p.s(16) + bw, c2.top + p.s(110)}
	bN1 := rect{bNO.right + p.s(8), c2.top + p.s(76), c2.right - p.s(16), c2.top + p.s(110)}
	p.hits = append(p.hits, hitItem{id: "def-nodpi-off", rc: bNO}, hitItem{id: "def-nodpi-on", rc: bN1})
	drawBtn(dc, bNO, "Off", p.fBody, hoverID == "def-nodpi-off", !defNoDPIOn)
	drawBtn(dc, bN1, "On", p.fBody, hoverID == "def-nodpi-on", defNoDPIOn)

	actY := c1.bottom + p.s(18)
	bSave := rect{left, actY, left + p.s(190), actY + p.s(36)}
	bApply := rect{bSave.right + p.s(10), actY, bSave.right + p.s(210), actY + p.s(36)}
	p.hits = append(p.hits, hitItem{id: "def-save", rc: bSave}, hitItem{id: "def-apply", rc: bApply})
	drawBtn(dc, bSave, "Save Current Live State", p.fBody, hoverID == "def-save", false)
	drawRoundBox(dc, bApply, p.s(7), colAccent, colAccent)
	drawText(dc, "Apply Saved Defaults Now", bApply, p.fBold, colAccentText, dtCenter|dtVCenter|dtSingleLine)
}

func drawBtn(dc windows.Handle, rc rect, label string, font windows.Handle, hover, selected bool) {
	bg, bd, fg := uint32(colSurface2), uint32(colBorderHi), uint32(colText)
	if selected {
		bg, bd, fg = colAccentBg, colAccent, colAccent
	} else if hover {
		bg = colHover
	}
	drawRoundBox(dc, rc, 6, bg, bd)
	drawText(dc, label, rc, font, fg, dtCenter|dtVCenter|dtSingleLine)
}

func drawSwitch(dc windows.Handle, rc rect, on bool) {
	h := rc.bottom - rc.top
	bg, bd := uint32(colSurface2), uint32(colBorderHi)
	knobCol := uint32(colMuted)
	if on {
		bg, bd, knobCol = colAccent, colAccent, colAccentText
	}
	drawRoundBox(dc, rc, h, bg, bd)
	pad := int32(3)
	kd := h - pad*2
	kx := rc.left + pad
	if on {
		kx = rc.right - pad - kd
	}
	drawCircle(dc, kx, rc.top+pad, kd, knobCol)
}

func drawKV(dc windows.Handle, rc rect, k, v string, fk, fv windows.Handle) {
	mid := rc.left + (rc.right-rc.left)/2
	drawText(dc, k, rect{rc.left, rc.top, mid, rc.bottom}, fk, colMuted, dtLeft|dtVCenter|dtSingleLine)
	drawText(dc, v, rect{mid, rc.top, rc.right, rc.bottom}, fv, colText, dtRight|dtVCenter|dtSingleLine|dtEndEllipsis)
}

func fillSolid(dc windows.Handle, rc rect, color uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(color))
	_, _, _ = procFillRect.Call(uintptr(dc), uintptr(unsafe.Pointer(&rc)), br)
	_, _, _ = procDeleteObject.Call(br)
}

func drawRoundBox(dc windows.Handle, rc rect, radius int32, fill, border uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fill))
	pen, _, _ := procCreatePen.Call(psSolid, 1, uintptr(border))
	oldBr, _, _ := procSelectObject.Call(uintptr(dc), br)
	oldPen, _, _ := procSelectObject.Call(uintptr(dc), pen)
	_, _, _ = procRoundRect.Call(uintptr(dc), uintptr(rc.left), uintptr(rc.top), uintptr(rc.right), uintptr(rc.bottom), uintptr(radius*2), uintptr(radius*2))
	_, _, _ = procSelectObject.Call(uintptr(dc), oldBr)
	_, _, _ = procSelectObject.Call(uintptr(dc), oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
}

func drawCircle(dc windows.Handle, x, y, d int32, fill uint32) {
	br, _, _ := procCreateSolidBrush.Call(uintptr(fill))
	pen, _, _ := procCreatePen.Call(psSolid, 1, uintptr(fill))
	oldBr, _, _ := procSelectObject.Call(uintptr(dc), br)
	oldPen, _, _ := procSelectObject.Call(uintptr(dc), pen)
	_, _, _ = procEllipse.Call(uintptr(dc), uintptr(x), uintptr(y), uintptr(x+d), uintptr(y+d))
	_, _, _ = procSelectObject.Call(uintptr(dc), oldBr)
	_, _, _ = procSelectObject.Call(uintptr(dc), oldPen)
	_, _, _ = procDeleteObject.Call(br)
	_, _, _ = procDeleteObject.Call(pen)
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
			_, _, _ = procSetTextColor.Call(wParam, colText)
			_, _, _ = procSetBkColor.Call(wParam, colBg)
			return uintptr(p.brEditBg)
		}
	case wmCtlColorStatic:
		if p != nil && windows.Handle(lParam) == p.logEdit {
			_, _, _ = procSetTextColor.Call(wParam, colText)
			_, _, _ = procSetBkColor.Call(wParam, colConsoleBg)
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
