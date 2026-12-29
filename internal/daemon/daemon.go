package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/probe"
	"github.com/sups/SupsNetworkController/internal/tor"
	"github.com/sups/SupsNetworkController/internal/tunnel"
)

const (
	DefaultControlAddr = "127.0.0.1:12349"
	WatchdogInterval   = 5 * time.Second
	FailThreshold      = 3
)

type StatusReport struct {
	Addr           string `json:"addr"`
	ProxyReachable bool   `json:"proxy_reachable"`
	ServiceRunning bool   `json:"service_running"`
	System         struct {
		Want   string `json:"want"`
		Tunnel bool   `json:"tunnel"`
		Scheme string `json:"scheme,omitempty"`
		UDP    bool   `json:"udp"`
		PID    int    `json:"pid,omitempty"`
	} `json:"system"`
	NoDPI struct {
		Want     string `json:"want"`
		Active   bool   `json:"active"`
		PID      int    `json:"pid,omitempty"`
		Upstream string `json:"upstream,omitempty"`
	} `json:"nodpi"`
	Tor struct {
		Active   bool   `json:"active"`
		ExitWant string `json:"exit_want"`
		Exit     string `json:"exit"`
		Control  bool   `json:"control"`
		Rotate   int    `json:"rotate"`
		IP       string `json:"ip,omitempty"`
		Bin      string `json:"bin,omitempty"`
	} `json:"tor"`
	Defaults struct {
		Saved   bool   `json:"saved"`
		System  string `json:"system"`
		NoDPI   string `json:"nodpi"`
		TorExit string `json:"tor_exit"`
		Rotate  int    `json:"rotate"`
	} `json:"defaults"`
	Deps struct {
		SingBox string `json:"sing_box"`
		Wintun  bool   `json:"wintun"`
		Tor     string `json:"tor"`
	} `json:"deps"`
}

type ActionResponse struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
	Warning string `json:"warning,omitempty"`
	Error   string `json:"error,omitempty"`
}

type Daemon struct {
	Store       *config.Store
	Mgr         *tunnel.Manager
	Tor         *tor.Manager
	ControlAddr string
	Logger      *log.Logger

	mu         sync.Mutex
	failCount  int
	rotateSec  int
	rotateStop chan struct{}
	torIP      string
	reachable  func(string, time.Duration) bool
}

func New(store *config.Store, mgr *tunnel.Manager) *Daemon {
	return &Daemon{
		Store:       store,
		Mgr:         mgr,
		Tor:         tor.NewManager(mgr.StateDir),
		ControlAddr: DefaultControlAddr,
		reachable:   probe.Reachable,
	}
}

func (d *Daemon) logf(format string, args ...any) {
	if d.Logger != nil {
		d.Logger.Printf(format, args...)
	}
}

func (d *Daemon) isReachable(addr string) bool {
	if !config.ValidAddr(addr) {
		return false
	}
	return d.reachable(addr, probe.DefaultTimeout)
}

