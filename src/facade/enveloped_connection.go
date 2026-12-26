package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Wraps UDP transport connections to enforce stateless packet encapsulation and
// decapsulation via Cap'n Proto PacketEnvelope frames without persistent sessions.
//
// DATA FLOW:
// 1. Input: Outgoing application payload buffers or incoming UDP datagrams.
// 2. Logic: Encapsulates outgoing data with SenderID; decapsulates incoming
//    packets to extract payload and reconstruct sender HelloMsg identity.
// 3. Output: Raw payload bytes and dynamically updated LastIdentity.
//
// KEY PARAMETERS:
// - LastIdentity: Dynamically updated identity of the sender of the last packet read.
// =============================================================================

import (
	"errors"
	"net"
	"sync"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/protocols"
	"github.com/Bastien-Antigravity/safe-socket/src/schemas"
)

// EnvelopedConnection wraps a real TransportConnection.
// It uses HelloProtocol to:
// - Encapsulate outgoing data (Write -> Wrapped HelloMsg)
// - Decapsulate incoming data (Read Wrapped HelloMsg -> Payload)
type EnvelopedConnection struct {
	Conn    interfaces.TransportConnection
	Profile interfaces.SocketProfile
	Config  models.SocketConfig
	Proto   *protocols.HelloProtocol // Casted for access to Encapsulate/Decapsulate

	// LastIdentity holds the lazily materialized identity of the last packet sender.
	mu              sync.RWMutex
	LastIdentity    *schemas.HelloMsg
	lastSenderID    string
	hasSenderID     bool
	cachedForSender string
}

// -----------------------------------------------------------------------------

func NewEnvelopedConnection(conn interfaces.TransportConnection, p interfaces.SocketProfile, c models.SocketConfig) *EnvelopedConnection {
	return &EnvelopedConnection{
		Conn:    conn,
		Profile: p,
		Config:  c,
		Proto:   protocols.NewHelloProtocol().(*protocols.HelloProtocol),
	}
}

// -----------------------------------------------------------------------------

func (e *EnvelopedConnection) Write(p []byte) (n int, err error) {
	// 1. Encapsulate Data into PacketEnvelope
	wrappedData, err := e.Proto.Encapsulate(p, e.Profile, e.Config)
	if err != nil {
		return 0, err
	}

	// 2. Write wrapped data to underlying transport
	// Note: We return len(p) to pretend we wrote the user's data, not the overhead size
	_, err = e.Conn.Write(wrappedData)
	if err != nil {
		return 0, err
	}

	return len(p), nil
}

// -----------------------------------------------------------------------------

func (e *EnvelopedConnection) Read(p []byte) (n int, err error) {
	// 1. Read wrapped packet from underlying transport without fixed 64KB allocation
	rawBuf, err := e.Conn.ReadMessage()
	if err != nil {
		return 0, err
	}

	// 2. Decapsulate without per-packet synthetic Cap'n Proto HelloMsg allocation
	payload, senderID, err := e.Proto.DecapsulateSender(rawBuf)
	if err != nil {
		return 0, err
	}

	e.mu.Lock()
	e.lastSenderID = senderID
	e.hasSenderID = true
	e.mu.Unlock()

	// 3. Copy Payload to user buffer
	if len(payload) > len(p) {
		return 0, errors.New("short buffer")
	}
	copy(p, payload)

	return len(payload), nil
}

// -----------------------------------------------------------------------------

// ReadMessage implementation for Enveloped Connection
func (e *EnvelopedConnection) ReadMessage() ([]byte, error) {
	// 1. Read Raw Packet (Envelope)
	rawBuf, err := e.Conn.ReadMessage()
	if err != nil {
		return nil, err
	}

	// 2. Decapsulate without per-packet synthetic Cap'n Proto HelloMsg allocation
	payload, senderID, err := e.Proto.DecapsulateSender(rawBuf)
	if err != nil {
		return nil, err
	}

	e.mu.Lock()
	e.lastSenderID = senderID
	e.hasSenderID = true
	e.mu.Unlock()

	return payload, nil
}

// -----------------------------------------------------------------------------

// LastSenderID returns the claimed UDP sender identifier of the most recently received packet.
func (e *EnvelopedConnection) LastSenderID() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.hasSenderID {
		return e.lastSenderID
	}
	if e.LastIdentity != nil {
		name, _ := e.LastIdentity.FromName()
		return name
	}
	return ""
}

// -----------------------------------------------------------------------------

// GetLastIdentity returns the sender identity of the last decapsulated packet in a thread-safe manner,
// lazily materializing and caching the minimal Cap'n Proto HelloMsg only when requested.
func (e *EnvelopedConnection) GetLastIdentity() *schemas.HelloMsg {
	e.mu.RLock()
	if !e.hasSenderID {
		id := e.LastIdentity
		e.mu.RUnlock()
		return id
	}
	if e.LastIdentity != nil && e.cachedForSender == e.lastSenderID {
		id := e.LastIdentity
		e.mu.RUnlock()
		return id
	}
	sender := e.lastSenderID
	e.mu.RUnlock()

	built := protocols.BuildHelloMsgFromSender(sender)
	e.mu.Lock()
	if e.lastSenderID == sender {
		e.LastIdentity = built
		e.cachedForSender = sender
	}
	id := e.LastIdentity
	e.mu.Unlock()
	return id
}

func (e *EnvelopedConnection) Close() error {
	return e.Conn.Close()
}

// -----------------------------------------------------------------------------

// LocalAddr returns the local network address.
func (e *EnvelopedConnection) LocalAddr() net.Addr {
	return e.Conn.LocalAddr()
}

// -----------------------------------------------------------------------------

// RemoteAddr returns the remote network address.
func (e *EnvelopedConnection) RemoteAddr() net.Addr {
	return e.Conn.RemoteAddr()
}

// -----------------------------------------------------------------------------

func (e *EnvelopedConnection) SetDeadline(t time.Time) error {
	return e.Conn.SetDeadline(t)
}

// -----------------------------------------------------------------------------

func (e *EnvelopedConnection) SetReadDeadline(t time.Time) error {
	return e.Conn.SetReadDeadline(t)
}

// -----------------------------------------------------------------------------

func (e *EnvelopedConnection) SetWriteDeadline(t time.Time) error {
	return e.Conn.SetWriteDeadline(t)
}

func (e *EnvelopedConnection) SetIdleTimeout(d time.Duration) error {
	return e.Conn.SetIdleTimeout(d)
}

// -----------------------------------------------------------------------------
