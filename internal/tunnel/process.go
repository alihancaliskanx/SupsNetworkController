package tunnel

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sups/SupsNetworkController/internal/config"
	"github.com/sups/SupsNetworkController/internal/nodpi"
	"github.com/sups/SupsNetworkController/internal/probe"
)

type State struct {
	PID         int    `json:"pid"`
	SystemProxy bool   `json:"system_proxy"`
	Addr        string `json:"addr,omitempty"`
	Scheme      string `json:"scheme,omitempty"`
	UDP         bool   `json:"udp"`
	NoDPI       bool   `json:"nodpi"`
}

type NoDPIState struct {
	PID      int    `json:"pid"`
	Listen   string `json:"listen"`
	Upstream string `json:"upstream,omitempty"`
}

type Manager struct {
	StateDir   string
	SingBoxBin string
}

func NewManager() (*Manager, error) {
	dir, err := config.StateDir()
	if err != nil {
		return nil, err
	}
	return &Manager{
		StateDir:   dir,
		SingBoxBin: findSingBox(),
	}, nil
}

func findSingBox() string {
	name := "sing-box"
	if runtime.GOOS == "windows" {
		name = "sing-box.exe"
	}
	if exe, err := os.Executable(); err == nil {
		cand := filepath.Join(filepath.Dir(exe), name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

func (m *Manager) statePath() string      { return filepath.Join(m.StateDir, "tunnel-state.json") }
func (m *Manager) nodpiStatePath() string { return filepath.Join(m.StateDir, "nodpi-state.json") }
func (m *Manager) configPath() string     { return filepath.Join(m.StateDir, "sing-box.json") }
func (m *Manager) LogPath() string       { return filepath.Join(m.StateDir, "sing-box.log") }
func (m *Manager) stderrLogPath() string { return filepath.Join(m.StateDir, "sing-box.stderr.log") }
func (m *Manager) NoDPILogPath() string  { return filepath.Join(m.StateDir, "nodpi.log") }

func (m *Manager) WintunPresent() bool {
	if runtime.GOOS != "windows" {
		return true
	}
	dirs := []string{}
	if m.SingBoxBin != "" {
		dirs = append(dirs, filepath.Dir(m.SingBoxBin))
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	for _, d := range dirs {
		if info, err := os.Stat(filepath.Join(d, "wintun.dll")); err == nil && !info.IsDir() {
			return true
		}
	}
	return false
}

func (m *Manager) ReadState() (*State, bool) {
	data, err := os.ReadFile(m.statePath())
	if err != nil {
		return nil, false
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, false
	}
	if st.PID <= 0 || !processAlive(st.PID) {
		return nil, false
	}
	return &st, true
}

func (m *Manager) ReadNoDPIState() (*NoDPIState, bool) {
	data, err := os.ReadFile(m.nodpiStatePath())
	if err != nil {
		return nil, false
	}
	var st NoDPIState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, false
	}
	if st.PID <= 0 || !processAlive(st.PID) {
		return nil, false
	}
	return &st, true
}

// Reconcile brings both the embedded NoDPI relay and sing-box into the exact
// state requested by (wantProxy, wantNoDPI, proxyAddr).
func (m *Manager) Reconcile(wantProxy, wantNoDPI bool, proxyAddr string) (*State, error) {
	if !wantProxy && !wantNoDPI {
		if err := m.Down(); err != nil {
			return nil, err
		}
		if err := m.NoDPIDown(); err != nil {
			return nil, err
		}
		return nil, nil
	}

	if m.SingBoxBin == "" {
		return nil, errors.New("sing-box binary not found next to SupsNetworkController or on PATH")
	}
	if runtime.GOOS == "windows" && !m.WintunPresent() {
		return nil, fmt.Errorf("wintun.dll not found next to %s", m.SingBoxBin)
	}

	var (
		ip      string
		port    int
		scheme  string
		withUDP bool
	)
	if wantProxy {
		host, p, err := config.ParseAddr(proxyAddr)
		if err != nil {
			return nil, err
		}
		ip, err = ResolveIPv4(host)
		if err != nil {
			return nil, err
		}
		port = p
		withUDP = probe.SOCKS5UDPSupported(proxyAddr, probe.DefaultTimeout)
		if withUDP {
			scheme = "socks5"
		} else {
			scheme = "http"
		}
	}

	if wantNoDPI {
		upstream := ""
		if wantProxy {
			upstream = fmt.Sprintf("%s://%s", scheme, proxyAddr)
		}
		if err := m.ensureNoDPIUp(upstream); err != nil {
			return nil, err
		}
	} else {
		if err := m.NoDPIDown(); err != nil {
			return nil, err
		}
	}

	if cur, up := m.ReadState(); up &&
		cur.SystemProxy == wantProxy &&
		cur.NoDPI == wantNoDPI &&
		cur.Addr == proxyAddr &&
		cur.Scheme == scheme &&
		cur.UDP == withUDP {
		return cur, nil
	}

	if err := m.Down(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(m.LogPath())
	_ = os.Remove(m.stderrLogPath())

	selfName := ""
	if exe, err := os.Executable(); err == nil {
		selfName = filepath.Base(exe)
	}

	rawCfg, err := BuildSingBoxConfig(ConfigOptions{
		SystemProxy:     wantProxy,
		ProxyIP:         ip,
		ProxyPort:       port,
		SOCKS5UDP:       withUDP,
		NoDPI:           wantNoDPI,
		NoDPIPort:       DefaultNoDPIPort,
		SelfProcessName: selfName,
		LogPath:         m.LogPath(),
	})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(m.configPath(), rawCfg, 0o600); err != nil {
		return nil, err
	}

	checkCmd := exec.Command(m.SingBoxBin, "check", "-c", m.configPath())
	if out, err := checkCmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("sing-box config check failed: %s", strings.TrimSpace(string(out)))
	}

	errFile, err := os.OpenFile(m.stderrLogPath(), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, fmt.Errorf("failed to open stderr log: %w", err)
	}
	cmd := exec.Command(m.SingBoxBin, "run", "-c", m.configPath())
	cmd.Dir = filepath.Dir(m.SingBoxBin)
	cmd.Stderr = errFile
	cmd.Stdout = errFile
	configureDetached(cmd)
	startErr := cmd.Start()
	_ = errFile.Close()
	if startErr != nil {
		return nil, fmt.Errorf("failed to start sing-box: %w", startErr)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			errOut := tailFile(m.stderrLogPath(), 15)
			if errOut == "(no log output)" || errOut == "" {
				errOut = tailFile(m.LogPath(), 15)
			}
			return nil, fmt.Errorf("sing-box exited immediately:\n%s", errOut)
		}
		time.Sleep(150 * time.Millisecond)
	}

	st := &State{
		PID:         pid,
		SystemProxy: wantProxy,
		Addr:        proxyAddr,
		Scheme:      scheme,
		UDP:         withUDP,
		NoDPI:       wantNoDPI,
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(m.statePath(), data, 0o600); err != nil {
		_ = terminateProcess(pid)
		return nil, err
	}
	return st, nil
}

func (m *Manager) ensureNoDPIUp(upstream string) error {
	listen := nodpi.DefaultListenAddr
	if cur, up := m.ReadNoDPIState(); up && cur.Listen == listen && cur.Upstream == upstream && probe.Reachable(listen, 500*time.Millisecond) {
		return nil
	}
	if err := m.NoDPIDown(); err != nil {
		return err
	}
	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return err
	}
	_ = os.Remove(m.NoDPILogPath())

	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("cannot locate self binary: %w", err)
	}
	args := []string{"_nodpi-relay", "--listen", listen, "--log", m.NoDPILogPath()}
	if upstream != "" {
		args = append(args, "--upstream", upstream)
	}

	cmd := exec.Command(exe, args...)
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start NoDPI relay: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(2500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return fmt.Errorf("NoDPI relay exited immediately:\n%s", tailFile(m.NoDPILogPath(), 15))
		}
		if probe.Reachable(listen, 200*time.Millisecond) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !probe.Reachable(listen, 500*time.Millisecond) {
		_ = terminateProcess(pid)
		return fmt.Errorf("NoDPI relay is not listening on %s:\n%s", listen, tailFile(m.NoDPILogPath(), 15))
	}

	st := &NoDPIState{
		PID:      pid,
		Listen:   listen,
		Upstream: upstream,
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(m.nodpiStatePath(), data, 0o600); err != nil {
		_ = terminateProcess(pid)
		return err
	}
	return nil
}

func (m *Manager) NoDPIDown() error {
	data, err := os.ReadFile(m.nodpiStatePath())
	if err == nil {
		var st NoDPIState
		if json.Unmarshal(data, &st) == nil && st.PID > 0 && processAlive(st.PID) {
			if err := terminateProcess(st.PID); err != nil {
				return fmt.Errorf("failed to stop NoDPI relay (pid %d): %w", st.PID, err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && processAlive(st.PID) {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	_ = os.Remove(m.nodpiStatePath())
	return nil
}

func (m *Manager) Down() error {
	data, err := os.ReadFile(m.statePath())
	if err == nil {
		var st State
		if json.Unmarshal(data, &st) == nil && st.PID > 0 && processAlive(st.PID) {
			if err := terminateProcess(st.PID); err != nil {
				return fmt.Errorf("failed to stop sing-box (pid %d): %w", st.PID, err)
			}
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && processAlive(st.PID) {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	_ = os.Remove(m.statePath())
	return nil
}

func tailFile(path string, maxLines int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "(no log output)"
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return strings.Join(lines, "\n")
}
