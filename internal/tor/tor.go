package tor

import (
	"bufio"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sups/SupsNetworkController/internal/config"
)

const (
	DefaultSocksAddr   = "127.0.0.1:9050"
	DefaultControlAddr = "127.0.0.1:9051"
	RotateMinSeconds   = 10
)

type State struct {
	PID       int    `json:"pid"`
	Exit      string `json:"exit"`
	ProxyAddr string `json:"proxy_addr,omitempty"`
}

type Manager struct {
	StateDir    string
	TorBin      string
	SocksAddr   string
	ControlAddr string
}

func NewManager(stateDir string) *Manager {
	return &Manager{
		StateDir:    stateDir,
		TorBin:      findTorBin(),
		SocksAddr:   DefaultSocksAddr,
		ControlAddr: DefaultControlAddr,
	}
}

func findTorBin() string {
	name := "tor"
	if runtime.GOOS == "windows" {
		name = "tor.exe"
	}
	if exe, err := os.Executable(); err == nil {
		for _, sub := range []string{name, filepath.Join("tor", name)} {
			cand := filepath.Join(filepath.Dir(exe), sub)
			if info, err := os.Stat(cand); err == nil && !info.IsDir() {
				return cand
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, c := range []string{
			`C:\Tor\tor.exe`,
			filepath.Join(os.Getenv("ProgramFiles"), "Tor", "tor.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Tor", "tor.exe"),
		} {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				return c
			}
		}
	}
	return ""
}

func (m *Manager) TorrcPath() string  { return filepath.Join(m.StateDir, "torrc") }
func (m *Manager) CookiePath() string { return filepath.Join(m.StateDir, "tor_control_auth_cookie") }
func (m *Manager) DataDir() string    { return filepath.Join(m.StateDir, "tor-data") }
func (m *Manager) LogPath() string    { return filepath.Join(m.StateDir, "tor.log") }
func (m *Manager) statePath() string  { return filepath.Join(m.StateDir, "tor-state.json") }

func (m *Manager) cookieCandidates() []string {
	list := []string{m.CookiePath()}
	if runtime.GOOS != "windows" {
		list = append(list, "/var/lib/tor/control_auth_cookie", "/run/tor/control.authcookie")
	}
	return list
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
	if st.PID <= 0 || !torProcessAlive(st.PID) {
		return nil, false
	}
	return &st, true
}

func (m *Manager) Running() bool {
	if _, ok := m.ReadState(); ok {
		return true
	}
	c, err := net.DialTimeout("tcp", m.SocksAddr, 300*time.Millisecond)
	if err == nil {
		_ = c.Close()
		return true
	}
	return false
}

func (m *Manager) ExitState() string {
	if st, ok := m.ReadState(); ok && st.Exit != "" {
		return st.Exit
	}
	b, err := os.ReadFile(m.TorrcPath())
	if err != nil {
		if runtime.GOOS != "windows" {
			b, err = os.ReadFile("/etc/tor/torrc")
		}
		if err != nil {
			return "direct"
		}
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "HTTPSProxy ") {
			return "proxy"
		}
	}
	return "direct"
}

func (m *Manager) WriteTorrc(exitMode, proxyAddr string) error {
	if exitMode != "direct" && exitMode != "proxy" {
		return fmt.Errorf("tor exit takes direct or proxy")
	}
	if exitMode == "proxy" && !config.ValidAddr(proxyAddr) {
		return fmt.Errorf("not a host:port address: %s", proxyAddr)
	}
	if err := os.MkdirAll(m.DataDir(), 0o700); err != nil {
		return err
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "SocksPort %s NoIsolateSOCKSAuth\n", m.SocksAddr)
	fmt.Fprintf(&sb, "ControlPort %s\n", m.ControlAddr)
	sb.WriteString("CookieAuthentication 1\n")
	fmt.Fprintf(&sb, "CookieAuthFile %s\n", m.CookiePath())
	fmt.Fprintf(&sb, "DataDirectory %s\n", m.DataDir())
	fmt.Fprintf(&sb, "Log notice file %s\n", m.LogPath())
	if exitMode == "proxy" {
		fmt.Fprintf(&sb, "HTTPSProxy %s\n", proxyAddr)
	}
	return os.WriteFile(m.TorrcPath(), []byte(sb.String()), 0o600)
}

