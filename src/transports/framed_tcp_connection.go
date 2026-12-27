package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements length-prefixed TCP streaming transport (FramedTCPSocket),
// framing application payloads with 4-byte big-endian integers and handling
// framed packet read and write streams with idle deadline refreshes.
//
// DATA FLOW:
// 1. Input: Arbitrary payload byte slices from upper layers.
// 2. Logic: Formats 4-byte big-endian length prefix; writes header followed by payload;
//    reads framed packets with buffer pooling, fail-fast stream closure with
//    ErrFrameTooLarge when exceeding MaxPayloadSize, and size verification.
// 3. Output: Raw payload slices stripped of transport framing.
//
// KEY PARAMETERS:
// - FramedTCPSocket: TransportConnection implementation wrapping net.Conn.
// - MaxPayloadSize: 64MB frame boundary limit preventing memory exhaustion.
// =============================================================================

import (
	"bufio"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// MaxPayloadSize defines the upper limit for incoming frames (default 64MB).
const MaxPayloadSize = 64 * 1024 * 1024

// ErrFrameTooLarge is returned when an incoming frame header exceeds MaxPayloadSize.
var ErrFrameTooLarge = errors.New("frame payload exceeds MaxPayloadSize")

// ErrDeliveryUnknown indicates that one or more wire bytes were written to the
// underlying transport before an error occurred, making automatic replay unsafe.
var ErrDeliveryUnknown = errors.New("DELIVERY_UNKNOWN: partial transport write; unsafe to replay")

// WriteDeliveryUnknownError wraps a transport write error when >0 wire bytes
// left the process before the failure.
type WriteDeliveryUnknownError struct {
	WireBytesWritten int64
	Err              error
}

// Error returns a formatted diagnostic message including the partial wire byte count.
func (e *WriteDeliveryUnknownError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("%s (%d wire bytes written): %v", ErrDeliveryUnknown.Error(), e.WireBytesWritten, e.Err)
	}
	return fmt.Sprintf("%s (%d wire bytes written)", ErrDeliveryUnknown.Error(), e.WireBytesWritten)
}

// Unwrap exposes the underlying transport error for errors.Is / errors.As matching.
func (e *WriteDeliveryUnknownError) Unwrap() error {
	return e.Err
}

// Is allows matching against ErrDeliveryUnknown via errors.Is.
func (e *WriteDeliveryUnknownError) Is(target error) bool {
	return target == ErrDeliveryUnknown
}

// IsDeliveryUnknown reports whether err represents a partial or uncertain transport write.
func IsDeliveryUnknown(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrDeliveryUnknown) {
		return true
	}
	var dErr *WriteDeliveryUnknownError
	return errors.As(err, &dErr)
}

// FramedTCPSocket implements interfaces.TransportConnection.
// It uses a 4-byte BigEndian length header for every write.
// Concurrent Read/ReadMessage calls are serialized via readMu while concurrent
// Write calls are serialized independently via writeMu for full-duplex I/O.
type FramedTCPSocket struct {
	Conn                net.Conn
	reader              *bufio.Reader
	IsTLS               bool
	ClientCertRequired  bool
	VerifiedPeerNames   []string
	idleTimeoutNs       atomic.Int64
	lastReadDeadlineNs  atomic.Int64
	lastWriteDeadlineNs atomic.Int64
	customReadDeadline  atomic.Bool
	customWriteDeadline atomic.Bool
	readMu              sync.Mutex
	writeMu             sync.Mutex
	smallWriteBuf       [512]byte
}

// -----------------------------------------------------------------------------

// NewFramedTCPSocket wraps conn with a fresh bufio.Reader and applies idle timeout.
func NewFramedTCPSocket(conn net.Conn, timeout time.Duration) *FramedTCPSocket {
	return NewFramedTCPSocketWithReader(conn, nil, timeout)
}

// NewFramedTCPSocketWithReader wraps conn reusing an existing *bufio.Reader (for example,
// after AutoTLSListener 1-byte wire peeking) so plaintext connections keep a single
// bufio.Reader and retain their raw *net.TCPConn for zero-copy writev(2) I/O.
func NewFramedTCPSocketWithReader(conn net.Conn, reader *bufio.Reader, timeout time.Duration) *FramedTCPSocket {
	s := &FramedTCPSocket{
		Conn: conn,
	}
	s.idleTimeoutNs.Store(int64(timeout))

	if conn != nil {
		if reader != nil {
			s.reader = reader
		} else {
			s.reader = bufio.NewReader(conn)
		}
		_ = s.SetNoDelay(true)
		s.refreshReadDeadline()
		s.refreshWriteDeadline()
	}

	return s
}