func (d *Daemon) Status(serviceRunning bool) StatusReport {
	d.mu.Lock()
	defer d.mu.Unlock()

	addr := d.Store.Get(config.KeyProxyAddr)
	wantSys := d.Store.Get(config.KeySystem)
	if wantSys == "" {
		wantSys = "normal"
	}
	wantND := d.Store.Get(config.KeyNoDPI)
	if wantND == "" {
		wantND = "off"
	}
	wantTorExit := d.Store.Get(config.KeyTorExit)
	if wantTorExit == "" {
		wantTorExit = "direct"
	}
	reach := d.isReachable(addr)
	st, tunUp := d.Mgr.ReadState()
	ndSt, ndUp := d.Mgr.ReadNoDPIState()

	proxyUp := tunUp && st.SystemProxy
	nodpiActive := tunUp && st.NoDPI && ndUp
	torActive := d.Tor.Running()
	torCtl := false
	if torActive {
		torCtl = d.Tor.ControlOK()
	}

	var out StatusReport
	out.Addr = addr
	out.ProxyReachable = reach
	out.ServiceRunning = serviceRunning
	out.System.Want = wantSys
	out.System.Tunnel = proxyUp
	if proxyUp {
		out.System.Scheme = st.Scheme
		out.System.UDP = st.UDP
		out.System.PID = st.PID
	}
	out.NoDPI.Want = wantND
	out.NoDPI.Active = nodpiActive
	if ndUp {
		out.NoDPI.PID = ndSt.PID
		out.NoDPI.Upstream = ndSt.Upstream
	}
	out.Tor.Active = torActive
	out.Tor.ExitWant = wantTorExit
	out.Tor.Exit = d.Tor.ExitState()
	out.Tor.Control = torCtl
	out.Tor.Rotate = d.rotateSec
	if torActive {
		out.Tor.IP = d.torIP
	}
	out.Tor.Bin = d.Tor.TorBin
	out.Defaults.Saved = d.Store.DefaultsSaved()
	out.Defaults.System = d.Store.DefaultSystem()
	out.Defaults.NoDPI = d.Store.DefaultNoDPI()
	out.Defaults.TorExit = d.Store.DefaultTorExit()
	out.Defaults.Rotate = d.Store.DefaultRotate()
	out.Deps.SingBox = d.Mgr.SingBoxBin
	out.Deps.Wintun = d.Mgr.WintunPresent()
	out.Deps.Tor = d.Tor.TorBin
	return out
}

func (d *Daemon) SetAddr(addr string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !config.ValidAddr(addr) {
		return ActionResponse{Error: fmt.Sprintf("not a host:port address: %s", addr)}
	}
	st, up := d.Mgr.ReadState()
	sysActive := d.Store.Get(config.KeySystem) == "proxy" && up && st.SystemProxy
	torProxyActive := d.Store.Get(config.KeyTorExit) == "proxy" && d.Tor.Running()
	if (sysActive || torProxyActive) && !d.isReachable(addr) {
		return ActionResponse{Error: fmt.Sprintf("proxy is not answering at %s; address unchanged", addr)}
	}
	if sysActive {
		if _, err := d.Mgr.Reconcile(true, d.Store.Get(config.KeyNoDPI) == "on", addr); err != nil {
			return ActionResponse{Error: err.Error()}
		}
	}
	if torProxyActive {
		if err := d.Tor.Start("proxy", addr); err != nil {
			return ActionResponse{Error: err.Error()}
		}
	}
	if err := d.Store.Set(config.KeyProxyAddr, addr); err != nil {
		return ActionResponse{Error: fmt.Sprintf("failed to save config: %v", err)}
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("proxy address -> %s", addr)}
}

func (d *Daemon) SetSystem(mode string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.setSystemLocked(mode)
}

func (d *Daemon) setSystemLocked(mode string) ActionResponse {
	wantND := d.Store.Get(config.KeyNoDPI) == "on"
	switch mode {
	case "proxy":
		addr := d.Store.Get(config.KeyProxyAddr)
		if !config.ValidAddr(addr) {
			return ActionResponse{Error: "no proxy address: SupsNetworkController addr host:port"}
		}
		if err := d.Store.Set(config.KeySystem, "proxy"); err != nil {
			return ActionResponse{Error: fmt.Sprintf("failed to save config: %v", err)}
		}
		d.failCount = 0
		if !d.isReachable(addr) {
			if _, err := d.Mgr.Reconcile(false, wantND, ""); err != nil {
				return ActionResponse{Error: err.Error()}
			}
			return ActionResponse{OK: true, Warning: fmt.Sprintf("system -> proxy (waiting for %s)", addr)}
		}
		st, err := d.Mgr.Reconcile(true, wantND, addr)
		if err != nil {
			return ActionResponse{Error: err.Error()}
		}
		m := "HTTP"
		if st.UDP {
			m = "SOCKS5+UDP"
		}
		return ActionResponse{OK: true, Message: fmt.Sprintf("system -> proxy (%s, %s, pid %d)", addr, m, st.PID)}

	case "normal":
		d.failCount = 0
		if _, err := d.Mgr.Reconcile(false, wantND, ""); err != nil {
			return ActionResponse{Error: err.Error()}
		}
		if err := d.Store.Set(config.KeySystem, "normal"); err != nil {
			return ActionResponse{Error: fmt.Sprintf("failed to save config: %v", err)}
		}
		return ActionResponse{OK: true, Message: "system -> normal"}

	default:
		return ActionResponse{Error: "system takes normal or proxy"}
	}
}

