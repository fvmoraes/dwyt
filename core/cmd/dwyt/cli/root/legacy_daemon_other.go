//go:build !linux

package root

// Without reliable home and process identity, leave untracked processes alone.
func stopLegacyDaemon() {}
