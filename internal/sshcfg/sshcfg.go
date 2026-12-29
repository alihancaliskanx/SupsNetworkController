package sshcfg

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	MarkStart = "# >>> SupsNetworkController github >>>"
	MarkEnd   = "# <<< SupsNetworkController github <<<"
)

func DefaultConfigPath() (string, error) {
	if p := os.Getenv("SNC_SSH_CONFIG"); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

func Present(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimRight(line, "\r") == MarkStart {
			return true
		}
	}
	return false
}

func Remove(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	lines := strings.Split(string(b), "\n")
	var kept []string
	skip := false
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		if line == MarkStart {
			skip = true
			continue
		}
		if line == MarkEnd {
			skip = false
			continue
		}
		if !skip {
			kept = append(kept, line)
		}
	}
	for len(kept) > 0 && kept[len(kept)-1] == "" {
		kept = kept[:len(kept)-1]
	}
	out := ""
	if len(kept) > 0 {
		out = strings.Join(kept, "\n") + "\n"
	}
	return os.WriteFile(path, []byte(out), 0o600)
}

func proxyCommand(addr string) (string, error) {
	host, port, ok := strings.Cut(addr, ":")
	if !ok || host == "" || port == "" {
		return "", fmt.Errorf("invalid proxy address: %s", addr)
	}
	if runtime.GOOS == "windows" {
		if p := findGitConnect(); p != "" {
			return fmt.Sprintf(`"%s" -H %s %%h %%p`, p, addr), nil
		}
		if p, err := exec.LookPath("ncat.exe"); err == nil {
			return fmt.Sprintf(`"%s" --proxy %s --proxy-type http %%h %%p`, p, addr), nil
		}
		if p, err := exec.LookPath("connect.exe"); err == nil {
			return fmt.Sprintf(`"%s" -H %s %%h %%p`, p, addr), nil
		}
		return "", fmt.Errorf("neither Git connect.exe nor ncat.exe found")
	}
	if _, err := exec.LookPath("corkscrew"); err == nil {
		return fmt.Sprintf("corkscrew %s %s %%h %%p", host, port), nil
	}
	if _, err := exec.LookPath("ncat"); err == nil {
		return fmt.Sprintf("ncat --proxy %s --proxy-type http %%h %%p", addr), nil
	}
	return "", fmt.Errorf("neither corkscrew nor ncat found")
}

func findGitConnect() string {
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles"), "Git", "mingw64", "bin", "connect.exe"),
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Git", "mingw64", "bin", "connect.exe"),
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c
		}
	}
	return ""
}

func Apply(path, addr string) error {
	cmd, err := proxyCommand(addr)
	if err != nil {
		return err
	}
	return ApplyWithCommand(path, cmd)
}

func ApplyWithCommand(path, cmd string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := Remove(path); err != nil {
		return err
	}
	existing, _ := os.ReadFile(path)
	var sb strings.Builder
	if len(existing) > 0 {
		sb.Write(existing)
		if !strings.HasSuffix(string(existing), "\n") {
			sb.WriteByte('\n')
		}
		sb.WriteByte('\n')
	}
	sb.WriteString(MarkStart + "\n")
	sb.WriteString("Host github.com\n")
	sb.WriteString("    Hostname ssh.github.com\n")
	sb.WriteString("    Port 443\n")
	sb.WriteString("    User git\n")
	sb.WriteString("    ProxyCommand " + cmd + "\n")
	sb.WriteString(MarkEnd + "\n")
	return os.WriteFile(path, []byte(sb.String()), 0o600)
}
