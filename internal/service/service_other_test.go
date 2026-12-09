//go:build !windows

package service

import (
	"errors"
	"testing"

	"github.com/phymach/freesshd/internal/platform"
)

func TestEveryOperationIsUnsupported(t *testing.T) {
	ops := map[string]func() error{
		"Run":            func() error { return Run("x.ini") },
		"Install":        func() error { return Install("x.ini", false) },
		"Install (auto)": func() error { return Install("x.ini", true) },
		"Uninstall":      Uninstall,
		"Start":          Start,
		"Stop":           Stop,
	}
	for name, op := range ops {
		if err := op(); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s returned %v, want ErrUnsupported", name, err)
		}
	}
	if !errors.Is(ErrUnsupported, platform.ErrUnsupported) {
		t.Error("ErrUnsupported must be platform.ErrUnsupported so callers can test for either")
	}
}

func TestIsServiceIsFalse(t *testing.T) {
	ok, err := IsService()
	if ok || err != nil {
		t.Errorf("IsService = %v, %v; want false, nil", ok, err)
	}
}