func (d *Daemon) SetNoDPI(mode string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.setNoDPILocked(mode)
}

func (d *Daemon) setNoDPILocked(mode string) ActionResponse {
	var enable bool
	switch mode {
	case "on":
		enable = true
	case "off":
		enable = false
	default:
		return ActionResponse{Error: "nodpi takes on or off"}
	}
	addr := d.Store.Get(config.KeyProxyAddr)
	effectiveProxy := d.Store.Get(config.KeySystem) == "proxy" && d.isReachable(addr)
	if _, err := d.Mgr.Reconcile(effectiveProxy, enable, addr); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	if err := d.Store.Set(config.KeyNoDPI, mode); err != nil {
		return ActionResponse{Error: fmt.Sprintf("failed to save config: %v", err)}
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("NoDPI -> %s", mode)}
}

func (d *Daemon) SetTorExit(mode string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.setTorExitLocked(mode)
}

func (d *Daemon) setTorExitLocked(mode string) ActionResponse {
	if mode != "direct" && mode != "proxy" {
		return ActionResponse{Error: "tor exit takes direct or proxy"}
	}
	addr := ""
	if mode == "proxy" {
		addr = d.Store.Get(config.KeyProxyAddr)
		if !config.ValidAddr(addr) {
			return ActionResponse{Error: "no proxy address: SupsNetworkController addr host:port"}
		}
	}
	if err := d.Tor.Start(mode, addr); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	if err := d.Store.Set(config.KeyTorExit, mode); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	go d.refreshTorIP()
	return ActionResponse{OK: true, Message: fmt.Sprintf("tor exit -> %s", mode)}
}

func (d *Daemon) TorStop() ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stopRotateLocked()
	if err := d.Tor.Stop(); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	d.torIP = ""
	return ActionResponse{OK: true, Message: "tor stopped"}
}

func (d *Daemon) TorNewIP() ActionResponse {
	d.mu.Lock()
	if !d.Tor.Running() {
		want := d.Store.Get(config.KeyTorExit)
		if want == "" {
			want = "direct"
		}
		if res := d.setTorExitLocked(want); !res.OK {
			d.mu.Unlock()
			return res
		}
	}
	err := d.Tor.NewIP()
	d.mu.Unlock()
	if err != nil {
		return ActionResponse{Error: err.Error()}
	}
	ip, _ := d.Tor.QueryExitIP()
	if ip != "" {
		d.mu.Lock()
		d.torIP = ip
		d.mu.Unlock()
		return ActionResponse{OK: true, Message: fmt.Sprintf("new Tor identity (%s)", ip)}
	}
	return ActionResponse{OK: true, Message: "new Tor identity requested"}
}

func (d *Daemon) TorRotate(seconds int) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.setTorRotateLocked(seconds)
}

func (d *Daemon) setTorRotateLocked(seconds int) ActionResponse {
	if seconds <= 0 {
		d.stopRotateLocked()
		_ = d.Store.Set(config.KeyRotate, "0")
		return ActionResponse{OK: true, Message: "tor rotation off"}
	}
	if seconds < tor.RotateMinSeconds {
		return ActionResponse{Error: fmt.Sprintf("rotate takes seconds (at least %d) or off", tor.RotateMinSeconds)}
	}
	if !d.Tor.Running() {
		want := d.Store.Get(config.KeyTorExit)
		if want == "" {
			want = "direct"
		}
		if res := d.setTorExitLocked(want); !res.OK {
			return res
		}
	}
	d.stopRotateLocked()
	stopCh := make(chan struct{})
	d.rotateStop = stopCh
	d.rotateSec = seconds
	_ = d.Store.Set(config.KeyRotate, strconv.Itoa(seconds))

	go func(sec int, stop <-chan struct{}) {
		t := time.NewTicker(time.Duration(sec) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if err := d.Tor.NewIP(); err == nil {
					d.refreshTorIP()
				}
			}
		}
	}(seconds, stopCh)

	return ActionResponse{OK: true, Message: fmt.Sprintf("new Tor identity every %d s", seconds)}
}

