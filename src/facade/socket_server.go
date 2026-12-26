package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Implements the interfaces.ServerSocket and interfaces.Socket contracts for
// server-side lifecycle management, handling transport listening, connection
// tracking, handshakes, cryptographic identity binding, and graceful draining.
//
// DATA FLOW:
// 1. Input: Incoming network transport connections from TransportListener.
// 2. Logic: Enforces two-phase handshakes, tracks active connections atomically,
//    emits canonical cold-path lifecycle/security logs, and coordinates bounded shutdown.
// 3. Output: Accepted TransportConnection streams wrapped with active decorators only.
//
// KEY PARAMETERS:
// - Profile: Socket profile specifying transport protocol and bind address.
// - Config: Socket configuration providing deadlines, logger, and security credentials.
// =============================================================================

import (
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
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

// SocketServer implements interfaces.ServerSocket and interfaces.Socket for Server-side operations.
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
		Logger:      interfaces.EnsureSafeLogger(config.Logger),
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

	transport := s.Profile.GetTransport()
	addr := s.Profile.GetAddress()
	profileName := s.Profile.GetName()
	isLocalBind := transport == interfaces.TransportShm || utils.GetMachineDetector().IsLocalAddress(addr)
	resolved := models.ResolveRuntimeConfig(
		string(transport),
		"server",
		s.Profile.GetConnectTimeout(),
		isLocalBind,
		models.ResolveIsDocker(s.Config),
		s.Config,
	)

	logger := interfaces.EnsureSafeLogger(s.Logger)
	if resolved.AdjustedUnsafeHeartbeat {
		logger.Warning("SocketServer [%s] HeartbeatInterval (%v) is too close to IdleTimeout (%v); adjusted to %v",
			profileName, resolved.RequestedHeartbeat, resolved.IdleTimeout, resolved.HeartbeatInterval)
	}
	if s.Config.HeartbeatInterval > 0 && resolved.IdleTimeout > 0 && resolved.IdleTimeout < resolved.MinHeartbeatThreshold {
		logger.Debug("SocketServer [%s] heartbeat disabled: IdleTimeout (%v) is below threshold (%v)",
			profileName, resolved.IdleTimeout, resolved.MinHeartbeatThreshold)
	}

	timeout := time.Duration(s.Profile.GetConnectTimeout()) * time.Millisecond

	switch transport {
	case interfaces.TransportAutoTLS:
		ln, err = transports.ListenAutoTLSWithKeepAlive(
			addr,
			timeout,
			resolved.KeepAlivePeriod,
			s.Config.TLSMode,
			s.Config.CertFile,
			s.Config.KeyFile,
			s.Config.CAFile,
			s.Config.VerifyClient,
		)
	case interfaces.TransportTLS:
		ln, err = transports.ListenTLSWithKeepAlive(addr, timeout, resolved.KeepAlivePeriod, s.Config.CertFile, s.Config.KeyFile, s.Config.CAFile)
	case interfaces.TransportFramedTCP:
		ln, err = transports.ListenWithKeepAlive(addr, timeout, resolved.KeepAlivePeriod)
	case interfaces.TransportUDP:
		ln, err = transports.ListenUDP(addr, timeout)
	case interfaces.TransportShm:
		ln, err = transports.ListenShmWithPerm(addr, timeout, s.Config.ShmPerm)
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

	boundAddr := addr
	if ln.Addr() != nil {
		boundAddr = ln.Addr().String()
	}
	if autoLn, ok := ln.(*transports.AutoTLSListener); ok && autoLn.IsPlaintextDegraded() {
		logger.Info("SocketServer [%s] listening on %s (transport=%s, tls_mode=%s, local-only plaintext degradation: TLS certs unprovisioned)",
			profileName, boundAddr, transport, utils.NormalizeTLSMode(s.Config.TLSMode))
	} else {
		logger.Info("SocketServer [%s] listening on %s (transport=%s)", profileName, boundAddr, transport)
	}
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
		logger := interfaces.EnsureSafeLogger(s.Logger)
		s.mu.Unlock()

		if !listening {
			return nil, errors.New("server not listening")
		}

		profileName := ""
		if s.Profile != nil {
			profileName = s.Profile.GetName()
		}

		// 1. Accept raw transport connection
		conn, err := ln.Accept()
		if err != nil {
			s.mu.Lock()
			stillListening := s.state == serverListening
			s.mu.Unlock()
			if stillListening && isSecurityAcceptError(err) {
				logger.Warning("SocketServer [%s] rejected inbound transport connection: %v", profileName, err)
			}
			return nil, err
		}

		// 1a. Atomically verify server state, increment WaitGroup, and register active connection
		tracker := &trackingConnection{
			TransportConnection: conn,
		}
		tracker.onClose = func() {
			pName, rAddr := tracker.peerInfo()
			s.mu.Lock()
			delete(s.activeConns, tracker)
			closeLogger := interfaces.EnsureSafeLogger(s.Logger)
			s.mu.Unlock()
			if pName != "" {
				closeLogger.Logout("SocketServer [%s] peer %q disconnected (%s)", profileName, pName, rAddr)
			}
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
			models.ResolveIsDocker(cfg),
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
				logger.Warning("SocketServer [%s] inbound UDP peer rejected: verified mTLS service identity required", profileName)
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
					logger.Debug("SocketServer [%s] inbound client disconnected before handshake: %v", profileName, err)
					continue
				}
				logger.Warning("SocketServer [%s] inbound client handshake failed: %v", profileName, err)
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
						logger.Warning("SocketServer [%s] inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", profileName, peerName, tcpSock.VerifiedPeerNames)
						return nil, fmt.Errorf("inbound client mTLS identity mismatch: HelloMsg %q does not match verified certificate %v", peerName, tcpSock.VerifiedPeerNames)
					}
					verification.Level = models.PeerAuthServiceAuthenticated
				}
			}

			if cfg.RequireVerifiedIdentity && !verification.IsAuthenticated() {
				_ = conn.Close()
				logger.Warning("SocketServer [%s] inbound client rejected: verified mTLS service identity required (claimed=%q level=%s)", profileName, peerName, verification.Level.String())
				return nil, fmt.Errorf("inbound peer rejected: verified mTLS service identity required (level=%s)", verification.Level.String())
			}

			tracker.setPeerInfo(peerName, remoteAddrStr)
			logger.Logon("SocketServer [%s] peer %q connected from %s (auth=%s)", profileName, peerName, remoteAddrStr, verification.Level.String())
			conn = NewVerifiedHandshakeConnection(conn, helloMsg, verification)
		} else {
			if cfg.RequireVerifiedIdentity {
				_ = conn.Close()
				logger.Warning("SocketServer [%s] inbound peer rejected: verified mTLS service identity required", profileName)
				return nil, errors.New("inbound peer rejected: verified mTLS service identity required")
			}
			_ = conn.SetIdleTimeout(resolved.IdleTimeout)
		}

		// 3. UDP connections on the server are transient demultiplexed handles; skip heartbeat wrapper.
		if transport == interfaces.TransportUDP {
			trackedUDP := WrapConnectionWithTelemetry(conn, "server", string(transport), profileName, peerName, addr, "")
			tracker.setOuter(trackedUDP)
			return trackedUDP, nil
		}

		hbConn := WrapConnectionWithHeartbeat(conn, resolved.HeartbeatInterval, resolved.MinHeartbeatThreshold)
		trackedConn := WrapConnectionWithTelemetry(hbConn, "server", string(transport), profileName, peerName, addr, "")
		tracker.setOuter(trackedConn)
		return trackedConn, nil
	}
}

