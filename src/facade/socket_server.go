package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Implements the interfaces.Socket interface for server-side lifecycle management,
// handling transport listening, connection tracking, handshakes, and graceful draining.
//
// DATA FLOW:
// 1. Input: Incoming network transport connections from TransportListener.
// 2. Logic: Enforces handshakes, tracks active connections, monitors idle timeouts,
//    and coordinates timeout-guarded synchronous shutdown.
// 3. Output: Accepted TransportConnection streams wrapped with protocol facades.
//
// KEY PARAMETERS:
// - Profile: Socket profile specifying transport protocol and bind address.
// - Config: Socket configuration providing deadlines and security credentials.
// =============================================================================

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"sync"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/protocols"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// -----------------------------------------------------------------------------

// SocketServer implements the interfaces.Socket interface for Server-side operations.
// It handles listening for connections (Listen) and accepting them (Accept).
// It also executes the handshake protocol (if configured) during Accept.
// Client-side methods (Open, Send, Receive) will return errors, as the Server itself
// does not send/receive data directly; the *accepted connection* does.
type SocketServer struct {
	Profile     interfaces.SocketProfile
	Config      models.SocketConfig
	listener    interfaces.TransportListener
	Logger      interfaces.Logger
	wg          sync.WaitGroup
	mu          sync.RWMutex
	activeConns map[*trackingConnection]struct{}
	connMu      sync.Mutex
}

// -----------------------------------------------------------------------------

// NewSocketServer creates a new instance of SocketServer.
func NewSocketServer(p interfaces.SocketProfile, config models.SocketConfig) *SocketServer {
	return &SocketServer{
		Profile:     p,
		Config:      config,
		Logger:      interfaces.EnsureSafeLogger(nil),
		activeConns: make(map[*trackingConnection]struct{}),
	}
}

// -----------------------------------------------------------------------------

// Listen starts listening on the address specified by the profile.
func (s *SocketServer) Listen() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.listener != nil {
		return errors.New("server already listening")
	}

	var ln interfaces.TransportListener
	var err error

	timeout := time.Duration(s.Profile.GetConnectTimeout()) * time.Millisecond

	switch s.Profile.GetTransport() {
	case interfaces.TransportAutoTLS:
		utils.ResolveDefaultTLSFiles(s.Profile.GetName(), &s.Config)
		ln, err = transports.ListenAutoTLS(
			s.Profile.GetAddress(),
			timeout,
			s.Config.TLSMode,
			s.Config.CertFile,
			s.Config.KeyFile,
			s.Config.CAFile,
			s.Config.VerifyClient,
		)
	case interfaces.TransportTLS:
		utils.ResolveDefaultTLSFiles(s.Profile.GetName(), &s.Config)
		ln, err = transports.ListenTLS(s.Profile.GetAddress(), timeout, s.Config.CertFile, s.Config.KeyFile, s.Config.CAFile)
	case interfaces.TransportFramedTCP:
		ln, err = transports.Listen(s.Profile.GetAddress(), timeout)
	case interfaces.TransportUDP:
		ln, err = transports.ListenUDP(s.Profile.GetAddress(), timeout)
	case interfaces.TransportShm:
		ln, err = transports.ListenShm(s.Profile.GetAddress(), timeout)
	default:
		return errors.New("unsupported transport type for listening")
	}

	if err != nil {
		return err
	}

	s.listener = ln
	return nil
}

// -----------------------------------------------------------------------------

