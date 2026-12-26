package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Decorates a TransportConnection to cache the authenticated peer HelloMsg identity
// established during initial TCP/TLS/SHM handshake negotiation.
//
// DATA FLOW:
// 1. Input: Underlying TransportConnection and unmarshaled Cap'n Proto HelloMsg.
// 2. Logic: Embeds the transport connection while preserving verified peer metadata.
// 3. Output: Readily accessible peer identity via safesocket.GetIdentity.
//
// KEY PARAMETERS:
// - Identity: Verified Cap'n Proto HelloMsg identity struct.
// =============================================================================

import (
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/schemas"
)

// HandshakeConnection wraps a transport and exposes the initial handshake identity
// alongside its cryptographic PeerVerification state.
// It implements interfaces.TransportConnection by embedding the underlying connection.
type HandshakeConnection struct {
	interfaces.TransportConnection
	Identity     *schemas.HelloMsg
	Verification models.PeerVerification
}

// -----------------------------------------------------------------------------

// Ensure HandshakeConnection implements TransportConnection
var _ interfaces.TransportConnection = (*HandshakeConnection)(nil)

// -----------------------------------------------------------------------------

func NewHandshakeConnection(conn interfaces.TransportConnection, identity *schemas.HelloMsg) *HandshakeConnection {
	claimed := ""
	if identity != nil {
		claimed, _ = identity.FromName()
	}
	level := models.PeerAuthNone
	if claimed != "" {
		level = models.PeerAuthClaimed
	}
	return &HandshakeConnection{
		TransportConnection: conn,
		Identity:            identity,
		Verification: models.PeerVerification{
			Level:       level,
			ClaimedName: claimed,
		},
	}
}

// -----------------------------------------------------------------------------

// NewVerifiedHandshakeConnection constructs a HandshakeConnection carrying an explicit PeerVerification summary.
func NewVerifiedHandshakeConnection(conn interfaces.TransportConnection, identity *schemas.HelloMsg, verification models.PeerVerification) *HandshakeConnection {
	return &HandshakeConnection{
		TransportConnection: conn,
		Identity:            identity,
		Verification:        verification,
	}
}

// -----------------------------------------------------------------------------

func (h *HandshakeConnection) ReadMessageBounded(maxBytes int) ([]byte, error) {
	if bounded, ok := h.TransportConnection.(interfaces.BoundedMessageReader); ok {
		return bounded.ReadMessageBounded(maxBytes)
	}
	return h.TransportConnection.ReadMessage()
}

// -----------------------------------------------------------------------------

func (h *HandshakeConnection) SetIdleTimeout(d time.Duration) error {
	return h.TransportConnection.SetIdleTimeout(d)
}
