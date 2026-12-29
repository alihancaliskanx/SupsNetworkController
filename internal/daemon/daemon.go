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
	"strings"
	"sync"
	"time"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/probe"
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
	Defaults struct {
		Saved  bool   `json:"saved"`
		System string `json:"system"`
		NoDPI  string `json:"nodpi"`
	} `json:"defaults"`
	Deps struct {
		SingBox string `json:"sing_box"`
		Wintun  bool   `json:"wintun"`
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
	ControlAddr string
	Logger      *log.Logger

	mu        sync.Mutex
	failCount int
	reachable func(string, time.Duration) bool
}

func New(store *config.Store, mgr *tunnel.Manager) *Daemon {
	return &Daemon{
		Store:       store,
		Mgr:         mgr,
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
	reach := d.isReachable(addr)
	st, tunUp := d.Mgr.ReadState()
	ndSt, ndUp := d.Mgr.ReadNoDPIState()

	proxyUp := tunUp && st.SystemProxy
	nodpiActive := tunUp && st.NoDPI && ndUp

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
	out.Defaults.Saved = d.Store.DefaultsSaved()
	out.Defaults.System = d.Store.DefaultSystem()
	out.Defaults.NoDPI = d.Store.DefaultNoDPI()
	out.Deps.SingBox = d.Mgr.SingBoxBin
	out.Deps.Wintun = d.Mgr.WintunPresent()
	return out
}

func (d *Daemon) SetAddr(addr string) ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !config.ValidAddr(addr) {
		return ActionResponse{Error: fmt.Sprintf("not a host:port address: %s", addr)}
	}
	st, up := d.Mgr.ReadState()
	if d.Store.Get(config.KeySystem) == "proxy" && up && st.SystemProxy {
		if !d.isReachable(addr) {
			return ActionResponse{Error: fmt.Sprintf("proxy is not answering at %s; address unchanged", addr)}
		}
		if _, err := d.Mgr.Reconcile(true, d.Store.Get(config.KeyNoDPI) == "on", addr); err != nil {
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
	if err := d.Store.Set(config.KeyDefaultSystem, sys); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	if err := d.Store.Set(config.KeyDefaultNoDPI, nodpi); err != nil {
		return ActionResponse{Error: err.Error()}
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("defaults saved (system=%s, nodpi=%s)", sys, nodpi)}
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
	default:
		return ActionResponse{Error: "defaults set key must be system or nodpi"}
	}
}

func (d *Daemon) DefaultsApply() ActionResponse {
	d.mu.Lock()
	defer d.mu.Unlock()

	sys := d.Store.DefaultSystem()
	nd := d.Store.DefaultNoDPI()

	if sys == "proxy" && !config.ValidAddr(d.Store.Get(config.KeyProxyAddr)) {
		if res := d.setNoDPILocked(nd); !res.OK {
			return res
		}
		return ActionResponse{OK: true, Warning: "default system is proxy, but no proxy address is set"}
	}
	if res := d.setSystemLocked(sys); !res.OK {
		return res
	}
	if res := d.setNoDPILocked(nd); !res.OK {
		return res
	}
	return ActionResponse{OK: true, Message: fmt.Sprintf("defaults applied (system=%s, nodpi=%s)", sys, nd)}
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
		res := d.SetAddr(req.Addr)
		writeAction(w, res)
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
			_ = d.Mgr.Down()
			_ = d.Mgr.NoDPIDown()
			d.mu.Unlock()
			return nil
		case err := <-errCh:
			return err
		case <-ticker.C:
			d.ReconcileOnce()
		}
	}
}
