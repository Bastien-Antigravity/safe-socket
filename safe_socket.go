package safesocket

// =============================================================================
// ESSENTIAL PROCESS:
// Serves as the primary public entrypoint and package facade for safe-socket,
// exposing zero-boilerplate socket creation and peer identity inspection helpers.
//
// DATA FLOW:
// 1. Input: Profile names, target network addresses, and SocketConfig models.
// 2. Logic: Delegates instantiation to factory.Create and extracts Cap'n Proto
//    identities across nested transport decorators (heartbeat, handshake, envelope).
// 3. Output: Initialized Socket interfaces ready for immediate network I/O.
//
// KEY PARAMETERS:
// - profileName: Target transport and protocol identifier (e.g. tcp-hello, shm).
// - address: Target network endpoint IP:Port or SHM filesystem path.
// =============================================================================

import (
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/facade"
	"github.com/Bastien-Antigravity/safe-socket/src/factory"
	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/schemas"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// Sentinel transport, protocol, and security errors.
var (
	ErrFrameTooLarge          = transports.ErrFrameTooLarge
	ErrDeliveryUnknown        = transports.ErrDeliveryUnknown
	ErrTLSCredentialsRequired = utils.ErrTLSCredentialsRequired
	ErrInvalidTLSMode         = utils.ErrInvalidTLSMode
	ErrDeliveryFailed         = facade.ErrDeliveryFailed
	ErrShmBusy                = transports.ErrShmBusy
)

// WriteDeliveryUnknownError wraps a transport write error when >0 wire bytes were written before failure.
type WriteDeliveryUnknownError = transports.WriteDeliveryUnknownError

// IsDeliveryUnknown reports whether err indicates a partial/uncertain transport write unsafe to replay.
func IsDeliveryUnknown(err error) bool {
	return transports.IsDeliveryUnknown(err)
}

// Peer identity verification level aliases.
type (
	PeerAuthLevel    = models.PeerAuthLevel
	PeerVerification = models.PeerVerification
)

const (
	PeerAuthNone                 = models.PeerAuthNone
	PeerAuthClaimed              = models.PeerAuthClaimed
	PeerAuthTLSVerified          = models.PeerAuthTLSVerified
	PeerAuthServiceAuthenticated = models.PeerAuthServiceAuthenticated
)

// Socket is an alias for the unified Facade to simplify usage.
type Socket = interfaces.Socket

// ClientSocket is the role-segregated client socket interface.
type ClientSocket = interfaces.ClientSocket

// ServerSocket is the role-segregated server listener interface.
type ServerSocket = interfaces.ServerSocket

// Identity is an alias for the HelloMsg schema to simplify usage.
type Identity = schemas.HelloMsg

// Logger is an alias for the canonical 11-level non-owning logging contract.
type Logger = interfaces.Logger

// NoOpLogger is a silent discard logger conforming to Logger.
type NoOpLogger = interfaces.NoOpLogger

// EnsureSafeLogger returns a zero-allocation NoOpLogger singleton if l is nil.
func EnsureSafeLogger(l Logger) Logger {
	return interfaces.EnsureSafeLogger(l)
}

// SocketType aliases removed to simplify API. Use "client" or "server" strings.

// -----------------------------------------------------------------------------

// Create creates a new safe-socket connection using a named profile.
//
// Parameters:
//   - profileName: "tcp", "tcp-hello", "tls", "tls-hello", "udp", "udp-hello", "shm", "shm-hello"
//   - address: destination address ("IP:Port" or "FilePath" for SHM)
//   - publicIP: your public IP (Optional, resolved from environment/system if empty)
//   - socketType: "client" or "server"
//   - autoConnect: if true, immediately calls Open() / Listen()
func Create(profileName, address, publicIP string, socketType string, autoConnect bool) (Socket, error) {
	// We delegate to the factory
	return factory.Create(profileName, address, publicIP, socketType, autoConnect)
}

// CreateWithConfig creates a new socket with full configuration control.
// Use this to set Deadlines or other advanced config options.
func CreateWithConfig(profileName, address string, config models.SocketConfig, socketType string, autoConnect bool) (Socket, error) {
	return factory.CreateWithConfig(profileName, address, config, socketType, autoConnect)
}

// CreateClient creates a role-segregated ClientSocket using hybrid defaults.
func CreateClient(profileName, address, publicIP string, autoConnect bool) (ClientSocket, error) {
	return factory.CreateClient(profileName, address, publicIP, autoConnect)
}

// CreateClientWithConfig creates a role-segregated ClientSocket with explicit configuration.
func CreateClientWithConfig(profileName, address string, config models.SocketConfig, autoConnect bool) (ClientSocket, error) {
	return factory.CreateClientWithConfig(profileName, address, config, autoConnect)
}

// CreateServer creates a role-segregated ServerSocket using hybrid defaults.
func CreateServer(profileName, address, publicIP string, autoConnect bool) (ServerSocket, error) {
	return factory.CreateServer(profileName, address, publicIP, autoConnect)
}

// CreateServerWithConfig creates a role-segregated ServerSocket with explicit configuration.
func CreateServerWithConfig(profileName, address string, config models.SocketConfig, autoConnect bool) (ServerSocket, error) {
	return factory.CreateServerWithConfig(profileName, address, config, autoConnect)
}

// CreateHybrid is a compatibility alias for Create, which applies transport- and
// deployment-mode-aware hybrid timeouts (0 on SHM; 10m/60s local TCP; 3m/30s Docker TCP).
func CreateHybrid(profileName, address, publicIP string, socketType string, autoConnect bool) (Socket, error) {
	return Create(profileName, address, publicIP, socketType, autoConnect)
}

// ResolveHybridTimeouts returns the canonical (Deadline, HeartbeatInterval) pair for a transport & mode.
func ResolveHybridTimeouts(profileName string, socketRole string, isDocker bool) (time.Duration, time.Duration) {
	return models.ResolveHybridTimeouts(profileName, socketRole, isDocker)
}

// -----------------------------------------------------------------------------

// GetIdentity extracts the client identity from a potentially wrapped connection.
// It traverses through Heartbeat, Handshake, or Envelope wrappers to find the HelloMsg.
func GetIdentity(conn interfaces.TransportConnection) *Identity {
	if conn == nil {
		return nil
	}

	// 1. Try HandshakeConnection (TCP/SHM Handshake)
	if hc, ok := conn.(*facade.HandshakeConnection); ok {
		return hc.Identity
	}

	// 2. Try EnvelopedConnection (UDP Stateless Identity)
	if ec, ok := conn.(*facade.EnvelopedConnection); ok {
		return ec.GetLastIdentity()
	}

	// 3. Try peeling Heartbeat wrapper
	if hb, ok := conn.(*facade.HeartbeatConnection); ok {
		return GetIdentity(hb.TransportConnection)
	}

	// 4. Try peeling TelemetryConnection wrapper
	if tc, ok := conn.(*facade.TelemetryConnection); ok {
		return GetIdentity(tc.TransportConnection)
	}

	// 5. Try peeling ReliableConnection wrapper
	if rc, ok := conn.(*facade.ReliableConnection); ok {
		return GetIdentity(rc.TransportConnection)
	}

	return nil
}

// -----------------------------------------------------------------------------

// GetPeerVerification extracts the explicit cryptographic verification state (claimed vs mTLS verified)
// from a potentially wrapped connection. UDP envelopes are always reported as PeerAuthClaimed.
func GetPeerVerification(conn interfaces.TransportConnection) (PeerVerification, bool) {
	if conn == nil {
		return PeerVerification{}, false
	}

	if hc, ok := conn.(*facade.HandshakeConnection); ok {
		return hc.Verification, true
	}

	if ec, ok := conn.(*facade.EnvelopedConnection); ok {
		claimed := ec.LastSenderID()
		level := PeerAuthNone
		if claimed != "" {
			level = PeerAuthClaimed
		}
		return PeerVerification{
			Level:       level,
			ClaimedName: claimed,
			IsTLS:       false,
		}, true
	}

	if hb, ok := conn.(*facade.HeartbeatConnection); ok {
		return GetPeerVerification(hb.TransportConnection)
	}

	if tc, ok := conn.(*facade.TelemetryConnection); ok {
		return GetPeerVerification(tc.TransportConnection)
	}

	if rc, ok := conn.(*facade.ReliableConnection); ok {
		return GetPeerVerification(rc.TransportConnection)
	}

	return PeerVerification{}, false
}

// -----------------------------------------------------------------------------

// Telemetry Switch & Hook Exports (Lock-Free Atomic)

type (
	TelemetryEvent     = facade.TelemetryEvent
	TelemetryEventType = facade.TelemetryEventType
	TelemetryHookFunc  = facade.TelemetryHookFunc
)

const (
	TelemetryEventConnect    = facade.TelemetryEventConnect
	TelemetryEventAccept     = facade.TelemetryEventAccept
	TelemetryEventRead       = facade.TelemetryEventRead
	TelemetryEventWrite      = facade.TelemetryEventWrite
	TelemetryEventDisconnect = facade.TelemetryEventDisconnect
)

// SetTelemetryEnabled atomically enables or disables real-time connection tracking across safe-socket.
func SetTelemetryEnabled(enabled bool) {
	facade.SetTelemetryEnabled(enabled)
}

// IsTelemetryEnabled atomically returns whether real-time connection tracking is active.
func IsTelemetryEnabled() bool {
	return facade.IsTelemetryEnabled()
}

// SetTelemetryHook atomically registers or clears the non-blocking telemetry callback.
func SetTelemetryHook(fn TelemetryHookFunc) {
	facade.SetTelemetryHook(fn)
}

// WrapConnectionWithTelemetry returns the raw connection if telemetry is disabled,
// or wraps it with TelemetryConnection if telemetry is enabled.
func WrapConnectionWithTelemetry(
	conn interfaces.TransportConnection,
	role string,
	transport string,
	profileName string,
	peerName string,
	localAddr string,
	remoteAddr string,
) interfaces.TransportConnection {
	return facade.WrapConnectionWithTelemetry(conn, role, transport, profileName, peerName, localAddr, remoteAddr)
}

// FlushTelemetry waits for all queued telemetry events to be dispatched or timeout.
func FlushTelemetry(timeout time.Duration) bool {
	return facade.FlushTelemetry(timeout)
}

// DroppedTelemetryEvents returns the count of dropped events due to buffer saturation.
func DroppedTelemetryEvents() uint64 {
	return facade.DroppedTelemetryEvents()
}

// ProcessedTelemetryEvents returns the count of telemetry events completed by the hook callback.
func ProcessedTelemetryEvents() uint64 {
	return facade.ProcessedTelemetryEvents()
}

// -----------------------------------------------------------------------------

// Expose other useful types if necessary
type (
	SocketConfig  = models.SocketConfig
	SocketProfile = interfaces.SocketProfile
	TransportType = interfaces.TransportType
	ProtocolType  = interfaces.ProtocolType
)

// -----------------------------------------------------------------------------

// Explicitly export Transport/Protocol constants via variables or just let users import interfaces?
// For a simple lib, letting them import "https://github.com/Bastien-Antigravity/safe-socket/src/interfaces" is okay,
// but aliasing commonly used ones is nicer.

const (
	TransportFramedTCP = interfaces.TransportFramedTCP
	TransportTLS       = interfaces.TransportTLS
	TransportAutoTLS   = interfaces.TransportAutoTLS
	TransportUDP       = interfaces.TransportUDP
	TransportSHM       = interfaces.TransportShm
)