// Accept accepts a new connection and performs the handshake if defined.
func (s *SocketServer) Accept() (interfaces.TransportConnection, error) {
	for {
		s.mu.RLock()
		ln := s.listener
		s.mu.RUnlock()

		if ln == nil {
			return nil, errors.New("server not listening")
		}

		// 1. Accept raw transport connection
		conn, err := ln.Accept()
		if err != nil {
			return nil, err
		}

		// 1a. Track connection for synchronous shutdown
		s.mu.RLock()
		if s.listener == nil {
			s.mu.RUnlock()
			_ = conn.Close()
			return nil, errors.New("server closed")
		}
		s.wg.Add(1)
		s.mu.RUnlock()

		tracker := &trackingConnection{
			TransportConnection: conn,
		}
		tracker.onClose = func() {
			s.connMu.Lock()
			delete(s.activeConns, tracker)
			s.connMu.Unlock()
			s.wg.Done()
		}
		s.connMu.Lock()
		if s.activeConns == nil {
			s.activeConns = make(map[*trackingConnection]struct{})
		}
		s.activeConns[tracker] = struct{}{}
		s.connMu.Unlock()

		conn = tracker

		// 1b. Resolve Pre-Handshake vs. Post-Handshake Timeouts
		s.mu.RLock()
		cfgDeadline := s.Config.Deadline
		cfgDisableTimeout := s.Config.DisableTimeout
		cfgHeartbeat := s.Config.HeartbeatInterval
		cfgHandshakeTimeout := s.Config.HandshakeTimeout
		s.mu.RUnlock()

		handshakeTimeout := time.Duration(s.Profile.GetConnectTimeout()) * time.Millisecond
		if cfgHandshakeTimeout > 0 {
			handshakeTimeout = cfgHandshakeTimeout
		}

		idleTimeout := handshakeTimeout
		if cfgDisableTimeout || cfgDeadline < 0 {
			idleTimeout = 0
		} else if cfgDeadline > 0 {
			idleTimeout = cfgDeadline
		}

		// 1c. Apply Reliability Layer if requested (UDP only)
		if s.Config.Reliable && s.Profile.GetTransport() == interfaces.TransportUDP {
			conn = NewReliableConnection(conn)
		}

		// 2. Encapsulation / Handshake Logic
		var peerName string
		// Case A: UDP + Hello (Stateless Envelope)
		if s.Profile.GetTransport() == interfaces.TransportUDP &&
			s.Profile.GetProtocol() == interfaces.ProtocolHello {

			_ = conn.SetIdleTimeout(idleTimeout)
			// Wrap connection to handle Per-Packet Decapsulation
			config := models.SocketConfig{} // Server doesn't usually use config for receiving, but wrapper needs it struct
			conn = NewEnvelopedConnection(conn, s.Profile, config)

		} else if s.Profile.GetProtocol() != "" && s.Profile.GetProtocol() != interfaces.ProtocolNone {
			// Case B: Connection-Oriented (TCP/TLS/SHM) + Hello
			// Enforce strict HandshakeTimeout during WaitInitiation to prevent Slow-Loris stalls.
			_ = conn.SetIdleTimeout(handshakeTimeout)

			proto := protocols.NewHelloProtocol()
			helloMsg, err := proto.WaitInitiation(conn)
			if err != nil {
				_ = conn.Close()
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					// Client closed connection before handshake (e.g. TCP health check, port scan, probe)
					s.Logger.Debug(fmt.Sprintf("Inbound client disconnected before handshake: %v", err))
					continue
				}
				// Protocol decoding, timeout, or schema validation failure from an active client
				s.Logger.Warning(fmt.Sprintf("Inbound client handshake failed: %v", err))
				return nil, fmt.Errorf("inbound client handshake failed: %w", err)
			}

			// Handshake succeeded: upgrade connection to the post-handshake runtime idleTimeout.
			_ = conn.SetIdleTimeout(idleTimeout)

			if helloMsg != nil {
				peerName, _ = helloMsg.FromName()
			}

			// Cryptographically bind HelloMsg.FromName to verified mTLS peer certificate identity (CN / SPIFFE URI SAN).
			if tcpSock := extractFramedTCPSocket(conn); tcpSock != nil && tcpSock.IsTLS && len(tcpSock.VerifiedPeerNames) > 0 {
				if !utils.MatchesVerifiedIdentity(peerName, tcpSock.VerifiedPeerNames) {
					_ = conn.Close()
					s.Logger.Warning(fmt.Sprintf("Inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", peerName, tcpSock.VerifiedPeerNames))
					return nil, fmt.Errorf("inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", peerName, tcpSock.VerifiedPeerNames)
				}
			}

			// Wrap with identity
			conn = NewHandshakeConnection(conn, helloMsg)
		} else {
			_ = conn.SetIdleTimeout(idleTimeout)
		}

		// 3. Server Heartbeat Policy & Safety Ratio
		// Servers do NOT spawn outbound heartbeat tickers unless explicitly requested (> 0),
		// preventing traffic storms and buffer stalls on unidirectional client streams.
		heartbeatInterval := cfgHeartbeat
		if heartbeatInterval <= 0 || idleTimeout == 0 {
			heartbeatInterval = 0
		} else if idleTimeout > 0 && heartbeatInterval < idleTimeout && float64(heartbeatInterval)*2.5 > float64(idleTimeout) {
			// If user provided an unsafe heartbeat (too close to deadline), adjust it
			newHeartbeat := time.Duration(float64(idleTimeout) / 2.5)
			s.Logger.Warning(fmt.Sprintf("User HeartbeatInterval (%v) is too close to IdleTimeout (%v). Adjusting to safety ratio: %v",
				heartbeatInterval, idleTimeout, newHeartbeat))
			heartbeatInterval = newHeartbeat
		}

		// Threshold Check (Network: 300ms, Local: 150ms, SHM: 50ms)
		threshold := 300 * time.Millisecond // Default (Networking)
		addr := s.Profile.GetAddress()
		isLocal := utils.GetMachineDetector().IsLocalAddress(addr) || strings.Contains(addr, "localhost")
		isShm := s.Profile.GetTransport() == interfaces.TransportShm

		transportName := "networking"
		if isShm {
			threshold = 50 * time.Millisecond
			transportName = "shared memory"
		} else if isLocal {
			threshold = 150 * time.Millisecond
			transportName = "local"
		}

		profileName := ""
		if s.Profile != nil {
			profileName = s.Profile.GetName()
		}

		// UDP connections on the server are transient single-datagram handles; do not spawn heartbeat tickers for UDP.
		if s.Profile.GetTransport() == interfaces.TransportUDP {
			trackedUDP := WrapConnectionWithTelemetry(conn, "server", string(s.Profile.GetTransport()), profileName, peerName, s.Profile.GetAddress(), "")
			tracker.setOuter(trackedUDP)
			return trackedUDP, nil
		}

		if heartbeatInterval > 0 && idleTimeout > 0 && idleTimeout < threshold {
			s.Logger.Info(fmt.Sprintf("Heartbeat disabled: IdleTimeout (%v) is below the threshold for %s transport.", idleTimeout, transportName))
			heartbeatInterval = 0
		}

		hbConn := NewHeartbeatConnection(conn, heartbeatInterval)
		trackedConn := WrapConnectionWithTelemetry(hbConn, "server", string(s.Profile.GetTransport()), profileName, peerName, s.Profile.GetAddress(), "")
		tracker.setOuter(trackedConn)
		return trackedConn, nil
	}
}

