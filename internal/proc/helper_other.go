//go:build !darwin

package proc

// TrustedHelper reports no fixed helper paths on platforms whose collector
// runs no external helpers.
func TrustedHelper(string) (string, bool) { return "", false }
