//go:build !windows

package tray

import "errors"

func Run(bool) error {
	return errors.New("system tray is only supported on Windows")
}

func RunPanel() error {
	return errors.New("native panel is only supported on Windows")
}