func isSecurityAcceptError(err error) bool {
	if errors.Is(err, utils.ErrTLSCredentialsRequired) {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "TLS") || strings.Contains(msg, "unauthorized") || strings.Contains(msg, "peek failed")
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
		profileName := ""
		boundAddr := ""
		if s.Profile != nil {
			profileName = s.Profile.GetName()
			boundAddr = s.Profile.GetAddress()
		}
		if ln != nil && ln.Addr() != nil {
			boundAddr = ln.Addr().String()
		}
		logger := interfaces.EnsureSafeLogger(s.Logger)
		closeDone := make(chan struct{})
		s.closeDone = closeDone
		s.mu.Unlock()

		logger.Info("SocketServer [%s] shutting down listener on %s", profileName, boundAddr)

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

		forceCloseRemaining := func(timedOut bool) {
			s.mu.Lock()
			conns := make([]*trackingConnection, 0, len(s.activeConns))
			for c := range s.activeConns {
				conns = append(conns, c)
			}
			s.mu.Unlock()

			if timedOut && len(conns) > 0 {
				logger.Warning("SocketServer [%s] drain timeout (%v) elapsed; force-closing %d active connection(s)", profileName, drainTimeout, len(conns))
			}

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
			forceCloseRemaining(false)
		} else {
			timer := time.NewTimer(drainTimeout)
			select {
			case <-waitDone:
				timer.Stop()
			case <-timer.C:
				forceCloseRemaining(true)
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
	outerMu    sync.Mutex
	outerConn  interfaces.TransportConnection
	peerName   string
	remoteAddr string
	onClose    func()
	once       sync.Once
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

func (c *trackingConnection) setPeerInfo(peerName, remoteAddr string) {
	c.outerMu.Lock()
	c.peerName = peerName
	c.remoteAddr = remoteAddr
	c.outerMu.Unlock()
}

func (c *trackingConnection) peerInfo() (string, string) {
	c.outerMu.Lock()
	p, r := c.peerName, c.remoteAddr
	c.outerMu.Unlock()
	return p, r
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

// SetLogger binds a non-owning 11-level logger to this SocketServer.
func (s *SocketServer) SetLogger(logger interfaces.Logger) {
	s.mu.Lock()
	s.Logger = interfaces.EnsureSafeLogger(logger)
	s.Config.Logger = s.Logger
	s.mu.Unlock()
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