// -----------------------------------------------------------------------------

// GetAddr returns the listener's network address, if the server is listening.
func (s *SocketServer) GetAddr() (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.listener == nil {
		return "", errors.New("server not listening")
	}
	addr := s.listener.Addr()
	if addr == nil {
		return "", errors.New("server listener address unavailable")
	}
	return addr.String(), nil
}

// -----------------------------------------------------------------------------

// Close stops the server and waits for active connections to finish within Config.Deadline.
// If connections remain open after the drain timeout, they are force-closed to prevent shutdown hangs.
func (s *SocketServer) Close() error {
	s.mu.Lock()
	ln := s.listener
	s.listener = nil
	drainTimeout := s.Config.Deadline
	s.mu.Unlock()

	if ln == nil {
		return nil
	}

	err := ln.Close()

	waitDone := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(waitDone)
	}()

	if drainTimeout <= 0 || drainTimeout > 5*time.Second {
		drainTimeout = 5 * time.Second
	}

	select {
	case <-waitDone:
		// Clean graceful shutdown completed within deadline
	case <-time.After(drainTimeout):
		// Drain timeout reached: force-close any remaining active connections
		s.connMu.Lock()
		conns := make([]*trackingConnection, 0, len(s.activeConns))
		for c := range s.activeConns {
			conns = append(conns, c)
		}
		s.connMu.Unlock()

		for _, c := range conns {
			_ = c.closeOuter()
		}

		// Wait briefly for wg to drain now that connections are closed
		select {
		case <-waitDone:
		case <-time.After(1 * time.Second):
			// Failsafe
		}
	}

	return err
}

