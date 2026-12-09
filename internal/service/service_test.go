package service

import "testing"

func TestNameMatchesTheOriginalService(t *testing.T) {
	if Name != "FreeSSHDService" {
		t.Errorf("Name = %q, want FreeSSHDService (same as the original)", Name)
	}
}
