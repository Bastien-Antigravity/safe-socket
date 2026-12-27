package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Defines the SPSC shared-memory ring buffer layout constants, cache-line offsets,
// wrapped ring read/write primitives, adaptive spin backoff, peer liveness checks,
// deadline refresh helpers, and ShmAddr net.Addr implementation.
//
// DATA FLOW:
// 1. Input: Ring buffer byte offsets, payload slices, and spin iteration counters.
// 2. Logic: Performs wrapped ring copies, adaptive spin/sleep waits, and PID checks.
// 3. Output: Low-level SHM transport primitives consumed by ShmTransport in shm_connection.go.
//
// KEY PARAMETERS:
// - BufferDataSize: 32MB ring capacity per IPC direction.
// - MetaSize: 1024-byte cache-line-aligned atomic cursor header block.
// =============================================================================

import (
	"errors"
	"os"
	"runtime"
	"sync/atomic"
	"time"
)

// -----------------------------------------------------------------------------

// ErrShmBusy is returned when an SHM session is already exclusively owned by a live peer process.
var ErrShmBusy = errors.New("shared memory session already owned by active peer")

// ErrShmServerUnavailable is returned when ConnectShm cannot attach to an initialized live SHM server.
var ErrShmServerUnavailable = errors.New("shared memory server is not listening")

// DefaultShmFileMode restricts SHM backing files to owner read/write by default.
const DefaultShmFileMode os.FileMode = 0600

// SPSC Ring Buffer Header Layout (128-byte cache-line isolated per atomic cursor):
// [0]   : HeadA          [512] : ServerStatus (+ ServerPID @520)
// [128] : TailA          [640] : ClientStatus (+ ClientPID @648, SessionGen @656)
// [256] : HeadB          [768] : ServerActivity
// [384] : TailB          [896] : ClientActivity
// [1024-...] : Ring Data Buffers (Buffer A then Buffer B)

const (
	// Bidirectional: Two buffers of 32MB each
	BufferDataSize = 32 * 1024 * 1024 // 32 MB per direction
	MetaSize       = 1024             // 8 cache-line padded atomic slots (128B stride)
	TotalSize      = MetaSize + (BufferDataSize * 2)
)

// Metadata Offsets (128-byte aligned to avoid false sharing on Apple Silicon & x86_64)
const (
	// Buffer A (Client -> Server)
	OffsetHeadA = 0
	OffsetTailA = 128
	// Buffer B (Server -> Client)
	OffsetHeadB = 256
	OffsetTailB = 384

	OffsetServerStatus   = 512
	OffsetServerPID      = 520
	OffsetClientStatus   = 640
	OffsetClientPID      = 648
	OffsetSessionGen     = 656
	OffsetServerActivity = 768
	OffsetClientActivity = 896
)

// Status Values
const (
	StatusIdle       = 0
	StatusListening  = 1
	StatusConnected  = 2
	StatusConnecting = 3
)

// -----------------------------------------------------------------------------

// ShmAddr implements net.Addr for Shared Memory.
type ShmAddr struct{}

func (a ShmAddr) Network() string { return "shm" }
func (a ShmAddr) String() string  { return "memory" }

// -----------------------------------------------------------------------------

func shmSpinWait(spin *int) {
	*spin++
	switch {
	case *spin <= 32:
		runtime.Gosched()
	case *spin <= 96:
		time.Sleep(5 * time.Microsecond)
	case *spin <= 256:
		time.Sleep(50 * time.Microsecond)
	case *spin <= 512:
		time.Sleep(250 * time.Microsecond)
	default:
		time.Sleep(1 * time.Millisecond)
	}
}

// -----------------------------------------------------------------------------

func (t *ShmTransport) isPeerDead() bool {
	if t.PeerPID == nil {
		return false
	}
	peerPID := atomic.LoadUint64(t.PeerPID)
	if peerPID == 0 || isProcessAlive(peerPID) {
		return false
	}
	if t.Role == "client" && t.ServerStatus != nil {
		atomic.StoreUint64(t.ServerStatus, StatusIdle)
	} else if t.Role == "server" && t.ClientStatus != nil {
		atomic.StoreUint64(t.ClientStatus, StatusIdle)
	}
	return true
}

// -----------------------------------------------------------------------------

func (t *ShmTransport) refreshReadDeadline() {
	d := t.idleTimeoutNs.Load()
	if d <= 0 {
		return
	}
	now := time.Now().UnixNano()
	t.readDeadline.Store(now + d)
	if t.MyActivity != nil {
		atomic.StoreUint64(t.MyActivity, uint64(now))
	}
}

// -----------------------------------------------------------------------------

func (t *ShmTransport) refreshWriteDeadline() {
	d := t.idleTimeoutNs.Load()
	if d <= 0 {
		return
	}
	now := time.Now().UnixNano()
	t.writeDeadline.Store(now + d)
	if t.MyActivity != nil {
		atomic.StoreUint64(t.MyActivity, uint64(now))
	}
}

// -----------------------------------------------------------------------------

// writeToRing handles wrapped writes into ProduceData.
func (t *ShmTransport) writeToRing(offset uint64, p []byte) {
	if len(p) == 0 {
		return
	}
	lenData := uint64(len(p))
	writeIdx := offset % BufferDataSize

	if writeIdx+lenData <= BufferDataSize {
		copy(t.ProduceData[writeIdx:], p)
	} else {
		firstPart := BufferDataSize - writeIdx
		copy(t.ProduceData[writeIdx:], p[:firstPart])
		copy(t.ProduceData[0:], p[firstPart:])
	}
}

// -----------------------------------------------------------------------------

// readFromRing handles wrapped reads out of ConsumeData.
func (t *ShmTransport) readFromRing(offset uint64, p []byte) {
	lenData := uint64(len(p))
	readIdx := offset % BufferDataSize

	if readIdx+lenData <= BufferDataSize {
		copy(p, t.ConsumeData[readIdx:readIdx+lenData])
	} else {
		firstPart := BufferDataSize - readIdx
		copy(p[:firstPart], t.ConsumeData[readIdx:])
		copy(p[firstPart:], t.ConsumeData[:lenData-firstPart])
	}
}
