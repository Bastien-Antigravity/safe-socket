package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Wraps a TransportConnection decorator to periodically dispatch zero-length heartbeat frames,
// keeping TCP/TLS/SHM connections alive and failing fast upon transport partition.
//
// DATA FLOW:
// 1. Input: Underlying TransportConnection and configured heartbeat interval.
// 2. Logic: Skips wrapper allocation completely when interval <= 0; when active, runs
//    a background ticker emitting 0-byte frames and bypasses redundant outer write mutexes
//    when the underlying transport already serializes complete frames.
// 3. Output: Transparently proxies read/write calls while interleaving heartbeats.
//
// KEY PARAMETERS:
// - interval: Heartbeat interval derived from safety ratio (IdleTimeout / 2.5).
// =============================================================================

import (
	"sync"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
)

var emptyHeartbeatFrame = []byte{}

type serializedFrameWriter interface {
	ImplementsSerializedFrameWrite() bool
}

func hasSerializedFrameWrite(conn interfaces.TransportConnection) bool {
	for conn != nil {
		if sw, ok := conn.(serializedFrameWriter); ok && sw.ImplementsSerializedFrameWrite() {
			return true
		}
		switch w := conn.(type) {
		case *HandshakeConnection:
			conn = w.TransportConnection
		case *trackingConnection:
			conn = w.TransportConnection
		case *TelemetryConnection:
			conn = w.TransportConnection
		default:
			return false
		}
	}
	return false
}

// -----------------------------------------------------------------------------

// WrapConnectionWithHeartbeat returns conn directly with zero heap allocation when
// interval <= 0 (passive servers, SHM, UDP, or infinite-wait sockets), and wraps
// active heartbeat links in a configured HeartbeatConnection otherwise.
func WrapConnectionWithHeartbeat(conn interfaces.TransportConnection, interval, minThreshold time.Duration) interfaces.TransportConnection {
	if interval <= 0 {
		return conn
	}
	hb := NewHeartbeatConnection(conn, interval)
	hb.setMinThreshold(minThreshold)
	return hb
}

// -----------------------------------------------------------------------------

// HeartbeatConnection wraps a transport and periodically sends 0-length heartbeats.
// Close() and SetIdleTimeout() deterministically await ticker goroutine exit.
type HeartbeatConnection struct {
	interfaces.TransportConnection
	stopHeartbeat   chan struct{}
	doneHeartbeat   chan struct{}
	mu              sync.Mutex
	writeMu         sync.Mutex
	interval        time.Duration
	minThreshold    time.Duration
	disabled        bool
	serializedInner bool
	closed          bool
}

// -----------------------------------------------------------------------------

func NewHeartbeatConnection(conn interfaces.TransportConnection, interval time.Duration) *HeartbeatConnection {
	h := &HeartbeatConnection{
		TransportConnection: conn,
		interval:            interval,
		disabled:            interval <= 0,
		serializedInner:     hasSerializedFrameWrite(conn),
	}
	if interval > 0 {
		h.stopHeartbeat = make(chan struct{})
		h.doneHeartbeat = make(chan struct{})
		go h.start(interval, h.stopHeartbeat, h.doneHeartbeat)
	}
	return h
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) setMinThreshold(threshold time.Duration) {
	h.mu.Lock()
	h.minThreshold = threshold
	h.mu.Unlock()
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) start(interval time.Duration, stopChan chan struct{}, doneChan chan struct{}) {
	defer close(doneChan)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			_, err := h.Write(emptyHeartbeatFrame)
			if err != nil {
				// FAIL-FAST: Close the connection if heartbeat fails.
				_ = h.TransportConnection.Close()
				return
			}
		case <-stopChan:
			return
		}
	}
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) Write(p []byte) (n int, err error) {
	if h.disabled || h.serializedInner {
		return h.TransportConnection.Write(p)
	}
	h.writeMu.Lock()
	defer h.writeMu.Unlock()
	return h.TransportConnection.Write(p)
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) Read(p []byte) (n int, err error) {
	return h.TransportConnection.Read(p)
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) ReadMessage() ([]byte, error) {
	return h.TransportConnection.ReadMessage()
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) ReadMessageBounded(maxBytes int) ([]byte, error) {
	if bounded, ok := h.TransportConnection.(interfaces.BoundedMessageReader); ok {
		return bounded.ReadMessageBounded(maxBytes)
	}
	return h.TransportConnection.ReadMessage()
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) Close() error {
	h.mu.Lock()
	h.closed = true
	stopCh := h.stopHeartbeat
	doneCh := h.doneHeartbeat
	h.stopHeartbeat = nil
	h.doneHeartbeat = nil
	h.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	// Close underlying transport first so any in-flight heartbeat Write unblocks immediately.
	err := h.TransportConnection.Close()
	if doneCh != nil {
		<-doneCh
	}
	return err
}

// -----------------------------------------------------------------------------

func (h *HeartbeatConnection) SetIdleTimeout(d time.Duration) error {
	if h.disabled {
		return h.TransportConnection.SetIdleTimeout(d)
	}

	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return h.TransportConnection.SetIdleTimeout(d)
	}

	// 1. Update Transport
	err := h.TransportConnection.SetIdleTimeout(d)
	if err != nil {
		h.mu.Unlock()
		return err
	}

	// 2. Detach existing ticker under lock and await its exit outside lock
	oldStop := h.stopHeartbeat
	oldDone := h.doneHeartbeat
	h.stopHeartbeat = nil
	h.doneHeartbeat = nil
	minThreshold := h.minThreshold
	h.mu.Unlock()

	if oldStop != nil {
		close(oldStop)
		<-oldDone
	}

	// 3. Calculate new interval (SafeSocket standard: Deadline / 2.5)
	var newInterval time.Duration
	if d > 0 && (minThreshold <= 0 || d >= minThreshold) {
		newInterval = time.Duration(float64(d) / 2.5)
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.closed && newInterval > 0 {
		h.stopHeartbeat = make(chan struct{})
		h.doneHeartbeat = make(chan struct{})
		go h.start(newInterval, h.stopHeartbeat, h.doneHeartbeat)
	}
	h.interval = newInterval
	return nil
}
