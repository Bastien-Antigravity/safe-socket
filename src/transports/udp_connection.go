package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements UDP datagram transport connection handling for safe-socket,
// supporting both connected client sockets and demultiplexed server session sockets.
//
// DATA FLOW:
// 1. Input: Datagram bytes or demultiplexed packets from UdpListener.
// 2. Logic: Performs ReadFromUDP / WriteToUDP or channel-backed session reads
//    with independent per-session idle deadlines.
// 3. Output: TransportConnection interface for UDP datagram streams.
//
// KEY PARAMETERS:
// - UdpSocket: Datagram connection struct wrapping *net.UDPConn or a server session channel.
// =============================================================================

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

const udpMaxDatagramSize = 65535

// UdpSocket implements interfaces.TransportConnection over UDP.
// Note: UDP is unreliable and unordered unless wrapped with ReliableConnection.
type UdpSocket struct {
	Conn        *net.UDPConn
	idleTimeout time.Duration

	// Server-Side: Demultiplexed session fields
	TransientRemoteAddr *net.UDPAddr // Immutable remote peer for server-side transient sessions
	isTransientSession  bool
	dynamicRemoteAddr   atomic.Pointer[net.UDPAddr] // Peer addr for unconnected raw UDP listeners
	recvChan            chan []byte                 // Demultiplexed packet queue for server sessions
	sessionClosed       chan struct{}
	closed              atomic.Bool
	closeOnce           sync.Once
	onClose             func()
	readDeadlineNs      atomic.Int64
	writeDeadlineNs     atomic.Int64
	lastActivityNs      atomic.Int64
	droppedPackets      atomic.Uint64
	mu                  sync.Mutex
	readMu              sync.Mutex
	readScratch         []byte
}

// -----------------------------------------------------------------------------

func NewUdpSocket(conn *net.UDPConn, timeout time.Duration) *UdpSocket {
	s := &UdpSocket{
		Conn:        conn,
		idleTimeout: timeout,
	}
	if conn != nil {
		s.refreshReadDeadline()
		s.refreshWriteDeadline()
	}
	return s
}

// NewTransientUdpSocket creates a session socket representing a remote UDP peer,
// fed by the listener's demultiplexer without mutating the listener's own read deadline.
func NewTransientUdpSocket(conn *net.UDPConn, addr *net.UDPAddr, data []byte, timeout time.Duration, onClose ...func()) *UdpSocket {
	s := &UdpSocket{
		Conn:                conn,
		TransientRemoteAddr: addr,
		isTransientSession:  true,
		idleTimeout:         timeout,
		recvChan:            make(chan []byte, 64),
		sessionClosed:       make(chan struct{}),
	}
	if len(onClose) > 0 {
		s.onClose = onClose[0]
	}
	if len(data) > 0 {
		s.recvChan <- data
	} else if data != nil {
		s.recvChan <- data
	}
	s.lastActivityNs.Store(time.Now().UnixNano())
	if timeout > 0 {
		s.readDeadlineNs.Store(time.Now().Add(timeout).UnixNano())
		s.writeDeadlineNs.Store(time.Now().Add(timeout).UnixNano())
	}
	return s
}

// DroppedPackets returns the count of oldest packets dropped due to per-session queue saturation.
func (s *UdpSocket) DroppedPackets() uint64 {
	return s.droppedPackets.Load()
}

func (s *UdpSocket) enqueuePacket(pkt []byte) {
	if s.recvChan == nil {
		return
	}
	select {
	case <-s.sessionClosed:
		return
	default:
	}
	s.lastActivityNs.Store(time.Now().UnixNano())
	s.refreshReadDeadline()
	select {
	case s.recvChan <- pkt:
	default:
		// Drop oldest buffered packet on burst saturation and expose overflow counter
		select {
		case <-s.recvChan:
			s.droppedPackets.Add(1)
		default:
		}
		select {
		case s.recvChan <- pkt:
		default:
			s.droppedPackets.Add(1)
		}
	}
}

