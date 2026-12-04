//go:build !linux

package ephemeral

// Ephemeral mode is Linux only; elsewhere a process cannot be identified, so
// an orphan of a lost supervisor is never signalled.
func bootID() string          { return "" }
func processStart(int) string { return "" }
