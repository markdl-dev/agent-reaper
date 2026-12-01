//go:build !darwin

package proc

import (
	"context"
	"fmt"
	"time"
)

// TrustedHelper reports no fixed helper paths on platforms whose collector
// runs no external helpers.
func TrustedHelper(string) (string, bool) { return "", false }

// RunTrustedHelper is unavailable on platforms without trusted helpers; the
// Linux collectors read /proc instead.
func RunTrustedHelper(_ context.Context, name string, _ time.Duration, _ int, _ ...string) ([]byte, error) {
	return nil, fmt.Errorf("helper %q is not available on this platform", name)
}
