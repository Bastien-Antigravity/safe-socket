package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Unit and fault-injection tests for ReliableConnection (RUDP), validating
// strict in-order sliding-window packet delivery, duplicate suppression,
// concurrent read serialization, terminal ErrDeliveryFailed reporting, and
// synchronous retryLoop goroutine shutdown.
//
// DATA FLOW:
// 1. Input: Synthetic out-of-order and drop-all packet transports.
// 2. Logic: Injects reordered RUDP frames [1, 3, 2, 2, 5, 4] and blackholed writes.
// 3. Output: Strictly ordered payloads [1, 2, 3, 4, 5] and terminal ErrDeliveryFailed.
//
// KEY PARAMETERS:
// - mockPacketConn: Deterministic channel-backed TransportConnection for fault testing.
// =============================================================================

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

type mockPacketConn struct {
	inbound chan []byte
	acks    chan uint64
	dropAll bool
	closed  chan struct{}
	once    sync.Once
	writes  atomic.Int32

	writeMu   sync.Mutex
	writeErr  error
	writtenSq []uint64
}

func newMockPacketConn(dropAll bool) *mockPacketConn {
	return &mockPacketConn{
		inbound: make(chan []byte, 64),
		acks:    make(chan uint64, 64),
		dropAll: dropAll,
		closed:  make(chan struct{}),
	}
}

func (m *mockPacketConn) pushData(seq uint64, payload string) {
	pkt := make([]byte, RudpHeaderSize+len(payload))
	pkt[0] = RudpTypeData
	binary.BigEndian.PutUint64(pkt[1:9], seq)
	binary.BigEndian.PutUint64(pkt[9:17], 0)
	copy(pkt[RudpHeaderSize:], payload)
	m.inbound <- pkt
}

func (m *mockPacketConn) Write(p []byte) (int, error) {
	select {
	case <-m.closed:
		return 0, net.ErrClosed
	default:
	}
	m.writes.Add(1)
	m.writeMu.Lock()
	injectedErr := m.writeErr
	if injectedErr == nil && len(p) >= RudpHeaderSize && p[0] == RudpTypeData {
		m.writtenSq = append(m.writtenSq, binary.BigEndian.Uint64(p[1:9]))
	}
	m.writeMu.Unlock()
	if injectedErr != nil {
		return 0, injectedErr
	}
	if !m.dropAll && len(p) >= RudpHeaderSize && p[0] == RudpTypeAck {
		ack := binary.BigEndian.Uint64(p[9:17])
		select {
		case m.acks <- ack:
		default:
		}
	}
	return len(p), nil
}

func (m *mockPacketConn) Read(p []byte) (int, error) {
	select {
	case pkt := <-m.inbound:
		n := copy(p, pkt)
		return n, nil
	case <-m.closed:
		return 0, io.EOF
	}
}

func (m *mockPacketConn) ReadMessage() ([]byte, error) {
	select {
	case pkt := <-m.inbound:
		return pkt, nil
	case <-m.closed:
		return nil, io.EOF
	}
}

func (m *mockPacketConn) Close() error {
	m.once.Do(func() { close(m.closed) })
	return nil
}

func (m *mockPacketConn) LocalAddr() net.Addr {
	return &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 10001}
}
func (m *mockPacketConn) RemoteAddr() net.Addr {
	return &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 10002}
}
func (m *mockPacketConn) SetDeadline(t time.Time) error      { return nil }
func (m *mockPacketConn) SetReadDeadline(t time.Time) error  { return nil }
func (m *mockPacketConn) SetWriteDeadline(t time.Time) error { return nil }
func (m *mockPacketConn) SetIdleTimeout(d time.Duration) error {
	return nil
}

// -----------------------------------------------------------------------------

func TestReliableConnection_InOrderDeliveryAndDeduplication(t *testing.T) {
	mock := newMockPacketConn(false)
	rc := NewReliableConnection(mock)
	defer func() { _ = rc.Close() }()

	// Deliver out-of-order frames + duplicate seq 2
	mock.pushData(1, "pkt-1")
	mock.pushData(3, "pkt-3")
	mock.pushData(2, "pkt-2")
	mock.pushData(2, "pkt-2-dup")
	mock.pushData(5, "pkt-5")
	mock.pushData(4, "pkt-4")

	expected := []string{"pkt-1", "pkt-2", "pkt-3", "pkt-4", "pkt-5"}
	for idx, want := range expected {
		msg, err := rc.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage[%d] failed: %v", idx, err)
		}
		if string(msg) != want {
			t.Fatalf("ReadMessage[%d] = %q, want strictly ordered %q", idx, string(msg), want)
		}
	}

	// Short buffer on ready packet must preserve packet for retry
	mock.pushData(6, "long-payload-six")
	small := make([]byte, 4)
	if _, err := rc.Read(small); !errors.Is(err, io.ErrShortBuffer) {
		t.Fatalf("expected io.ErrShortBuffer, got %v", err)
	}
	full := make([]byte, 32)
	n, err := rc.Read(full)
	if err != nil || string(full[:n]) != "long-payload-six" {
		t.Fatalf("retry Read after short buffer got %q err=%v", string(full[:n]), err)
	}
}

// -----------------------------------------------------------------------------

