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
	"os"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"

	"github.com/edsrzf/mmap-go"
)

// -----------------------------------------------------------------------------

// ConnectShm opens the file and memory maps it.
// If the file is smaller than TotalSize, it is grown.
func ConnectShm(path string, timeout time.Duration) (interfaces.TransportConnection, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0666)
	if err != nil {
		return nil, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	// Grow file if needed
	if info.Size() < int64(TotalSize) {
		if err := file.Truncate(int64(TotalSize)); err != nil {
			_ = file.Close()
			return nil, err
		}
	}

	// Map the file
	m, err := mmap.Map(file, mmap.RDWR, 0)
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	t := NewShmTransport(file, m, "client", timeout)

	// Reset ring offsets before advertising presence so reconnects start with clean rings
	atomic.StoreUint64(t.ProduceHead, 0)
	atomic.StoreUint64(t.ProduceTail, 0)
	atomic.StoreUint64(t.ConsumeHead, 0)
	atomic.StoreUint64(t.ConsumeTail, 0)
	atomic.StoreUint64(t.MyActivity, uint64(time.Now().UnixNano()))
	if t.MyPID != nil {
		atomic.StoreUint64(t.MyPID, uint64(os.Getpid()))
	}

	// Signal presence to listener
	atomic.StoreUint64(t.ClientStatus, StatusConnected)

	return t, nil
}