func (d *Daemon) stopRotateLocked() {
	if d.rotateStop != nil {
		close(d.rotateStop)
		d.rotateStop = nil
	}
	d.rotateSec = 0
}

func (d *Daemon) refreshTorIP() {
	if ip, err := d.Tor.QueryExitIP(); err == nil && ip != "" {
		d.mu.Lock()
		d.torIP = ip
		d.mu.Unlock()
	}
}

func (d *Daemon) TorSetup() ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.Tor.TorBin == "" {
		return ActionResponse{Error: "tor binary not found (install Tor Expert Bundle or system tor)"}
	}
	want := d.Store.Get(config.KeyTorExit)
	if want == "" {
		want = "direct"
	}
	addr := d.Store.Get(config.KeyProxyAddr)
	if want == "proxy" && !config.ValidAddr(addr) {
		want = "direct"
	}
	if err := d.Tor.WriteTorrc(want, addr); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("tor configured (%s)", d.Tor.TorrcPath())}
}

func (d *Daemon) DefaultsSave() ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	sys := "normal"
	nodpi := "off"
	if st, up := d.Mgr.ReadState(); up {
		if st.SystemProxy {
			sys = "proxy"
		}
		if st.NoDPI {
			if _, ndUp := d.Mgr.ReadNoDPIState(); ndUp {
				nodpi = "on"
			}
		}
	}
	torExit := d.Tor.ExitState()
	rot := d.rotateSec

	for k, v := range map[string]string{
		config.KeyDefaultSystem:  sys,
		config.KeyDefaultNoDPI:   nodpi,
		config.KeyDefaultTorExit: torExit,
		config.KeyDefaultRotate:  strconv.Itoa(rot),
	} {
		if err := d.Store.Set(k, v); err != nil {
			return ActionResponse{Error: err.Error()}
		}
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("defaults saved (system=%s, nodpi=%s, tor=%s, rotate=%d)", sys, nodpi, torExit, rot)}
}

func (d *Daemon) DefaultsSet(key, val string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	switch key {
	case "system":
		if val != "normal" && val != "proxy" {
			return ActionResponse{Error: "default system takes normal or proxy"}
		}
		if err := d.Store.Set(config.KeyDefaultSystem, val); err != nil {
			return ActionResponse{Error: err.Error()}
		}
		return ActionResponse{OK: true, Message: fmt.Sprintf("default system -> %s", val)}
	case "nodpi":
		if val != "on" && val != "off" {
			return ActionResponse{Error: "default nodpi takes on or off"}
		}
		if err := d.Store.Set(config.KeyDefaultNoDPI, val); err != nil {
			return ActionResponse{Error: err.Error()}
		}
		return ActionResponse{OK: true, Message: fmt.Sprintf("default nodpi -> %s", val)}
	case "tor-exit", "tor":
		if val != "direct" && val != "proxy" {
			return ActionResponse{Error: "default tor-exit takes direct or proxy"}
		}
		if err := d.Store.Set(config.KeyDefaultTorExit, val); err != nil {
			return ActionResponse{Error: err.Error()}
		}
		return ActionResponse{OK: true, Message: fmt.Sprintf("default tor exit -> %s", val)}
	case "rotate":
		if val == "off" || val == "0" {
			if err := d.Store.Set(config.KeyDefaultRotate, "0"); err != nil {
				return ActionResponse{Error: err.Error()}
			}
			return ActionResponse{OK: true, Message: "default tor rotate -> off"}
		}
		sec, err := strconv.Atoi(val)
		if err != nil || sec < tor.RotateMinSeconds {
			return ActionResponse{Error: fmt.Sprintf("default rotate takes seconds (at least %d) or off", tor.RotateMinSeconds)}
		}
		if err := d.Store.Set(config.KeyDefaultRotate, strconv.Itoa(sec)); err != nil {
			return ActionResponse{Error: err.Error()}
		}
		return ActionResponse{OK: true, Message: fmt.Sprintf("default tor rotate -> %d s", sec)}
	default:
		return ActionResponse{Error: "defaults set key must be system, nodpi, tor-exit, or rotate"}
	}
}

