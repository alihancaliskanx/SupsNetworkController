//go:build !windows && !linux && !darwin

package winservice

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("service management is only supported on Windows, Linux, and macOS")

func Run(func(ctx context.Context) error) error { return errUnsupported }
func Install(string) error                       { return errUnsupported }
func Uninstall() error                           { return errUnsupported }
func Start() error                               { return errUnsupported }
func Stop() error                                { return errUnsupported }
func Query() (string, error)                     { return "unsupported", nil }