// trackingConnection wraps a TransportConnection to signal when it's closed.
type trackingConnection struct {
	interfaces.TransportConnection
	outerMu   sync.Mutex
	outerConn interfaces.TransportConnection
	onClose   func()
	once      sync.Once
}

func (c *trackingConnection) setOuter(outer interfaces.TransportConnection) {
	c.outerMu.Lock()
	c.outerConn = outer
	c.outerMu.Unlock()
}

func (c *trackingConnection) closeOuter() error {
	c.outerMu.Lock()
	outer := c.outerConn
	c.outerMu.Unlock()
	if outer != nil && outer != c {
		return outer.Close()
	}
	return c.Close()
}

func (c *trackingConnection) Close() error {
	var err error
	c.once.Do(func() {
		err = c.TransportConnection.Close()
		c.onClose()
	})
	return err
}

// -----------------------------------------------------------------------------

func extractFramedTCPSocket(conn interfaces.TransportConnection) *transports.FramedTCPSocket {
	for conn != nil {
		if framed, ok := conn.(*transports.FramedTCPSocket); ok {
			return framed
		}
		if tracked, ok := conn.(*trackingConnection); ok {
			conn = tracked.TransportConnection
			continue
		}
		if hs, ok := conn.(*HandshakeConnection); ok {
			conn = hs.TransportConnection
			continue
		}
		if hb, ok := conn.(*HeartbeatConnection); ok {
			conn = hb.TransportConnection
			continue
		}
		if tel, ok := conn.(*TelemetryConnection); ok {
			conn = tel.TransportConnection
			continue
		}
		return nil
	}
	return nil
}

// -----------------------------------------------------------------------------

// Bind logger to safe-socket
func (s *SocketServer) SetLogger(logger interfaces.Logger) {
	s.Logger = interfaces.EnsureSafeLogger(logger)
}

// -----------------------------------------------------------------------------
// Client Methods (Not Supported for Server)
// -----------------------------------------------------------------------------

func (s *SocketServer) Open() error {
	return errors.New("method Open not supported for Server socket")
}

func (s *SocketServer) Send(data []byte) error {
	return errors.New("method Send not supported for Server socket")
}

func (s *SocketServer) Write(data []byte) (int, error) {
	return 0, errors.New("method Write not supported for Server socket")
}

func (s *SocketServer) Receive() ([]byte, error) {
	return nil, errors.New("method Receive not supported for Server socket")
}

func (s *SocketServer) Read(p []byte) (int, error) {
	return 0, errors.New("method Read not supported for Server socket")
}

func (s *SocketServer) SetDeadline(t time.Time) error {
	return errors.New("method SetDeadline not supported for Server listener (use Config.Deadline for accepted conns)")
}

func (s *SocketServer) SetReadDeadline(t time.Time) error {
	return errors.New("method SetReadDeadline not supported for Server listener")
}

func (s *SocketServer) SetWriteDeadline(t time.Time) error {
	return errors.New("method SetWriteDeadline not supported for Server listener")
}

// SetIdleTimeout updates the internal idle timeout for newly accepted connections.
func (s *SocketServer) SetIdleTimeout(d time.Duration) error {
	s.mu.Lock()
	s.Config.Deadline = d
	s.Config.DisableTimeout = d <= 0
	s.mu.Unlock()
	return nil
}
