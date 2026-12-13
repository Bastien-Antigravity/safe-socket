package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Implements the interfaces.ClientSocket and interfaces.Socket contracts for
// client-side transport management, TLS/TCP/UDP/SHM setup, protocol handshakes,
// and thread-safe data sending and receiving.
//
// DATA FLOW:
// 1. Input: Target endpoint address, SocketProfile, and SocketConfig.
// 2. Logic: Dials transport once, runs protocol handshake, decorates with heartbeat
//    and reliability wrappers, and manages I/O. (Retries belong in conn_manager.)
// 3. Output: Transmits and receives framed payloads across established streams.
//
// KEY PARAMETERS:
// - Profile: Socket profile configuring transport type and handshake protocol.
// - Config: Client configuration specifying timeouts, deadlines, and certificates.
// =============================================================================

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/protocols"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

type clientState uint8

const (
	stateClosed clientState = iota
	stateOpening
	stateOpen
	stateClosing
)

// SocketClient implements interfaces.ClientSocket and interfaces.Socket for Client-side operations.
// It enforces a deterministic CLOSED -> OPENING -> OPEN -> CLOSING -> CLOSED lifecycle under mu
// while keeping steady-state Send/Write/Read/Receive lock-free via atomic.Pointer.
// Server-side methods (Listen, Accept) will return errors.
type SocketClient struct {
	Profile         interfaces.SocketProfile
	Config          models.SocketConfig
	Logger          interfaces.Logger
	activeTransport atomic.Pointer[interfaces.TransportConnection]
	mu              sync.Mutex
	state           clientState
	dialCancel      context.CancelFunc
	closeDone       chan struct{}
}

// -----------------------------------------------------------------------------

func NewSocketClient(p interfaces.SocketProfile, c models.SocketConfig) *SocketClient {
	return &SocketClient{
		Profile: p,
		Config:  c,
		Logger:  interfaces.EnsureSafeLogger(nil),
	}
}

// -----------------------------------------------------------------------------

// Open establishes a single connection attempt using the configured transport and protocol.
// Concurrent Open() calls fail fast; Close() invoked mid-Open cancels the dial context and
// tears down any late connection before returning.
func (c *SocketClient) Open() error {
	c.mu.Lock()
	if c.state != stateClosed {
		c.mu.Unlock()
		return errors.New("socket already open")
	}
	profile := c.Profile
	cfg := c.Config
	dialCtx, dialCancel := context.WithCancel(context.Background())
	c.state = stateOpening
	c.dialCancel = dialCancel
	c.mu.Unlock()

	conn, err := c.openTransport(dialCtx, profile, cfg)

	c.mu.Lock()
	c.dialCancel = nil
	dialCancel()

	if err != nil {
		closeDone := c.closeDone
		c.state = stateClosed
		c.closeDone = nil
		c.mu.Unlock()
		if closeDone != nil {
			close(closeDone)
		}
		return err
	}

	if c.state == stateClosing {
		closeDone := c.closeDone
		c.state = stateClosed
		c.closeDone = nil
		c.mu.Unlock()
		_ = conn.Close()
		if closeDone != nil {
			close(closeDone)
		}
		return errors.New("socket closed during open")
	}

	c.activeTransport.Store(&conn)
	c.state = stateOpen
	c.mu.Unlock()
	return nil
}

