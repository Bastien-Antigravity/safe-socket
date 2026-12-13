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
	"net"
	"sync"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/protocols"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// -----------------------------------------------------------------------------

type serverState uint8

const (
	serverIdle serverState = iota
	serverListening
	serverClosing
)

// SocketServer implements the interfaces.Socket interface for Server-side operations.
// It handles listening for connections (Listen), accepting them (Accept), executing
// handshakes + cryptographic mTLS identity checks, and atomic connection registration
// synchronized against ShutdownTimeout-bounded draining on Close().
type SocketServer struct {
	Profile     interfaces.SocketProfile
	Config      models.SocketConfig
	listener    interfaces.TransportListener
	Logger      interfaces.Logger
	wg          sync.WaitGroup
	mu          sync.Mutex
	state       serverState
	closeDone   chan struct{}
	activeConns map[*trackingConnection]struct{}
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

	if s.state != serverIdle || s.listener != nil {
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
		ln, err = transports.ListenShmWithPerm(s.Profile.GetAddress(), timeout, s.Config.ShmPerm)
	default:
		return errors.New("unsupported transport type for listening")
	}

	if err != nil {
		return err
	}

	if s.activeConns == nil {
		s.activeConns = make(map[*trackingConnection]struct{})
	}
	s.listener = ln
	s.state = serverListening
	return nil
}

// -----------------------------------------------------------------------------