func (m *Manager) Start(exitMode, proxyAddr string) error {
	if m.TorBin == "" {
		return errors.New("tor binary not found (install Tor Expert Bundle / tor package)")
	}
	if st, ok := m.ReadState(); ok && st.Exit == exitMode && (exitMode == "direct" || st.ProxyAddr == proxyAddr) {
		return nil
	}
	if err := m.Stop(); err != nil {
		return err
	}
	if err := m.WriteTorrc(exitMode, proxyAddr); err != nil {
		return err
	}
	_ = os.Remove(m.LogPath())

	cmd := exec.Command(m.TorBin, "-f", m.TorrcPath())
	configureTorDetached(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start tor: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if !torProcessAlive(pid) {
			return fmt.Errorf("tor exited immediately; check %s", m.LogPath())
		}
		if c, err := net.DialTimeout("tcp", m.ControlAddr, 200*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	st := State{PID: pid, Exit: exitMode}
	if exitMode == "proxy" {
		st.ProxyAddr = proxyAddr
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	return os.WriteFile(m.statePath(), b, 0o600)
}

func (m *Manager) Stop() error {
	data, err := os.ReadFile(m.statePath())
	if err == nil {
		var st State
		if json.Unmarshal(data, &st) == nil && st.PID > 0 && torProcessAlive(st.PID) {
			_ = terminateTorProcess(st.PID)
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && torProcessAlive(st.PID) {
				time.Sleep(100 * time.Millisecond)
			}
		}
	}
	_ = os.Remove(m.statePath())
	return nil
}

// ControlCommand authenticates via Tor cookie and sends one ControlPort command.
func (m *Manager) ControlCommand(command string) (string, error) {
	var cookie []byte
	var err error
	for _, p := range m.cookieCandidates() {
		cookie, err = os.ReadFile(p)
		if err == nil && len(cookie) > 0 {
			break
		}
	}
	if len(cookie) == 0 {
		return "", fmt.Errorf("cannot read Tor control cookie (run setup or start tor)")
	}

	c, err := net.DialTimeout("tcp", m.ControlAddr, 3*time.Second)
	if err != nil {
		return "", fmt.Errorf("tor control port %s unreachable: %w", m.ControlAddr, err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))

	req := fmt.Sprintf("AUTHENTICATE %s\r\n%s\r\nQUIT\r\n", hex.EncodeToString(cookie), command)
	if _, err := c.Write([]byte(req)); err != nil {
		return "", err
	}
	raw, err := io.ReadAll(c)
	if err != nil && len(raw) == 0 {
		return "", err
	}
	reply := strings.ReplaceAll(string(raw), "\r", "")
	okCount := 0
	for _, line := range strings.Split(reply, "\n") {
		if strings.HasPrefix(line, "250 ") || strings.HasPrefix(line, "250-") {
			okCount++
		}
	}
	if okCount < 2 {
		first := strings.SplitN(strings.TrimSpace(reply), "\n", 2)[0]
		return reply, fmt.Errorf("tor refused command: %s", first)
	}
	return reply, nil
}

func (m *Manager) ControlOK() bool {
	_, err := m.ControlCommand("GETINFO version")
	return err == nil
}

func (m *Manager) NewIP() error {
	_, err := m.ControlCommand("SIGNAL NEWNYM")
	return err
}

func (m *Manager) QueryExitIP() (string, error) {
	client := &http.Client{
		Timeout: 8 * time.Second,
		Transport: &http.Transport{
			Dial: func(network, addr string) (net.Conn, error) {
				return dialSOCKS5(m.SocksAddr, addr, 6*time.Second)
			},
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
	}
	for _, endpoint := range []string{"https://api.ipify.org", "https://icanhazip.com"} {
		resp, err := client.Get(endpoint)
		if err != nil {
			continue
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 128))
		_ = resp.Body.Close()
		ip := strings.TrimSpace(string(body))
		if net.ParseIP(ip) != nil {
			return ip, nil
		}
	}
	return "", errors.New("could not determine Tor exit IP")
}

func dialSOCKS5(proxyAddr, target string, timeout time.Duration) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return nil, err
	}
	var port int
	if _, err := fmt.Sscanf(portStr, "%d", &port); err != nil {
		return nil, err
	}
	c, err := net.DialTimeout("tcp", proxyAddr, timeout)
	if err != nil {
		return nil, err
	}
	_ = c.SetDeadline(time.Now().Add(timeout))

	if _, err := c.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		c.Close()
		return nil, err
	}
	g := make([]byte, 2)
	if _, err := io.ReadFull(c, g); err != nil || g[0] != 0x05 || g[1] != 0x00 {
		c.Close()
		return nil, errors.New("socks5 greeting failed")
	}

	req := append([]byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}, []byte(host)...)
	req = append(req, byte(port>>8), byte(port))
	if _, err := c.Write(req); err != nil {
		c.Close()
		return nil, err
	}
	br := bufio.NewReader(c)
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(br, hdr); err != nil || hdr[0] != 0x05 || hdr[1] != 0x00 {
		c.Close()
		return nil, errors.New("socks5 connect failed")
	}
	switch hdr[3] {
	case 0x01:
		_, err = io.ReadFull(br, make([]byte, 6))
	case 0x03:
		lb, e := br.ReadByte()
		if e != nil {
			err = e
		} else {
			_, err = io.ReadFull(br, make([]byte, int(lb)+2))
		}
	case 0x04:
		_, err = io.ReadFull(br, make([]byte, 18))
	}
	if err != nil {
		c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

func LaunchBrowser(socksAddr, controlAddr, cookiePath string) error {
	_, socksPort, _ := net.SplitHostPort(socksAddr)
	_, ctlPort, _ := net.SplitHostPort(controlAddr)
	env := append(os.Environ(),
		"TOR_SKIP_LAUNCH=1",
		"TOR_SOCKS_PORT="+socksPort,
		"TOR_CONTROL_PORT="+ctlPort,
		"TOR_CONTROL_COOKIE_AUTH_FILE="+cookiePath,
	)

	var bin string
	if runtime.GOOS == "windows" {
		home, _ := os.UserHomeDir()
		for _, c := range []string{
			filepath.Join(home, "Desktop", "Tor Browser", "Browser", "firefox.exe"),
			filepath.Join(home, "Tor Browser", "Browser", "firefox.exe"),
			`C:\Tor Browser\Browser\firefox.exe`,
		} {
			if info, err := os.Stat(c); err == nil && !info.IsDir() {
				bin = c
				break
			}
		}
	} else if runtime.GOOS == "darwin" {
		if info, err := os.Stat("/Applications/Tor Browser.app/Contents/MacOS/firefox"); err == nil && !info.IsDir() {
			bin = "/Applications/Tor Browser.app/Contents/MacOS/firefox"
		}
	} else {
		if p, err := exec.LookPath("torbrowser-launcher"); err == nil {
			bin = p
		}
	}
	if bin == "" {
		return errors.New("Tor Browser not found")
	}
	cmd := exec.Command(bin)
	cmd.Env = env
	return cmd.Start()
}
