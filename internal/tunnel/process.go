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
	"github.com/sups/SupsNetworkController/internal/probe"
)

type State struct {
	PID    int    `json:"pid"`
	Addr   string `json:"addr"`
	Scheme string `json:"scheme"`
	UDP    bool   `json:"udp"`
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
	bin := findSingBox()
	return &Manager{
		StateDir:   dir,
		SingBoxBin: bin,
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

func (m *Manager) statePath() string  { return filepath.Join(m.StateDir, "tunnel-state.json") }
func (m *Manager) configPath() string { return filepath.Join(m.StateDir, "sing-box.json") }
func (m *Manager) LogPath() string    { return filepath.Join(m.StateDir, "sing-box.log") }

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

func (m *Manager) Up(addr string) (*State, error) {
	host, port, err := config.ParseAddr(addr)
	if err != nil {
		return nil, err
	}
	if m.SingBoxBin == "" {
		return nil, errors.New("sing-box binary not found next to SupsNetworkController or on PATH")
	}
	if runtime.GOOS == "windows" && !m.WintunPresent() {
		return nil, fmt.Errorf("wintun.dll not found next to %s", m.SingBoxBin)
	}
	ip, err := ResolveIPv4(host)
	if err != nil {
		return nil, err
	}

	withUDP := probe.SOCKS5UDPSupported(addr, probe.DefaultTimeout)
	scheme := "http"
	if withUDP {
		scheme = "socks5"
	}

	if cur, up := m.ReadState(); up && cur.Addr == addr && cur.Scheme == scheme && cur.UDP == withUDP {
		return cur, nil
	}
	if err := m.Down(); err != nil {
		return nil, err
	}

	if err := os.MkdirAll(m.StateDir, 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(m.LogPath())

	rawCfg, err := BuildSingBoxConfig(ConfigOptions{
		ProxyIP:   ip,
		ProxyPort: port,
		SOCKS5UDP: withUDP,
		LogPath:   m.LogPath(),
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

	cmd := exec.Command(m.SingBoxBin, "run", "-c", m.configPath())
	cmd.Dir = filepath.Dir(m.SingBoxBin)
	configureDetached(cmd)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("failed to start sing-box: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	// Confirm the process stays up long enough to initialize WinTun and routes.
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if !processAlive(pid) {
			return nil, fmt.Errorf("sing-box exited immediately:\n%s", tailFile(m.LogPath(), 15))
		}
		time.Sleep(150 * time.Millisecond)
	}

	st := &State{
		PID:    pid,
		Addr:   addr,
		Scheme: scheme,
		UDP:    withUDP,
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	if err := os.WriteFile(m.statePath(), data, 0o600); err != nil {
		_ = terminateProcess(pid)
		return nil, err
	}
	return st, nil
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
