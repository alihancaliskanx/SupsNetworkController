//go:build !windows

package tray

import "errors"

func Run() error {
	return errors.New("system tray is only supported on Windows")
}