func (d *Daemon) DefaultsApply() ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	sys := d.Store.DefaultSystem()
	nd := d.Store.DefaultNoDPI()
	torExit := d.Store.DefaultTorExit()
	rot := d.Store.DefaultRotate()
	addr := d.Store.Get(config.KeyProxyAddr)

	if err := d.Store.Set(config.KeySystem, sys); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	if err := d.Store.Set(config.KeyNoDPI, nd); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	d.failCount = 0

	wantProxy := sys == "proxy"
	wantNoDPI := nd == "on"
	warning := ""

	effectiveProxy := false
	if wantProxy {
		if !config.ValidAddr(addr) {
			warning = "default system is proxy, but no proxy address is set"
		} else if !d.isReachable(addr) {
			warning = fmt.Sprintf("system -> proxy (waiting for %s)", addr)
		} else {
			effectiveProxy = true
		}
	}

	if _, err := d.Mgr.Reconcile(effectiveProxy, wantNoDPI, addr); err != nil {
		return ActionResponse{Error: err.Error()}
	}

	if d.Tor.Running() || (d.Tor.TorBin != "" && (torExit == "proxy" || rot > 0)) {
		if res := d.setTorExitLocked(torExit); !res.OK {
			d.logf("defaults tor exit warning: %s", res.Error)
		}
	} else {
		_ = d.Store.Set(config.KeyTorExit, torExit)
	}
	if rot > 0 && d.Tor.TorBin != "" {
		_ = d.setTorRotateLocked(rot)
	} else if d.rotateSec > 0 {
		_ = d.setTorRotateLocked(0)
	}
	return ActionResponse{
		OK:      true,
		Warning: warning,
		Message: fmt.Sprintf("defaults applied (system=%s, nodpi=%s, tor=%s)", sys, nd, torExit),
	}
}

func (d *Daemon) ReconcileOnce() {
	d.mu.Lock()
	defer d.mu.Unlock()

	wantSys := d.Store.Get(config.KeySystem)
	wantND := d.Store.Get(config.KeyNoDPI) == "on"
	addr := d.Store.Get(config.KeyProxyAddr)

	if wantSys != "proxy" || !config.ValidAddr(addr) {
		d.failCount = 0
		if _, err := d.Mgr.Reconcile(false, wantND, ""); err != nil {
			d.logf("watchdog reconcile (normal) error: %v", err)
		}
		return
	}

	if d.isReachable(addr) {
		d.failCount = 0
		if _, err := d.Mgr.Reconcile(true, wantND, addr); err != nil {
			d.logf("watchdog reconcile (proxy) error: %v", err)
		}
		return
	}

	st, up := d.Mgr.ReadState()
	if up && st.SystemProxy {
		d.failCount++
		d.logf("watchdog probe failed (%d/%d) for %s", d.failCount, FailThreshold, addr)
		if d.failCount >= FailThreshold {
			d.failCount = 0
			d.logf("proxy unreachable; tearing down proxy tunnel")
			if _, err := d.Mgr.Reconcile(false, wantND, ""); err != nil {
				d.logf("watchdog teardown error: %v", err)
			}
		}
	} else {
		d.failCount = 0
		if _, err := d.Mgr.Reconcile(false, wantND, ""); err != nil {
			d.logf("watchdog reconcile (waiting) error: %v", err)
		}
	}
}

