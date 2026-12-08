//go:build !windows

package service

import "github.com/phymach/freesshd/go/internal/platform"

// ErrUnsupported is returned by every operation on non-Windows platforms.
var ErrUnsupported = platform.ErrUnsupported

// IsService reports whether the process runs as a Windows service.
func IsService() (bool, error) { return false, nil }

// Run runs the service control loop.
func Run(configPath string) error { return ErrUnsupported }

// Install registers the service.
func Install(configPath string, auto bool) error { return ErrUnsupported }

// Uninstall removes the service.
func Uninstall() error { return ErrUnsupported }

// Start asks the service manager to start the service.
func Start() error { return ErrUnsupported }

// Stop asks the service manager to stop the service.
func Stop() error { return ErrUnsupported }