func (s *UdpSocket) refreshReadDeadline() {
	s.mu.Lock()
	idle := s.idleTimeout
	s.mu.Unlock()

	if s.recvChan != nil {
		if idle > 0 {
			s.readDeadlineNs.Store(time.Now().Add(idle).UnixNano())
		}
		return
	}
	if idle > 0 && s.Conn != nil {
		_ = s.Conn.SetReadDeadline(time.Now().Add(idle))
	}
}

func (s *UdpSocket) refreshWriteDeadline() {
	s.mu.Lock()
	idle := s.idleTimeout
	s.mu.Unlock()

	if s.recvChan != nil {
		if idle > 0 {
			s.writeDeadlineNs.Store(time.Now().Add(idle).UnixNano())
		}
		return
	}
	if idle > 0 && s.Conn != nil {
		_ = s.Conn.SetWriteDeadline(time.Now().Add(idle))
	}
}

// SetIdleTimeout updates the internal idle timeout and refreshes current deadlines.
func (s *UdpSocket) SetIdleTimeout(d time.Duration) error {
	if d < 0 {
		d = 0
	}
	s.mu.Lock()
	s.idleTimeout = d
	s.mu.Unlock()

	if s.recvChan != nil {
		if d <= 0 {
			s.readDeadlineNs.Store(0)
			s.writeDeadlineNs.Store(0)
		} else {
			s.refreshReadDeadline()
			s.refreshWriteDeadline()
		}
		return nil
	}

	if s.Conn == nil {
		return nil
	}
	if d <= 0 {
		// Clear deadlines once and for all for 'forever' mode
		_ = s.Conn.SetDeadline(time.Time{})
	} else {
		s.refreshReadDeadline()
		s.refreshWriteDeadline()
	}
	return nil
}

// -----------------------------------------------------------------------------

// Write sends a datagram.
// Warning: Messages larger than MTU (usually 1500 bytes) will be fragmented.
// Messages larger than 64KB will fail.
func (s *UdpSocket) Write(p []byte) (n int, err error) {
	if s.closed.Load() || s.Conn == nil {
		return 0, net.ErrClosed
	}
	s.refreshWriteDeadline()

	// If this is a transient server socket, reply to the immutable remote address
	if s.isTransientSession {
		select {
		case <-s.sessionClosed:
			return 0, net.ErrClosed
		default:
		}
		s.lastActivityNs.Store(time.Now().UnixNano())
		return s.Conn.WriteToUDP(p, s.TransientRemoteAddr)
	}

	// If an unconnected raw UDP listener received a peer datagram, reply to that peer
	if peer := s.dynamicRemoteAddr.Load(); peer != nil {
		return s.Conn.WriteToUDP(p, peer)
	}

	// Otherwise, use standard Write (client-side connected socket)
	return s.Conn.Write(p)
}

// -----------------------------------------------------------------------------

func (s *UdpSocket) readSessionPacket() ([]byte, error) {
	// Drain any already-buffered packet before evaluating read deadline expiration.
	select {
	case pkt := <-s.recvChan:
		s.lastActivityNs.Store(time.Now().UnixNano())
		s.refreshReadDeadline()
		return pkt, nil
	default:
	}

	rdNs := s.readDeadlineNs.Load()
	if rdNs == 0 {
		select {
		case pkt := <-s.recvChan:
			s.lastActivityNs.Store(time.Now().UnixNano())
			s.refreshReadDeadline()
			return pkt, nil
		case <-s.sessionClosed:
			return nil, net.ErrClosed
		}
	}

	remaining := time.Until(time.Unix(0, rdNs))
	if remaining <= 0 {
		return nil, os.ErrDeadlineExceeded
	}
	timer := time.NewTimer(remaining)
	defer timer.Stop()

	select {
	case pkt := <-s.recvChan:
		s.lastActivityNs.Store(time.Now().UnixNano())
		s.refreshReadDeadline()
		return pkt, nil
	case <-s.sessionClosed:
		return nil, net.ErrClosed
	case <-timer.C:
		return nil, os.ErrDeadlineExceeded
	}
}