func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, d.Status(true))
	})
	mux.HandleFunc("GET /logs", func(w http.ResponseWriter, r *http.Request) {
		name := r.URL.Query().Get("name")
		var path string
		switch name {
		case "", "service":
			name = "service"
			path = filepath.Join(d.Mgr.StateDir, "service.log")
		case "sing-box":
			path = d.Mgr.LogPath()
		case "nodpi":
			path = d.Mgr.NoDPILogPath()
		case "tor":
			path = d.Tor.LogPath()
		default:
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown log name"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{
			"name": name,
			"text": readTail(path, 80),
		})
	})
	mux.HandleFunc("POST /addr", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Addr string `json:"addr"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.SetAddr(req.Addr))
	})
	mux.HandleFunc("POST /system", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.SetSystem(req.Mode))
	})
	mux.HandleFunc("POST /nodpi", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.SetNoDPI(req.Mode))
	})
	mux.HandleFunc("POST /tor/exit", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Mode string `json:"mode"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.SetTorExit(req.Mode))
	})
	mux.HandleFunc("POST /tor/stop", func(w http.ResponseWriter, r *http.Request) {
		writeAction(w, d.TorStop())
	})
	mux.HandleFunc("POST /tor/newip", func(w http.ResponseWriter, r *http.Request) {
		writeAction(w, d.TorNewIP())
	})
	mux.HandleFunc("POST /tor/rotate", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Seconds int `json:"seconds"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.TorRotate(req.Seconds))
	})
	mux.HandleFunc("POST /tor/setup", func(w http.ResponseWriter, r *http.Request) {
		writeAction(w, d.TorSetup())
	})
	mux.HandleFunc("POST /defaults/save", func(w http.ResponseWriter, r *http.Request) {
		writeAction(w, d.DefaultsSave())
	})
	mux.HandleFunc("POST /defaults/apply", func(w http.ResponseWriter, r *http.Request) {
		writeAction(w, d.DefaultsApply())
	})
	mux.HandleFunc("POST /defaults/set", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, ActionResponse{Error: "invalid request body"})
			return
		}
		writeAction(w, d.DefaultsSet(req.Key, req.Value))
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAction(w http.ResponseWriter, res ActionResponse) {
	code := http.StatusOK
	if !res.OK {
		code = http.StatusBadRequest
	}
	writeJSON(w, code, res)
}

func readTail(path string, maxLines int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}

func (d *Daemon) Run(ctx context.Context) error {
	if d.Logger == nil {
		if err := os.MkdirAll(d.Mgr.StateDir, 0o755); err == nil {
			if f, err := os.OpenFile(filepath.Join(d.Mgr.StateDir, "service.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				defer f.Close()
				d.Logger = log.New(f, "", log.LstdFlags)
			}
		}
	}

	ln, err := net.Listen("tcp", d.ControlAddr)
	if err != nil {
		return fmt.Errorf("control server listen failed on %s: %w", d.ControlAddr, err)
	}
	srv := &http.Server{Handler: d.Handler()}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	d.logf("service started; control API on %s", d.ControlAddr)
	res := d.DefaultsApply()
	if !res.OK {
		d.logf("boot defaults error: %s", res.Error)
	} else if res.Warning != "" {
		d.logf("boot defaults warning: %s", res.Warning)
	} else {
		d.logf("boot defaults: %s", res.Message)
	}

	ticker := time.NewTicker(WatchdogInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			d.logf("service stopping")
			shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = srv.Shutdown(shutCtx)
			cancel()
			d.mu.Lock()
			d.stopRotateLocked()
			_ = d.Mgr.Down()
			_ = d.Mgr.NoDPIDown()
			_ = d.Tor.Stop()
			d.mu.Unlock()
			return nil
		case err := <-errCh:
			return err
		case <-ticker.C:
			d.ReconcileOnce()
		}
	}
}
