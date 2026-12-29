package daemon

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/tunnel"
)

func TestDaemonHTTPControlAndDefaults(t *testing.T) {
	dir := t.TempDir()
	store := &config.Store{Path: filepath.Join(dir, "config")}
	mgr := &tunnel.Manager{StateDir: dir}
	d := New(store, mgr)
	d.reachable = func(string, time.Duration) bool { return false }

	ts := httptest.NewServer(d.Handler())
	defer ts.Close()

	c := NewClient(strings.TrimPrefix(ts.URL, "http://"))
	if !c.Ping() {
		t.Fatal("expected ping to succeed")
	}

	res, err := c.Post("/addr", map[string]string{"addr": "192.168.49.1:8000"})
	if err != nil || !res.OK {
		t.Fatalf("addr failed: res=%+v err=%v", res, err)
	}

	res, err = c.Post("/defaults/set", map[string]string{"key": "system", "value": "proxy"})
	if err != nil || !res.OK {
		t.Fatalf("defaults/set system failed: res=%+v err=%v", res, err)
	}
	res, err = c.Post("/defaults/set", map[string]string{"key": "nodpi", "value": "on"})
	if err != nil || !res.OK {
		t.Fatalf("defaults/set nodpi failed: res=%+v err=%v", res, err)
	}

	st, err := c.Status()
	if err != nil {
		t.Fatal(err)
	}
	if !st.ServiceRunning || st.Addr != "192.168.49.1:8000" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if !st.Defaults.Saved || st.Defaults.System != "proxy" || st.Defaults.NoDPI != "on" {
		t.Fatalf("unexpected defaults: %+v", st.Defaults)
	}

	resp, err := c.HTTP.Get(ts.URL + "/logs?name=service")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("expected 200 on /logs?name=service, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	resp, err = c.HTTP.Get(ts.URL + "/logs?name=../etc/passwd")
	if err != nil || resp.StatusCode != 400 {
		t.Fatalf("expected 400 on invalid log name, got resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()
}