// Accept accepts a new connection, registers it atomically against shutdown,
// and performs the configured handshake and cryptographic identity binding.
func (s *SocketServer) Accept() (interfaces.TransportConnection, error) {
	for {
		s.mu.Lock()
		ln := s.listener
		listening := s.state == serverListening && ln != nil
		s.mu.Unlock()

		if !listening {
			return nil, errors.New("server not listening")
		}

		// 1. Accept raw transport connection
		conn, err := ln.Accept()
		if err != nil {
			return nil, err
		}

		// 1a. Atomically verify server state, increment WaitGroup, and register active connection
		tracker := &trackingConnection{
			TransportConnection: conn,
		}
		tracker.onClose = func() {
			s.mu.Lock()
			delete(s.activeConns, tracker)
			s.mu.Unlock()
			s.wg.Done()
		}

		s.mu.Lock()
		if s.state != serverListening || s.listener == nil {
			s.mu.Unlock()
			_ = conn.Close()
			return nil, net.ErrClosed
		}
		cfg := s.Config
		s.wg.Add(1)
		if s.activeConns == nil {
			s.activeConns = make(map[*trackingConnection]struct{})
		}
		s.activeConns[tracker] = struct{}{}
		s.mu.Unlock()

		conn = tracker

		// 1b. Resolve Pre-Handshake, Post-Handshake, and Heartbeat policy via single canonical resolver
		transport := s.Profile.GetTransport()
		addr := s.Profile.GetAddress()
		isLocalBind := transport == interfaces.TransportShm || utils.GetMachineDetector().IsLocalAddress(addr)
		resolved := models.ResolveRuntimeConfig(
			string(transport),
			"server",
			s.Profile.GetConnectTimeout(),
			isLocalBind,
			models.IsDockerRuntime(),
			cfg,
		)

		// 1c. Apply Reliability Layer if requested (UDP only)
		if cfg.Reliable && transport == interfaces.TransportUDP {
			conn = NewReliableConnection(conn)
		}

		// 2. Encapsulation / Handshake Logic & Cryptographic Peer Verification
		var peerName string
		if transport == interfaces.TransportUDP && s.Profile.GetProtocol() == interfaces.ProtocolHello {
			if cfg.RequireVerifiedIdentity {
				_ = conn.Close()
				return nil, errors.New("inbound peer rejected: verified mTLS service identity required")
			}
			_ = conn.SetIdleTimeout(resolved.IdleTimeout)
			conn = NewEnvelopedConnection(conn, s.Profile, models.SocketConfig{})
		} else if s.Profile.GetProtocol() != "" && s.Profile.GetProtocol() != interfaces.ProtocolNone {
			// Enforce strict HandshakeTimeout during WaitInitiation to prevent Slow-Loris stalls.
			_ = conn.SetIdleTimeout(resolved.HandshakeTimeout)

			proto := protocols.NewHelloProtocol()
			helloMsg, err := proto.WaitInitiation(conn)
			if err != nil {
				_ = conn.Close()
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					s.Logger.Debug(fmt.Sprintf("Inbound client disconnected before handshake: %v", err))
					continue
				}
				s.Logger.Warning(fmt.Sprintf("Inbound client handshake failed: %v", err))
				return nil, fmt.Errorf("inbound client handshake failed: %w", err)
			}

			// Handshake succeeded: upgrade connection to the post-handshake runtime idleTimeout.
			_ = conn.SetIdleTimeout(resolved.IdleTimeout)

			if helloMsg != nil {
				peerName, _ = helloMsg.FromName()
			}

			remoteAddrStr := ""
			isLocalPeer := transport == interfaces.TransportShm
			if ra := conn.RemoteAddr(); ra != nil {
				remoteAddrStr = ra.String()
				if !isLocalPeer {
					isLocalPeer = utils.GetMachineDetector().IsLocalAddress(remoteAddrStr)
				}
			}

			verification := models.PeerVerification{
				Level:       models.PeerAuthClaimed,
				ClaimedName: peerName,
				IsLocal:     isLocalPeer,
			}

			// Fail-closed cryptographic binding of HelloMsg.FromName to verified mTLS peer cert identity.
			if tcpSock := extractFramedTCPSocket(conn); tcpSock != nil && tcpSock.IsTLS {
				verification.IsTLS = true
				verification.VerifiedNames = append([]string(nil), tcpSock.VerifiedPeerNames...)
				if tcpSock.ClientCertRequired || len(tcpSock.VerifiedPeerNames) > 0 {
					if len(tcpSock.VerifiedPeerNames) == 0 || !utils.MatchesVerifiedIdentity(peerName, tcpSock.VerifiedPeerNames) {
						_ = conn.Close()
						s.Logger.Warning(fmt.Sprintf("Inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", peerName, tcpSock.VerifiedPeerNames))
						return nil, fmt.Errorf("inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", peerName, tcpSock.VerifiedPeerNames)
					}
					verification.Level = models.PeerAuthServiceAuthenticated
				}
			}

			if cfg.RequireVerifiedIdentity && !verification.IsAuthenticated() {
				_ = conn.Close()
				s.Logger.Warning(fmt.Sprintf("Inbound client rejected: verified mTLS service identity required (claimed=%q level=%s)", peerName, verification.Level.String()))
				return nil, fmt.Errorf("inbound peer rejected: verified mTLS service identity required (level=%s)", verification.Level.String())
			}

			conn = NewVerifiedHandshakeConnection(conn, helloMsg, verification)
		} else {
			if cfg.RequireVerifiedIdentity {
				_ = conn.Close()
				return nil, errors.New("inbound peer rejected: verified mTLS service identity required")
			}
			_ = conn.SetIdleTimeout(resolved.IdleTimeout)
		}

		// 3. Server Heartbeat Policy & Safety Ratio
		if resolved.AdjustedUnsafeHeartbeat {
			s.Logger.Warning(fmt.Sprintf("User HeartbeatInterval (%v) is too close to IdleTimeout (%v). Adjusting to safety ratio: %v",
				resolved.RequestedHeartbeat, resolved.IdleTimeout, resolved.HeartbeatInterval))
		}

		profileName := ""
		if s.Profile != nil {
			profileName = s.Profile.GetName()
		}

		// UDP connections on the server are transient demultiplexed handles; do not spawn heartbeat tickers for UDP.
		if transport == interfaces.TransportUDP {
			trackedUDP := WrapConnectionWithTelemetry(conn, "server", string(transport), profileName, peerName, addr, "")
			tracker.setOuter(trackedUDP)
			return trackedUDP, nil
		}

		if cfg.HeartbeatInterval > 0 && resolved.IdleTimeout > 0 && resolved.IdleTimeout < resolved.MinHeartbeatThreshold {
			transportName := "networking"
			if transport == interfaces.TransportShm {
				transportName = "shared memory"
			} else if isLocalBind {
				transportName = "local"
			}
			s.Logger.Info(fmt.Sprintf("Heartbeat disabled: IdleTimeout (%v) is below the threshold for %s transport.", resolved.IdleTimeout, transportName))
		}

		hbConn := NewHeartbeatConnection(conn, resolved.HeartbeatInterval)
		hbConn.setMinThreshold(resolved.MinHeartbeatThreshold)
		trackedConn := WrapConnectionWithTelemetry(hbConn, "server", string(transport), profileName, peerName, addr, "")
		tracker.setOuter(trackedConn)
		return trackedConn, nil
	}
}

