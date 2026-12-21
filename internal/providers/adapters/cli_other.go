//go:build !darwin

package adapters

// No other CLI executable or installation layout is approved.
func verifyCLI(string) error { return ErrUnavailable }
