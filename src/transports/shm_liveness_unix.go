//go:build !windows

package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Checks POSIX process liveness for shared-memory dead-peer detection.
//
// DATA FLOW:
// 1. Input: Remote peer OS process ID (uint64) stored in the SHM header.
// 2. Logic: Issues non-destructive signal 0 probe via syscall.Kill.
// 3. Output: True if peer is alive (or pid == 0 / EPERM), false on ESRCH.
//
// KEY PARAMETERS:
// - pid: OS process identifier of the connected SHM peer.
// =============================================================================

import (
	"errors"
	"syscall"
)

// -----------------------------------------------------------------------------

func isProcessAlive(pid uint64) bool {
	if pid == 0 {
		return true
	}
	err := syscall.Kill(int(pid), 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true
	}
	return false
}
