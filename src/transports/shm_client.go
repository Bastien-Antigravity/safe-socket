package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements client initialization and memory-mapping for shared memory (SHM) connections.
//
// DATA FLOW:
// 1. Input: Filesystem path to memory-mapped backing file and connection timeout.
// 2. Logic: Opens or creates file, truncates to required ring buffer size, and creates mmap.
// 3. Output: Initialized ShmSocket acting as client (Channel 0=write, Channel 1=read).
//
// KEY PARAMETERS:
// - ConnectShm: Opens backing file and maps shared memory for client IPC.
// =============================================================================

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"

	"github.com/edsrzf/mmap-go"
)

// -----------------------------------------------------------------------------

// ConnectShm opens the SHM backing file with default 0600 permissions and attaches exclusively.
func ConnectShm(path string, timeout time.Duration) (interfaces.TransportConnection, error) {
	return ConnectShmWithPerm(path, timeout, DefaultShmFileMode)
}

// -----------------------------------------------------------------------------

// ConnectShmWithPerm opens an existing server-initialized SHM backing file, verifies a live
// SHM server is listening, claims exclusive client ownership via atomic CAS (rejecting
// concurrent active clients with ErrShmBusy while safely reclaiming crashed zombie PIDs),
// increments SessionGen, and resets the ring cursors.
func ConnectShmWithPerm(path string, timeout time.Duration, perm os.FileMode) (interfaces.TransportConnection, error) {
	_ = perm

	file, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrShmServerUnavailable, err)
		}
		return nil, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	if info.Size() < int64(TotalSize) {
		_ = file.Close()
		return nil, ErrShmServerUnavailable
	}

	// Map the file
	m, err := mmap.Map(file, mmap.RDWR, 0)
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	t := NewShmTransport(file, m, "client", timeout)

	// Server-first contract: require a live, initialized SHM server before claiming client slot.
	srvStatus := atomic.LoadUint64(t.ServerStatus)
	srvPID := uint64(0)
	if t.PeerPID != nil {
		srvPID = atomic.LoadUint64(t.PeerPID)
	}
	if srvStatus == StatusIdle || srvPID == 0 || !isProcessAlive(srvPID) {
		_ = m.Unmap()
		_ = file.Close()
		return nil, ErrShmServerUnavailable
	}

	// Exclusive atomic claim: reject concurrent live clients; reclaim stale zombie PIDs safely.
	curStatus := atomic.LoadUint64(t.ClientStatus)
	if curStatus == StatusConnected || curStatus == StatusConnecting {
		existingPID := uint64(0)
		if t.MyPID != nil {
			existingPID = atomic.LoadUint64(t.MyPID)
		}
		if existingPID != 0 && isProcessAlive(existingPID) {
			_ = m.Unmap()
			_ = file.Close()
			return nil, ErrShmBusy
		}
	}

	if !atomic.CompareAndSwapUint64(t.ClientStatus, curStatus, StatusConnecting) {
		_ = m.Unmap()
		_ = file.Close()
		return nil, ErrShmBusy
	}

	// Exclusive owner of StatusConnecting: bump generation and reset ring offsets before advertising Connected.
	if t.MyPID != nil {
		atomic.StoreUint64(t.MyPID, uint64(os.Getpid()))
	}
	gen := atomic.AddUint64(t.SessionGen, 1)
	t.expectedGen = gen

	atomic.StoreUint64(t.ProduceHead, 0)
	atomic.StoreUint64(t.ProduceTail, 0)
	atomic.StoreUint64(t.ConsumeHead, 0)
	atomic.StoreUint64(t.ConsumeTail, 0)
	atomic.StoreUint64(t.MyActivity, uint64(time.Now().UnixNano()))

	// Signal presence to listener
	atomic.StoreUint64(t.ClientStatus, StatusConnected)

	return t, nil
}