// ImplementsSerializedFrameWrite reports that Write() atomically serializes complete
// length-prefixed frames under writeMu, avoiding redundant outer write mutexes.
func (s *FramedTCPSocket) ImplementsSerializedFrameWrite() bool {
	return true
}

func (s *FramedTCPSocket) refreshReadDeadline() {
	timeout := time.Duration(s.idleTimeoutNs.Load())
	if timeout <= 0 || s.Conn == nil || s.customReadDeadline.Load() {
		return
	}
	nowNs := time.Now().UnixNano()
	prev := s.lastReadDeadlineNs.Load()
	refreshWindow := int64(timeout - timeout/4)
	if prev == 0 || (prev-nowNs) < refreshWindow {
		expNs := nowNs + int64(timeout)
		s.lastReadDeadlineNs.Store(expNs)
		_ = s.Conn.SetReadDeadline(time.Unix(0, expNs))
	}
}

func (s *FramedTCPSocket) refreshWriteDeadline() {
	timeout := time.Duration(s.idleTimeoutNs.Load())
	if timeout <= 0 || s.Conn == nil || s.customWriteDeadline.Load() {
		return
	}
	nowNs := time.Now().UnixNano()
	prev := s.lastWriteDeadlineNs.Load()
	refreshWindow := int64(timeout - timeout/4)
	if prev == 0 || (prev-nowNs) < refreshWindow {
		expNs := nowNs + int64(timeout)
		s.lastWriteDeadlineNs.Store(expNs)
		_ = s.Conn.SetWriteDeadline(time.Unix(0, expNs))
	}
}