func (c *SocketClient) openTransport(ctx context.Context, profile interfaces.SocketProfile, cfg models.SocketConfig) (interfaces.TransportConnection, error) {
	if profile == nil {
		return nil, errors.New("socket profile is required")
	}

	var conn interfaces.TransportConnection
	var err error

	profileName := profile.GetName()
	addr := profile.GetAddress()
	transport := profile.GetTransport()
	isLocal := transport == interfaces.TransportShm || utils.GetMachineDetector().IsLocalAddress(addr)

	resolved := models.ResolveRuntimeConfig(
		string(transport),
		"client",
		profile.GetConnectTimeout(),
		isLocal,
		models.IsDockerRuntime(),
		cfg,
	)

	switch transport {
	case interfaces.TransportTLS:
		tlsMode, modeErr := utils.ValidateTLSMode(cfg.TLSMode)
		if modeErr != nil {
			return nil, modeErr
		}
		utils.ResolveDefaultTLSFiles(profileName, &cfg)

		certTrimmed := strings.TrimSpace(cfg.CertFile)
		keyTrimmed := strings.TrimSpace(cfg.KeyFile)
		caTrimmed := strings.TrimSpace(cfg.CAFile)
		certExists := utils.FileExists(certTrimmed)
		keyExists := utils.FileExists(keyTrimmed)
		caExists := utils.FileExists(caTrimmed)

		if (certTrimmed != "" || keyTrimmed != "") && (certExists != keyExists) {
			return nil, fmt.Errorf("partial client TLS credentials: both certFile and keyFile must exist (%s, %s)", certTrimmed, keyTrimmed)
		}

		missingAllCreds := !caExists && !certExists && !cfg.InsecureSkipVerify
		if missingAllCreds {
			if cfg.IsAutoProfile && (tlsMode == "auto" || tlsMode == "remote_only") && isLocal {
				// Same-machine unprovisioned dev fallback: plaintext permitted strictly for local peers.
				conn, err = transports.ConnectContext(ctx, addr, resolved.ConnectTimeout)
			} else if !isLocal && tlsMode != "disabled" {
				return nil, fmt.Errorf("%w: target %s in mode %q", utils.ErrTLSCredentialsRequired, addr, tlsMode)
			} else {
				conn, err = transports.ConnectTLSContext(ctx, addr, resolved.ConnectTimeout, cfg.CertFile, cfg.KeyFile, cfg.CAFile, cfg.ServerName, cfg.InsecureSkipVerify)
			}
		} else {
			conn, err = transports.ConnectTLSContext(ctx, addr, resolved.ConnectTimeout, cfg.CertFile, cfg.KeyFile, cfg.CAFile, cfg.ServerName, cfg.InsecureSkipVerify)
		}
	case interfaces.TransportFramedTCP:
		conn, err = transports.ConnectContext(ctx, addr, resolved.ConnectTimeout)
	case interfaces.TransportShm:
		conn, err = transports.ConnectShmWithPerm(addr, resolved.ConnectTimeout, cfg.ShmPerm)
	case interfaces.TransportUDP:
		conn, err = transports.ConnectUDP(addr, resolved.ConnectTimeout)
	default:
		return nil, errors.New("unsupported transport type")
	}

	if err != nil {
		return nil, err
	}

	// Apply runtime idle timeout after dial (preserving connectTimeout for the dial itself)
	_ = conn.SetIdleTimeout(resolved.IdleTimeout)

	// Apply Reliability Layer if requested (UDP only)
	if cfg.Reliable && transport == interfaces.TransportUDP {
		conn = NewReliableConnection(conn)
	}

	// Encapsulation / Handshake Logic
	if transport == interfaces.TransportUDP && profile.GetProtocol() == interfaces.ProtocolHello {
		conn = NewEnvelopedConnection(conn, profile, cfg)
	} else if profile.GetProtocol() != "" && profile.GetProtocol() != interfaces.ProtocolNone {
		proto := protocols.NewHelloProtocol()
		if err := proto.Initiate(conn, profile, cfg); err != nil {
			_ = conn.Close()
			return nil, err
		}
	}

	if resolved.AdjustedUnsafeHeartbeat {
		c.Logger.Warning(fmt.Sprintf("User HeartbeatInterval (%v) is too close to IdleTimeout (%v). Adjusting to safety ratio: %v",
			resolved.RequestedHeartbeat, resolved.IdleTimeout, resolved.HeartbeatInterval))
	}

	hbConn := NewHeartbeatConnection(conn, resolved.HeartbeatInterval)
	hbConn.setMinThreshold(resolved.MinHeartbeatThreshold)
	trackedConn := WrapConnectionWithTelemetry(
		hbConn,
		"client",
		string(transport),
		profileName,
		"",
		"",
		addr,
	)

	return trackedConn, nil
}

// -----------------------------------------------------------------------------

// Send writes the raw data to the transport.
func (c *SocketClient) Send(data []byte) error {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return errors.New("socket not open")
	}
	_, err := (*trPtr).Write(data)
	return err
}

