//go:build windows

package app

// processAlive: Chrome's lock on Windows is a plain file, handled by
// profileLocked without a pid; assume alive.
func processAlive(int) bool { return true }
