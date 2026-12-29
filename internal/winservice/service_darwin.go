//go:build darwin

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
	ServiceLabel = "com.sups.networkcontroller"
	plistPath    = "/Library/LaunchDaemons/com.sups.networkcontroller.plist"
)

func Run(runFn func(ctx context.Context) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return runFn(ctx)
}

func Install(exePath string) error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("installing the launchd daemon requires root (use sudo)")
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Label</key>
    <string>%s</string>
    <key>ProgramArguments</key>
    <array>
        <string>%s</string>
        <string>_service</string>
    </array>
    <key>RunAtLoad</key>
    <true/>
    <key>KeepAlive</key>
    <true/>
    <key>StandardOutPath</key>
    <string>/Library/Application Support/SupsNetworkController/launchd.out.log</string>
    <key>StandardErrorPath</key>
    <string>/Library/Application Support/SupsNetworkController/launchd.err.log</string>
</dict>
</plist>
`, ServiceLabel, exePath)

	_ = os.MkdirAll("/Library/Application Support/SupsNetworkController", 0o755)
	if err := os.WriteFile(plistPath, []byte(plist), 0o644); err != nil {
		return fmt.Errorf("failed to write %s: %w", plistPath, err)
	}
	_ = exec.Command("launchctl", "bootout", "system", plistPath).Run()
	if out, err := exec.Command("launchctl", "bootstrap", "system", plistPath).CombinedOutput(); err != nil {
		return fmt.Errorf("launchctl bootstrap failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Uninstall() error {
	if os.Geteuid() != 0 {
		return fmt.Errorf("uninstalling the launchd daemon requires root (use sudo)")
	}
	_ = exec.Command("launchctl", "bootout", "system", plistPath).Run()
	_ = os.Remove(plistPath)
	return nil
}

func Start() error {
	out, err := exec.Command("launchctl", "kickstart", "-k", "system/"+ServiceLabel).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl kickstart failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Stop() error {
	out, err := exec.Command("launchctl", "bootout", "system", plistPath).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl bootout failed: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

func Query() (string, error) {
	if _, err := os.Stat(plistPath); err != nil {
		return "not-installed", nil
	}
	if err := exec.Command("launchctl", "print", "system/"+ServiceLabel).Run(); err == nil {
		return "running", nil
	}
	return "stopped", nil
}
