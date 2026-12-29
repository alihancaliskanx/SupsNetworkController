//go:build linux

package winservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
)

const (
	ServiceName = "SupsNetworkController"
	unitPath    = "/etc/systemd/system/SupsNetworkController.service"
)

func Run(runFn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runFn(ctx)
}

func Install(exePath string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("installing the systemd service requires root (use sudo)")
	}
	unit := fmt.Sprintf(`[Unit]
Description=Sups Network Controller (system-wide proxy tunnel and NoDPI)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=%s _service
Restart=on-failure
RestartSec=5

[Install]
WantedBy=multi-user.target
`, exePath)

	if err := os.WriteFile(unitPath, []byte(unit), 0o644); err != nil {
		return fmt.Errorf("failed to write %s: %w", unitPath, err)
	}
	if out, err := exec.Command("systemctl", "daemon-reload").CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl daemon-reload failed: %s", strings.TrimSpace(string(out)))
	}
	if out, err := exec.Command("systemctl", "enable", "--now", ServiceName).CombinedOutput(); err != nil {
		return fmt.Errorf("systemctl enable --now failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Uninstall() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("uninstalling the systemd service requires root (use sudo)")
	}
	_ = exec.Command("systemctl", "disable", "--now", ServiceName).Run()
	_ = os.Remove(unitPath)
	_ = exec.Command("systemctl", "daemon-reload").Run()
	return nil
}

func Start() error {
	out, err := exec.Command("systemctl", "start", ServiceName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl start failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Stop() error {
	out, err := exec.Command("systemctl", "stop", ServiceName).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl stop failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Query() (string, error) {
	if _, err := os.Stat(unitPath); err != nil {
		return "not-installed", nil
	}
	out, _ := exec.Command("systemctl", "is-active", ServiceName).Output()
	st := strings.TrimSpace(string(out))
	if st == "active" {
		return "running", nil
	}
	if st == "" {
		return "stopped", nil
	}
	return st, nil
}
