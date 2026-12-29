package config

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	KeyProxyAddr      = "PROXY_ADDR"
	KeySystem         = "SYSTEM"
	KeyNoDPI          = "NODPI"
	KeyTorExit        = "TOR_EXIT"
	KeyRotate         = "ROTATE"
	KeyDefaultSystem  = "DEFAULT_SYSTEM"
	KeyDefaultNoDPI   = "DEFAULT_NODPI"
	KeyDefaultTorExit = "DEFAULT_TOR_EXIT"
	KeyDefaultRotate  = "DEFAULT_ROTATE"
)

type Store struct {
	Path string
}

func programDataDir() string {
	if pd := os.Getenv("ProgramData"); pd != "" {
		return filepath.Join(pd, "SupsNetworkController")
	}
	return `C:\ProgramData\SupsNetworkController`
}

func DefaultPath() (string, error) {
	if p := os.Getenv("SNC_CONFIG"); p != "" {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(programDataDir(), "config"), nil
	}
	if runtime.GOOS == "linux" {
		if os.Geteuid() == 0 {
			return "/etc/SupsNetworkController/config", nil
		}
		if _, err := os.Stat("/etc/SupsNetworkController/config"); err == nil {
			return "/etc/SupsNetworkController/config", nil
		}
	}
	if runtime.GOOS == "darwin" {
		const macDir = "/Library/Application Support/SupsNetworkController"
		if os.Geteuid() == 0 {
			return filepath.Join(macDir, "config"), nil
		}
		if _, err := os.Stat(filepath.Join(macDir, "config")); err == nil {
			return filepath.Join(macDir, "config"), nil
		}
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "SupsNetworkController", "config"), nil
}

func StateDir() (string, error) {
	if p := os.Getenv("SNC_STATE_DIR"); p != "" {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		return programDataDir(), nil
	}
	if runtime.GOOS == "linux" {
		if os.Geteuid() == 0 {
			return "/var/lib/SupsNetworkController", nil
		}
		if _, err := os.Stat("/var/lib/SupsNetworkController"); err == nil {
			return "/var/lib/SupsNetworkController", nil
		}
	}
	if runtime.GOOS == "darwin" {
		const macDir = "/Library/Application Support/SupsNetworkController"
		if os.Geteuid() == 0 {
			return macDir, nil
		}
		if _, err := os.Stat(macDir); err == nil {
			return macDir, nil
		}
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "SupsNetworkController"), nil
}

func OpenDefault() (*Store, error) {
	p, err := DefaultPath()
	if err != nil {
		return nil, err
	}
	return &Store{Path: p}, nil
}

func (s *Store) Get(key string) string {
	f, err := os.Open(s.Path)
	if err != nil {
		return ""
	}
	defer f.Close()

	prefix := key + "="
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

func (s *Store) Set(key, val string) error {
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o755); err != nil {
		return err
	}

	var lines []string
	found := false
	prefix := key + "="

	if f, err := os.Open(s.Path); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			if strings.HasPrefix(line, prefix) {
				lines = append(lines, prefix+val)
				found = true
			} else {
				lines = append(lines, line)
			}
		}
		f.Close()
	}
	if !found {
		lines = append(lines, prefix+val)
	}

	tmp := s.Path + ".tmp"
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.Path)
}

func (s *Store) DefaultsSaved() bool {
	return s.Get(KeyDefaultSystem) != "" || s.Get(KeyDefaultNoDPI) != "" ||
		s.Get(KeyDefaultTorExit) != "" || s.Get(KeyDefaultRotate) != ""
}

func (s *Store) DefaultSystem() string {
	if s.Get(KeyDefaultSystem) == "proxy" {
		return "proxy"
	}
	return "normal"
}

func (s *Store) DefaultNoDPI() string {
	if s.Get(KeyDefaultNoDPI) == "on" {
		return "on"
	}
	return "off"
}

func (s *Store) DefaultTorExit() string {
	if s.Get(KeyDefaultTorExit) == "proxy" {
		return "proxy"
	}
	return "direct"
}

func (s *Store) DefaultRotate() int {
	v, err := strconv.Atoi(s.Get(KeyDefaultRotate))
	if err != nil || v < 10 {
		return 0
	}
	return v
}

func ParseAddr(addr string) (host string, port int, err error) {
	h, pStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, fmt.Errorf("not a host:port address: %s", addr)
	}
	if h == "" {
		return "", 0, fmt.Errorf("missing host in address: %s", addr)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil || p < 1 || p > 65535 {
		return "", 0, fmt.Errorf("invalid port in address: %s", addr)
	}
	if ip := net.ParseIP(h); ip != nil {
		if ip.To4() == nil {
			return "", 0, fmt.Errorf("only IPv4 or hostname supported: %s", addr)
		}
		return h, p, nil
	}
	if !validHostname(h) {
		return "", 0, fmt.Errorf("invalid host in address: %s", addr)
	}
	return h, p, nil
}

func ValidAddr(addr string) bool {
	_, _, err := ParseAddr(addr)
	return err == nil
}

func validHostname(h string) bool {
	if len(h) == 0 || len(h) > 253 {
		return false
	}
	// Reject all-numeric strings that failed net.ParseIP (e.g. 999.1.1.1).
	allNumDot := true
	for _, r := range h {
		if (r < '0' || r > '9') && r != '.' {
			allNumDot = false
			break
		}
	}
	if allNumDot {
		return false
	}
	for _, label := range strings.Split(h, ".") {
		if len(label) == 0 || len(label) > 63 {
			return false
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
				return false
			}
		}
	}
	return true
}
