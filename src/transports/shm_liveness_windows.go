//go:build windows

package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Checks Windows process liveness for shared-memory dead-peer detection.
//
// DATA FLOW:
// 1. Input: Remote peer OS process ID (uint64) stored in the SHM header.
// 2. Logic: Queries kernel process exit code via OpenProcess + GetExitCodeProcess.
// 3. Output: True if process status is STILL_ACTIVE (or pid == 0 / access denied).
//
// KEY PARAMETERS:
// - pid: OS process identifier of the connected SHM peer.
// =============================================================================

import (
	"errors"
	"syscall"
)

const processStillActive uint32 = 259

// -----------------------------------------------------------------------------

func isProcessAlive(pid uint64) bool {
	if pid == 0 {
		return true
	}
	handle, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			return true
		}
		return false
	}
	defer func() { _ = syscall.CloseHandle(handle) }()

	var exitCode uint32
	if err := syscall.GetExitCodeProcess(handle, &exitCode); err != nil {
		return false
	}
	return exitCode == processStillActive
}