// Read reads a datagram.
// Note: If 'p' is smaller than the incoming datagram, the excess data is discarded.
func (s *UdpSocket) Read(p []byte) (n int, err error) {
	if s.recvChan != nil {
		pkt, err := s.readSessionPacket()
		if err != nil {
			return 0, err
		}
		n = copy(p, pkt)
		return n, nil
	}

	s.refreshReadDeadline()
	if s.closed.Load() || s.Conn == nil {
		return 0, net.ErrClosed
	}
	return s.Conn.Read(p)
}

// -----------------------------------------------------------------------------

// ReadMessage for UDP reads a full datagram (up to 64KB) using a reusable per-socket
// scratch buffer to avoid 64KB heap allocation per packet.
func (s *UdpSocket) ReadMessage() ([]byte, error) {
	if s.recvChan != nil {
		return s.readSessionPacket()
	}

	s.refreshReadDeadline()
	if s.closed.Load() || s.Conn == nil {
		return nil, net.ErrClosed
	}

	s.readMu.Lock()
	if len(s.readScratch) < udpMaxDatagramSize {
		s.readScratch = make([]byte, udpMaxDatagramSize)
	}
	n, remoteAddr, err := s.Conn.ReadFromUDP(s.readScratch)
	if err != nil {
		s.readMu.Unlock()
		return nil, err
	}
	result := make([]byte, n)
	copy(result, s.readScratch[:n])
	s.readMu.Unlock()

	if remoteAddr != nil && s.Conn.RemoteAddr() == nil {
		s.dynamicRemoteAddr.Store(remoteAddr)
	}
	return result, nil
}

// -----------------------------------------------------------------------------

func (s *UdpSocket) Close() error {
	// Server-side transient sockets share the listener's *net.UDPConn;
	// closing a transient socket must never close or clear the shared listener Conn.
	if s.isTransientSession {
		s.closeOnce.Do(func() {
			s.closed.Store(true)
			if s.sessionClosed != nil {
				close(s.sessionClosed)
			}
			if s.onClose != nil {
				s.onClose()
			}
		})
		return nil
	}
	s.closed.Store(true)
	if s.Conn == nil {
		return nil
	}
	return s.Conn.Close()
}

// -----------------------------------------------------------------------------

// SetDeadline sets the read and write deadlines.
func (s *UdpSocket) SetDeadline(t time.Time) error {
	if s.recvChan != nil {
		var ns int64
		if !t.IsZero() {
			ns = t.UnixNano()
		}
		s.readDeadlineNs.Store(ns)
		s.writeDeadlineNs.Store(ns)
		return nil
	}
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetDeadline(t)
}

// -----------------------------------------------------------------------------

// SetReadDeadline sets the read deadline.
func (s *UdpSocket) SetReadDeadline(t time.Time) error {
	if s.recvChan != nil {
		var ns int64
		if !t.IsZero() {
			ns = t.UnixNano()
		}
		s.readDeadlineNs.Store(ns)
		return nil
	}
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetReadDeadline(t)
}

// -----------------------------------------------------------------------------

// SetWriteDeadline sets the write deadline.
func (s *UdpSocket) SetWriteDeadline(t time.Time) error {
	if s.recvChan != nil {
		var ns int64
		if !t.IsZero() {
			ns = t.UnixNano()
		}
		s.writeDeadlineNs.Store(ns)
		return nil
	}
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetWriteDeadline(t)
}

// -----------------------------------------------------------------------------

// LocalAddr returns the local network address.
func (s *UdpSocket) LocalAddr() net.Addr {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.LocalAddr()
}

// -----------------------------------------------------------------------------

// RemoteAddr returns the remote network address.
func (s *UdpSocket) RemoteAddr() net.Addr {
	if s.TransientRemoteAddr != nil {
		return s.TransientRemoteAddr
	}
	if peer := s.dynamicRemoteAddr.Load(); peer != nil {
		return peer
	}
	if s.Conn == nil {
		return nil
	}
	return s.Conn.RemoteAddr()
}