// -----------------------------------------------------------------------------

// GetAddr returns the listener's network address, if the server is listening.
func (s *SocketServer) GetAddr() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.state != serverListening || s.listener == nil {
		return "", errors.New("server not listening")
	}
	addr := s.listener.Addr()
	if addr == nil {
		return "", errors.New("server listener address unavailable")
	}
	return addr.String(), nil
}

// -----------------------------------------------------------------------------

// Close stops accepting new connections, closes the listener, drains active connections up to
// Config.ShutdownTimeout (default 5s), force-closes any remaining streams, and marks server idle.
func (s *SocketServer) Close() error {
	s.mu.Lock()
	switch s.state {
	case serverIdle:
		s.mu.Unlock()
		return nil
	case serverClosing:
		waitCh := s.closeDone
		s.mu.Unlock()
		if waitCh != nil {
			<-waitCh
		}
		return nil
	default:
		// serverListening -> serverClosing
		s.state = serverClosing
		ln := s.listener
		s.listener = nil
		cfg := s.Config
		closeDone := make(chan struct{})
		s.closeDone = closeDone
		s.mu.Unlock()

		resolved := models.ResolveRuntimeConfig("", "server", 0, true, false, cfg)
		drainTimeout := resolved.ShutdownTimeout

		var err error
		if ln != nil {
			err = ln.Close()
		}

		waitDone := make(chan struct{})
		go func() {
			s.wg.Wait()
			close(waitDone)
		}()

		forceCloseRemaining := func() {
			s.mu.Lock()
			conns := make([]*trackingConnection, 0, len(s.activeConns))
			for c := range s.activeConns {
				conns = append(conns, c)
			}
			s.mu.Unlock()

			for _, c := range conns {
				_ = c.closeOuter()
			}

			failsafe := time.NewTimer(1 * time.Second)
			defer failsafe.Stop()
			select {
			case <-waitDone:
			case <-failsafe.C:
			}
		}

		if drainTimeout <= 0 {
			forceCloseRemaining()
		} else {
			timer := time.NewTimer(drainTimeout)
			select {
			case <-waitDone:
				timer.Stop()
			case <-timer.C:
				forceCloseRemaining()
			}
		}

		s.mu.Lock()
		s.state = serverIdle
		s.closeDone = nil
		s.mu.Unlock()
		close(closeDone)
		return err
	}
}

// trackingConnection wraps a TransportConnection to signal when it's closed.
type trackingConnection struct {
	interfaces.TransportConnection
	outerMu   sync.Mutex
	outerConn interfaces.TransportConnection
	onClose   func()
	once      sync.Once
}

func (c *trackingConnection) ReadMessageBounded(maxBytes int) ([]byte, error) {
	if bounded, ok := c.TransportConnection.(interfaces.BoundedMessageReader); ok {
		return bounded.ReadMessageBounded(maxBytes)
	}
	return c.TransportConnection.ReadMessage()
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