// SetIdleTimeout updates the internal idle timeout and refreshes current deadlines.
func (s *FramedTCPSocket) SetIdleTimeout(d time.Duration) error {
	if d < 0 {
		d = 0
	}
	s.idleTimeoutNs.Store(int64(d))
	s.lastReadDeadlineNs.Store(0)
	s.lastWriteDeadlineNs.Store(0)
	s.customReadDeadline.Store(false)
	s.customWriteDeadline.Store(false)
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

func (s *FramedTCPSocket) underlyingTCPConn() *net.TCPConn {
	conn := s.Conn
	for conn != nil {
		switch c := conn.(type) {
		case *net.TCPConn:
			return c
		case *tls.Conn:
			conn = c.NetConn()
		case *peekedNetConn:
			conn = c.Conn
		default:
			return nil
		}
	}
	return nil
}

// -----------------------------------------------------------------------------

// SetKeepAlive enables TCP keepalive with the specified period.
func (s *FramedTCPSocket) SetKeepAlive(period time.Duration) error {
	if tcpConn := s.underlyingTCPConn(); tcpConn != nil {
		if err := tcpConn.SetKeepAlive(true); err != nil {
			return err
		}
		return tcpConn.SetKeepAlivePeriod(period)
	}
	return nil
}

// -----------------------------------------------------------------------------

// SetNoDelay controls Nagle's algorithm (true = disable Nagle, lower latency).
func (s *FramedTCPSocket) SetNoDelay(enabled bool) error {
	if tcpConn := s.underlyingTCPConn(); tcpConn != nil {
		return tcpConn.SetNoDelay(enabled)
	}
	return nil
}

// -----------------------------------------------------------------------------

// SetReadBuffer sets the size of the operating system's receive buffer.
func (s *FramedTCPSocket) SetReadBuffer(bytes int) error {
	if tcpConn := s.underlyingTCPConn(); tcpConn != nil {
		return tcpConn.SetReadBuffer(bytes)
	}
	return nil
}

// -----------------------------------------------------------------------------

// SetWriteBuffer sets the size of the operating system's transmit buffer.
func (s *FramedTCPSocket) SetWriteBuffer(bytes int) error {
	if tcpConn := s.underlyingTCPConn(); tcpConn != nil {
		return tcpConn.SetWriteBuffer(bytes)
	}
	return nil
}

// -----------------------------------------------------------------------------

// SetDeadline sets the read and write deadlines associated with the connection.
func (s *FramedTCPSocket) SetDeadline(t time.Time) error {
	isCustom := !t.IsZero()
	s.lastReadDeadlineNs.Store(0)
	s.lastWriteDeadlineNs.Store(0)
	s.customReadDeadline.Store(isCustom)
	s.customWriteDeadline.Store(isCustom)
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetDeadline(t)
}

// -----------------------------------------------------------------------------

// SetReadDeadline sets the deadline for future Read calls.
func (s *FramedTCPSocket) SetReadDeadline(t time.Time) error {
	s.lastReadDeadlineNs.Store(0)
	s.customReadDeadline.Store(!t.IsZero())
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetReadDeadline(t)
}

// -----------------------------------------------------------------------------

// SetWriteDeadline sets the deadline for future Write calls.
func (s *FramedTCPSocket) SetWriteDeadline(t time.Time) error {
	s.lastWriteDeadlineNs.Store(0)
	s.customWriteDeadline.Store(!t.IsZero())
	if s.Conn == nil {
		return nil
	}
	return s.Conn.SetWriteDeadline(t)
}

// -----------------------------------------------------------------------------

// Write prepends the 4-byte length header and transmits the full frame in a single
// synchronized write. Small frames (<= 508 bytes, including 0-byte heartbeats) use a
// stack buffer for zero heap allocations; large cleartext TCP frames use scatter-gather
// writev(2) via net.Buffers; TLS frames coalesce into a single record buffer.
// If writing fails partway, the connection is closed immediately so partial frames
// can never desynchronize the stream.
func (s *FramedTCPSocket) Write(p []byte) (n int, err error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	s.refreshWriteDeadline()
	if s.Conn == nil {
		return 0, io.ErrClosedPipe
	}

	payloadLen := len(p)

	// Fast Path 1: Small frames (<= 508B, including 0B heartbeats) reuse writeMu-guarded inline buffer (0 B/op, 0 allocs/op)
	if payloadLen <= 508 {
		frame := s.smallWriteBuf[:4+payloadLen]
		binary.BigEndian.PutUint32(frame[:4], uint32(payloadLen))
		if payloadLen > 0 {
			copy(frame[4:], p)
		}
		totalWritten := 0
		for totalWritten < len(frame) {
			w, err := s.Conn.Write(frame[totalWritten:])
			totalWritten += w
			if err != nil {
				_ = s.Conn.Close()
				if totalWritten > 0 {
					return 0, &WriteDeliveryUnknownError{WireBytesWritten: int64(totalWritten), Err: err}
				}
				return 0, err
			}
			if w == 0 {
				_ = s.Conn.Close()
				if totalWritten > 0 {
					return 0, &WriteDeliveryUnknownError{WireBytesWritten: int64(totalWritten), Err: io.ErrShortWrite}
				}
				return 0, io.ErrShortWrite
			}
		}
		return payloadLen, nil
	}

	// Fast Path 2: Large frames on cleartext *net.TCPConn use writev(2) scatter-gather (zero payload copy)
	if _, isTCP := s.Conn.(*net.TCPConn); isTCP {
		var header [4]byte
		binary.BigEndian.PutUint32(header[:], uint32(payloadLen))
		buffers := net.Buffers{header[:], p}
		written, err := buffers.WriteTo(s.Conn)
		if err != nil {
			_ = s.Conn.Close()
			if written > 0 {
				return 0, &WriteDeliveryUnknownError{WireBytesWritten: written, Err: err}
			}
			return 0, err
		}
		if written != int64(4+payloadLen) {
			_ = s.Conn.Close()
			if written > 0 {
				return 0, &WriteDeliveryUnknownError{WireBytesWritten: written, Err: io.ErrShortWrite}
			}
			return 0, io.ErrShortWrite
		}
		return payloadLen, nil
	}

	// Path 3: Large frames on *tls.Conn or custom net.Conn coalesce into a single write call
	frame := make([]byte, 4+payloadLen)
	binary.BigEndian.PutUint32(frame[:4], uint32(payloadLen))
	copy(frame[4:], p)

	totalWritten := 0
	for totalWritten < len(frame) {
		w, err := s.Conn.Write(frame[totalWritten:])
		totalWritten += w
		if err != nil {
			_ = s.Conn.Close()
			if totalWritten > 0 {
				return 0, &WriteDeliveryUnknownError{WireBytesWritten: int64(totalWritten), Err: err}
			}
			return 0, err
		}
		if w == 0 {
			_ = s.Conn.Close()
			if totalWritten > 0 {
				return 0, &WriteDeliveryUnknownError{WireBytesWritten: int64(totalWritten), Err: io.ErrShortWrite}
			}
			return 0, io.ErrShortWrite
		}
	}

	return payloadLen, nil
}

// -----------------------------------------------------------------------------

// peekFrameHeader peeks the 4-byte BigEndian length prefix without consuming it.
// Caller must hold s.readMu. On partial-header timeout, buffered prefix bytes stay
// intact inside s.reader; on mid-header EOF (1-3 bytes buffered), closes the stream
// and returns io.ErrUnexpectedEOF.
func (s *FramedTCPSocket) peekFrameHeader() (uint32, error) {
	s.refreshReadDeadline()
	if s.Conn == nil || s.reader == nil {
		return 0, io.EOF
	}
	header, err := s.reader.Peek(4)
	if err != nil {
		if errors.Is(err, io.EOF) && s.reader.Buffered() > 0 {
			_ = s.Conn.Close()
			return 0, io.ErrUnexpectedEOF
		}
		return 0, err
	}

	length := binary.BigEndian.Uint32(header)
	if length > MaxPayloadSize {
		_ = s.Conn.Close()
		return 0, ErrFrameTooLarge
	}
	return length, nil
}

// -----------------------------------------------------------------------------

// Read expects a 4-byte BigEndian length header, then reads that many bytes.
// Uses Peek/Discard to ensure header is not lost on short buffer or partial-header timeout,
// skips 0-length heartbeat frames, and closes the stream fail-closed on incomplete body reads.
func (s *FramedTCPSocket) Read(p []byte) (n int, err error) {
	s.readMu.Lock()
	defer s.readMu.Unlock()

	for {
		length, err := s.peekFrameHeader()
		if err != nil {
			return 0, err
		}

		// HEARTBEAT: Length 0 frames are heartbeats. Consume and continue.
		if length == 0 {
			if _, err := s.reader.Discard(4); err != nil {
				_ = s.Conn.Close()
				return 0, err
			}
			continue
		}

		// Check Buffer Size BEFORE consuming header
		if uint32(len(p)) < length {
			return 0, io.ErrShortBuffer
		}

		// Safe to proceed: Consume Header
		if _, err := s.reader.Discard(4); err != nil {
			_ = s.Conn.Close()
			return 0, err
		}

		// Read Body (fail-closed if incomplete so payload bytes never desync framing)
		n, err = io.ReadFull(s.reader, p[:length])
		if err != nil {
			_ = s.Conn.Close()
			return n, fmt.Errorf("incomplete frame body: %w", err)
		}
		return n, nil
	}
}

// -----------------------------------------------------------------------------

// ReadMessageBounded reads a complete frame whose payload does not exceed maxBytes.
// If the peeked frame length exceeds maxBytes, it returns io.ErrShortBuffer without
// allocating the payload buffer or consuming the 4-byte header.
func (s *FramedTCPSocket) ReadMessageBounded(maxBytes int) ([]byte, error) {
	if maxBytes < 0 || maxBytes > MaxPayloadSize {
		return nil, ErrFrameTooLarge
	}

	s.readMu.Lock()
	defer s.readMu.Unlock()

	for {
		length, err := s.peekFrameHeader()
		if err != nil {
			return nil, err
		}

		// HEARTBEAT: Length 0 frames are heartbeats. Consume and continue.
		if length == 0 {
			if _, err := s.reader.Discard(4); err != nil {
				_ = s.Conn.Close()
				return nil, err
			}
			continue
		}

		if int(length) > maxBytes {
			return nil, io.ErrShortBuffer
		}

		if _, err := s.reader.Discard(4); err != nil {
			_ = s.Conn.Close()
			return nil, err
		}

		buf := make([]byte, length)
		if _, err := io.ReadFull(s.reader, buf); err != nil {
			_ = s.Conn.Close()
			return nil, fmt.Errorf("incomplete frame body: %w", err)
		}

		return buf, nil
	}
}

// -----------------------------------------------------------------------------

// ReadMessage implements dynamic framed reads up to MaxPayloadSize.
// Automatically skips 0-length heartbeat frames and fails closed on truncated bodies.
func (s *FramedTCPSocket) ReadMessage() ([]byte, error) {
	return s.ReadMessageBounded(MaxPayloadSize)
}

// -----------------------------------------------------------------------------

func (s *FramedTCPSocket) Close() error {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.Close()
}

// -----------------------------------------------------------------------------

// LocalAddr returns the local network address.
func (s *FramedTCPSocket) LocalAddr() net.Addr {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.LocalAddr()
}

// -----------------------------------------------------------------------------

// RemoteAddr returns the remote network address.
func (s *FramedTCPSocket) RemoteAddr() net.Addr {
	if s.Conn == nil {
		return nil
	}
	return s.Conn.RemoteAddr()
}
