//go:build darwin

package proc

import (
	"context"
	"path/filepath"
	"testing"
)

// Pass 5: helpers run only from fixed absolute system paths.
func TestHelpersUseTrustedPaths(t *testing.T) {
	for name, p := range trustedHelpers {
		if !filepath.IsAbs(p) {
			t.Errorf("%s: %s is not absolute", name, p)
		}
	}
	t.Setenv("PATH", t.TempDir()) // a PATH without ps/launchctl must not matter
	if _, err := runHelper(context.Background(), "ps", "-axo", "pid="); err != nil {
		t.Errorf("ps via trusted path failed: %v", err)
	}
	if _, err := runHelper(context.Background(), "sh", "-c", "true"); err == nil {
		t.Error("non-allowlisted helper must be refused")
	}
}