// Write implements the io.Writer interface in logger.
func (c *SocketClient) Write(data []byte) (int, error) {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return 0, errors.New("socket not open")
	}
	return (*trPtr).Write(data)
}

// -----------------------------------------------------------------------------

// Receive reads from the transport into a newly allocated buffer.
// It returns the data read and any error encountered.
func (c *SocketClient) Receive() ([]byte, error) {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return nil, errors.New("socket not open")
	}
	return (*trPtr).ReadMessage()
}

// ReadMessage aliases Receive to satisfy interfaces.ClientSocket and mirror TransportConnection.
func (c *SocketClient) ReadMessage() ([]byte, error) {
	return c.Receive()
}

// ReadMessageBounded reads a complete frame bounded by maxBytes before allocation where supported.
func (c *SocketClient) ReadMessageBounded(maxBytes int) ([]byte, error) {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return nil, errors.New("socket not open")
	}
	if bounded, ok := (*trPtr).(interfaces.BoundedMessageReader); ok {
		return bounded.ReadMessageBounded(maxBytes)
	}
	return (*trPtr).ReadMessage()
}

// Read reads from the transport into the provided buffer (io.Reader compliance).
func (c *SocketClient) Read(p []byte) (int, error) {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return 0, errors.New("socket not open")
	}
	return (*trPtr).Read(p)
}

// -----------------------------------------------------------------------------

func (c *SocketClient) Close() error {
	c.mu.Lock()
	switch c.state {
	case stateClosed:
		c.mu.Unlock()
		return nil
	case stateOpening:
		c.state = stateClosing
		if c.closeDone == nil {
			c.closeDone = make(chan struct{})
		}
		waitCh := c.closeDone
		cancel := c.dialCancel
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		<-waitCh
		return nil
	case stateClosing:
		waitCh := c.closeDone
		c.mu.Unlock()
		if waitCh != nil {
			<-waitCh
		}
		return nil
	default:
		// stateOpen
		c.state = stateClosing
		closeDone := make(chan struct{})
		c.closeDone = closeDone
		trPtr := c.activeTransport.Swap(nil)
		c.mu.Unlock()

		var err error
		if trPtr != nil {
			err = (*trPtr).Close()
		}

		c.mu.Lock()
		c.state = stateClosed
		c.closeDone = nil
		c.mu.Unlock()
		close(closeDone)
		return err
	}
}

// -----------------------------------------------------------------------------

// SetDeadline sets the read and write deadlines associated with the connection.
func (c *SocketClient) SetDeadline(t time.Time) error {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return errors.New("socket not open")
	}
	return (*trPtr).SetDeadline(t)
}

// -----------------------------------------------------------------------------

// SetReadDeadline sets the deadline for future Read calls.
func (c *SocketClient) SetReadDeadline(t time.Time) error {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return errors.New("socket not open")
	}
	return (*trPtr).SetReadDeadline(t)
}

// -----------------------------------------------------------------------------

// SetWriteDeadline sets the deadline for future Write calls.
func (c *SocketClient) SetWriteDeadline(t time.Time) error {
	trPtr := c.activeTransport.Load()
	if trPtr == nil {
		return errors.New("socket not open")
	}
	return (*trPtr).SetWriteDeadline(t)
}

// -----------------------------------------------------------------------------

// SetIdleTimeout updates the internal idle timeout and refreshes the current deadline.
func (c *SocketClient) SetIdleTimeout(d time.Duration) error {
	c.mu.Lock()
	c.Config.Deadline = d
	c.Config.DisableTimeout = d <= 0
	trPtr := c.activeTransport.Load()
	c.mu.Unlock()

	if trPtr != nil {
		return (*trPtr).SetIdleTimeout(d)
	}
	return nil
}

// -----------------------------------------------------------------------------

// Bind logger to safe-socket
func (c *SocketClient) SetLogger(logger interfaces.Logger) {
	c.Logger = interfaces.EnsureSafeLogger(logger)
}

// -----------------------------------------------------------------------------
// Server Methods (Not Supported for Client)
// -----------------------------------------------------------------------------

func (c *SocketClient) Listen() error {
	return errors.New("method Listen not supported for Client socket")
}

func (c *SocketClient) Accept() (interfaces.TransportConnection, error) {
	return nil, errors.New("method Accept not supported for Client socket")
}
