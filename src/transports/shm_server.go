package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements server listener handling for shared memory (SHM) point-to-point IPC.
//
// DATA FLOW:
// 1. Input: Filesystem path to backing mmap file and idle timeout duration.
// 2. Logic: Truncates and maps the shared memory file; waits for peer handshake on Accept().
// 3. Output: ShmSocket configured with server channel direction (Channel 1=write, Channel 0=read).
//
// KEY PARAMETERS:
// - ListenShm: Binds server shared memory listener.
// - ShmListener: Listener managing single-client point-to-point SHM connection.
// =============================================================================

import (
	"errors"
	"net"
	"os"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/edsrzf/mmap-go"
)

// ShmListener implements interfaces.TransportListener for Shared Memory.
type ShmListener struct {
	path        string
	timeout     time.Duration
	transport   *ShmTransport
	acceptCount int32
}

// -----------------------------------------------------------------------------

// ListenShm creates (or opens) the SHM file with default 0600 permissions and prepares it for a client.
func ListenShm(path string, timeout time.Duration) (interfaces.TransportListener, error) {
	return ListenShmWithPerm(path, timeout, DefaultShmFileMode)
}

// -----------------------------------------------------------------------------

// ListenShmWithPerm creates (or opens) the SHM backing file with perm (default 0600),
// refusing to clobber an active server process in another PID.
func ListenShmWithPerm(path string, timeout time.Duration, perm os.FileMode) (interfaces.TransportListener, error) {
	if perm == 0 {
		perm = DefaultShmFileMode
	}

	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, perm)
	if err != nil {
		return nil, err
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	if info.Size() >= int64(TotalSize) {
		existingMap, mapErr := mmap.Map(file, mmap.RDWR, 0)
		if mapErr == nil {
			existingTransport := NewShmTransport(file, existingMap, "server", timeout)
			srvStatus := atomic.LoadUint64(existingTransport.ServerStatus)
			srvPID := atomic.LoadUint64(existingTransport.MyPID)
			_ = existingMap.Unmap()
			if srvStatus != StatusIdle && srvPID != 0 && srvPID != uint64(os.Getpid()) && isProcessAlive(srvPID) {
				_ = file.Close()
				return nil, ErrShmBusy
			}
		}
	}

	_ = file.Chmod(perm)

	// Ensure file is the correct size
	if err := file.Truncate(int64(TotalSize)); err != nil {
		_ = file.Close()
		return nil, err
	}

	m, err := mmap.Map(file, mmap.RDWR, 0)
	if err != nil {
		_ = file.Close()
		return nil, err
	}

	t := NewShmTransport(file, m, "server", timeout)

	// Reset metadata for a clean start
	atomic.StoreUint64(t.ProduceHead, 0)
	atomic.StoreUint64(t.ProduceTail, 0)
	atomic.StoreUint64(t.ConsumeHead, 0)
	atomic.StoreUint64(t.ConsumeTail, 0)
	atomic.StoreUint64(t.ServerStatus, StatusListening)
	atomic.StoreUint64(t.ClientStatus, StatusIdle)
	now := uint64(time.Now().UnixNano())
	atomic.StoreUint64(t.MyActivity, now)
	atomic.StoreUint64(t.PeerActivity, now)
	if t.MyPID != nil {
		atomic.StoreUint64(t.MyPID, uint64(os.Getpid()))
	}
	if t.PeerPID != nil {
		atomic.StoreUint64(t.PeerPID, 0)
	}

	return &ShmListener{
		path:      path,
		timeout:   timeout,
		transport: t,
	}, nil
}

// -----------------------------------------------------------------------------

// Accept waits for a client to attach to the SHM file and returns a session handle.
// Closing the returned session handle resets the ring state and allows subsequent clients to connect.
func (l *ShmListener) Accept() (interfaces.TransportConnection, error) {
	// Wait for client to set ClientStatus to Connected while acquiring the 1-to-1 session slot
	for {
		if l.transport.closed.Load() {
			return nil, errors.New("listener closed")
		}
		if atomic.CompareAndSwapInt32(&l.acceptCount, 0, 1) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Wait for client to set ClientStatus to Connected
	// Using a relatively slow poll here as Accept is not in the hot path.
	for {
		if l.transport.closed.Load() || l.transport.unmapped.Load() {
			atomic.StoreInt32(&l.acceptCount, 0)
			return nil, errors.New("listener closed")
		}
		status := atomic.LoadUint64(l.transport.ClientStatus)
		if status == StatusConnected {
			gen := atomic.LoadUint64(l.transport.SessionGen)
			atomic.StoreUint64(l.transport.ServerStatus, StatusConnected)
			session := l.transport.newSessionHandle(l.timeout, func() error {
				if !l.transport.closed.Load() && !l.transport.unmapped.Load() {
					atomic.StoreUint64(l.transport.ServerStatus, StatusListening)
					if atomic.LoadUint64(l.transport.SessionGen) == gen {
						atomic.CompareAndSwapUint64(l.transport.ClientStatus, StatusConnected, StatusIdle)
						if l.transport.PeerPID != nil {
							atomic.StoreUint64(l.transport.PeerPID, 0)
						}
					}
				}
				atomic.StoreInt32(&l.acceptCount, 0)
				return nil
			})
			session.expectedGen = gen
			return session, nil
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// -----------------------------------------------------------------------------

func (l *ShmListener) Close() error {
	return l.transport.Close()
}

// -----------------------------------------------------------------------------

func (l *ShmListener) Addr() net.Addr {
	return l.transport.LocalAddr()
}