func TestReliableConnection_MaxRetriesTransitionsToErrDeliveryFailed(t *testing.T) {
	mock := newMockPacketConn(true)
	rc := &ReliableConnection{
		TransportConnection: mock,
		unacked:             make(map[uint64]*pendingPacket),
		reorderBuf:          make(map[uint64][]byte),
		readScratch:         make([]byte, 65535),
		stopRetry:           make(chan struct{}),
		retryDone:           make(chan struct{}),
		retryInterval:       15 * time.Millisecond,
		maxRetries:          3,
		nextSeq:             1,
		expectedRecvSeq:     1,
	}
	rc.windowCond = sync.NewCond(&rc.mu)
	go rc.retryLoop()
	defer func() { _ = rc.Close() }()

	if _, err := rc.Write([]byte("doomed-packet")); err != nil {
		t.Fatalf("initial Write failed: %v", err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		_, rErr := rc.ReadMessage()
		readErrCh <- rErr
	}()

	select {
	case rErr := <-readErrCh:
		if !errors.Is(rErr, ErrDeliveryFailed) {
			t.Fatalf("expected blocked ReadMessage to return ErrDeliveryFailed, got %v", rErr)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("timed out waiting for ErrDeliveryFailed after maxRetries")
	}

	if _, wErr := rc.Write([]byte("after-failure")); !errors.Is(wErr, ErrDeliveryFailed) {
		t.Fatalf("expected subsequent Write to return ErrDeliveryFailed, got %v", wErr)
	}

	// Deterministic Close waits for retryLoop exit; no further writes may occur afterward
	if err := rc.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	writesAfterClose := mock.writes.Load()
	time.Sleep(50 * time.Millisecond)
	if later := mock.writes.Load(); later != writesAfterClose {
		t.Fatalf("retryLoop kept writing after Close(): before=%d after=%d", writesAfterClose, later)
	}
}

// -----------------------------------------------------------------------------

func TestReliableConnection_InitialWriteFailureRollbackAndDeliveryUnknown(t *testing.T) {
	mock := newMockPacketConn(true)
	rc := &ReliableConnection{
		TransportConnection: mock,
		unacked:             make(map[uint64]*pendingPacket),
		reorderBuf:          make(map[uint64][]byte),
		readScratch:         make([]byte, 65535),
		stopRetry:           make(chan struct{}),
		retryDone:           make(chan struct{}),
		retryInterval:       20 * time.Millisecond,
		maxRetries:          5,
		nextSeq:             1,
		expectedRecvSeq:     1,
	}
	rc.windowCond = sync.NewCond(&rc.mu)
	go rc.retryLoop()
	defer func() { _ = rc.Close() }()

	// 1. Oversized datagram payload must fail fast before allocating any sequence number
	oversized := make([]byte, rudpMaxPayloadSize+1)
	if _, err := rc.Write(oversized); !errors.Is(err, transports.ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge for oversized payload, got %v", err)
	}
	if mock.writes.Load() != 0 {
		t.Fatalf("expected 0 transport writes for oversized payload, got %d", mock.writes.Load())
	}

	// 2. Definite pre-delivery failure must roll back unacked + nextSeq so retryLoop emits 0 ghost retries
	mock.writeMu.Lock()
	mock.writeErr = errors.New("temporary EAGAIN")
	mock.writeMu.Unlock()

	if _, err := rc.Write([]byte("failed-once")); err == nil {
		t.Fatal("expected initial Write to return injected error")
	}
	writesAfterFail := mock.writes.Load()
	time.Sleep(60 * time.Millisecond)
	if got := mock.writes.Load(); got != writesAfterFail {
		t.Fatalf("retryLoop emitted ghost retries after rolled-back initial write: before=%d after=%d", writesAfterFail, got)
	}

	// Clear error: next Write MUST reuse seq=1 cleanly (no sequence gap)
	mock.writeMu.Lock()
	mock.writeErr = nil
	mock.writeMu.Unlock()

	if _, err := rc.Write([]byte("succeeds-as-seq1")); err != nil {
		t.Fatalf("Write after rollback failed: %v", err)
	}
	mock.writeMu.Lock()
	firstSeq := uint64(0)
	if len(mock.writtenSq) > 0 {
		firstSeq = mock.writtenSq[0]
	}
	mock.writeMu.Unlock()
	if firstSeq != 1 {
		t.Fatalf("expected rolled-back sequence number 1 to be reused, got seq=%d", firstSeq)
	}

	// 3. Ambiguous partial delivery error must fail-closed terminally (no duplicate replay)
	unknownErr := &transports.WriteDeliveryUnknownError{WireBytesWritten: 8, Err: io.ErrShortWrite}
	mock.writeMu.Lock()
	mock.writeErr = unknownErr
	mock.writeMu.Unlock()

	if _, err := rc.Write([]byte("ambiguous-pkt")); !transports.IsDeliveryUnknown(err) {
		t.Fatalf("expected WriteDeliveryUnknownError, got %v", err)
	}
	if _, err := rc.Write([]byte("after-ambiguous")); !transports.IsDeliveryUnknown(err) {
		t.Fatalf("expected terminal delivery-unknown error on subsequent Write, got %v", err)
	}
}
