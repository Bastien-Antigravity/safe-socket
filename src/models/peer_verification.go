package models

// =============================================================================
// ESSENTIAL PROCESS:
// Defines cryptographic peer identity verification levels and inspection metadata
// separating unauthenticated claimed HelloMsg names from verified mTLS X.509
// CommonName / SPIFFE URI SAN service identities.
//
// DATA FLOW:
// 1. Input: Completed transport TLS state and HelloMsg / UDP PacketEnvelope metadata.
// 2. Logic: Assigns an explicit PeerAuthLevel during SocketServer.Accept or UDP read.
// 3. Output: Structured PeerVerification returned via safesocket.GetPeerVerification.
//
// KEY PARAMETERS:
// - PeerAuthLevel: Ordered trust level (none, claimed, tls_verified, service_authenticated).
// - PeerVerification: Immutable peer authentication summary attached to connections.
// =============================================================================

// PeerAuthLevel describes the cryptographic trust level of a peer's identity.
type PeerAuthLevel uint8

const (
	// PeerAuthNone indicates no identity metadata is present on the connection.
	PeerAuthNone PeerAuthLevel = iota
	// PeerAuthClaimed indicates an unverified identity declared in HelloMsg or UDP PacketEnvelope.
	PeerAuthClaimed
	// PeerAuthTLSVerified indicates a verified TLS certificate chain without service-name binding.
	PeerAuthTLSVerified
	// PeerAuthServiceAuthenticated indicates an mTLS client certificate whose verified CN/SPIFFE
	// URI SAN cryptographically matches the declared HelloMsg.FromName.
	PeerAuthServiceAuthenticated
)

// -----------------------------------------------------------------------------

// String returns a human-readable identifier for the PeerAuthLevel.
func (l PeerAuthLevel) String() string {
	switch l {
	case PeerAuthClaimed:
		return "claimed"
	case PeerAuthTLSVerified:
		return "tls_verified"
	case PeerAuthServiceAuthenticated:
		return "service_authenticated"
	default:
		return "none"
	}
}

// -----------------------------------------------------------------------------

// PeerVerification captures both claimed and cryptographically verified peer identity metadata.
type PeerVerification struct {
	Level         PeerAuthLevel
	ClaimedName   string
	VerifiedNames []string
	IsTLS         bool
	IsLocal       bool
}

// -----------------------------------------------------------------------------

// IsAuthenticated reports whether the peer's service identity was cryptographically verified via mTLS.
func (v PeerVerification) IsAuthenticated() bool {
	return v.Level == PeerAuthServiceAuthenticated
}
