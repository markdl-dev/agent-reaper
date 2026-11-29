//go:build !darwin

package execute

import "testing"

func TestWatcherUnsupported(t *testing.T) {
	if w, err := NewWatcher(); w != nil || err != ErrUnsupported {
		t.Fatalf("w=%v err=%v", w, err)
	}
}
