package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements AutoTLSListener for dual-mode SafeSocket servers ("auto-hello")
// capable of accepting same-machine plaintext tcp-hello connections and remote
// mTLS tls-hello connections simultaneously on a single TCP port via 1-byte
// TLS ClientHello (0x16) wire peeking.
// Failure Policy: Fail-fast on invalid/missing required TLS certificates at bind
// time; reject non-local plaintext callers and invalid mTLS handshakes per-conn.
//
// DATA FLOW:
// 1. Input: Incoming TCP connections accepted on a single dual-mode listener.
// 2. Logic: Peeks 1 wire byte with a bounded deadline; 0x16 upgrades to mTLS
//    and extracts verified X.509 CN/SPIFFE identities; non-0x16 is accepted only
//    for local peers (unless strict TLS mode is active).
// 3. Output: Initialized FramedTCPSocket conforming to interfaces.TransportConnection.
//
// KEY PARAMETERS:
// - ListenAutoTLS: Binds dual-mode TCP listener with cold-path validated *tls.Config.
// - AutoTLSListener: TransportListener performing per-connection 0x16 wire dispatch.
// =============================================================================

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

const tlsRecordHandshakeByte = 0x16

type peekedNetConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekedNetConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

// -----------------------------------------------------------------------------

// AutoTLSListener implements interfaces.TransportListener for dual-mode local plaintext + remote mTLS sockets.
type AutoTLSListener struct {
	Listener           net.Listener
	Timeout            time.Duration
	keepAlivePeriod    time.Duration
	tlsMode            string
	tlsConfig          *tls.Config
	clientCertRequired bool
}

// IsPlaintextDegraded reports whether this AutoTLS listener is running in local-only
// plaintext degradation because TLS credentials were not provisioned in auto mode.
func (l *AutoTLSListener) IsPlaintextDegraded() bool {
	return l.tlsMode != "disabled" && l.tlsConfig == nil
}

// -----------------------------------------------------------------------------

// ListenAutoTLS binds a dual-mode SafeSocket TCP listener with cold-path TLS validation.
func ListenAutoTLS(
	address string,
	timeout time.Duration,
	tlsMode string,
	certFile, keyFile, caFile string,
	verifyClient *bool,
) (interfaces.TransportListener, error) {
	keepAlive := models.LocalTCPKeepAlivePeriod
	if models.IsDockerRuntime() {
		keepAlive = models.DockerTCPKeepAlivePeriod
	}
	return ListenAutoTLSWithKeepAlive(address, timeout, keepAlive, tlsMode, certFile, keyFile, caFile, verifyClient)
}

// ListenAutoTLSWithKeepAlive binds a dual-mode SafeSocket TCP listener with an explicit
// OS TCP keepalive period (e.g. 30s local, 15s Docker).
func ListenAutoTLSWithKeepAlive(
	address string,
	timeout time.Duration,
	keepAlivePeriod time.Duration,
	tlsMode string,
	certFile, keyFile, caFile string,
	verifyClient *bool,
) (interfaces.TransportListener, error) {
	mode, err := utils.ValidateTLSMode(tlsMode)
	if err != nil {
		return nil, err
	}
	certFile = strings.TrimSpace(certFile)
	keyFile = strings.TrimSpace(keyFile)
	caFile = strings.TrimSpace(caFile)

	if mode != "disabled" && verifyClient != nil && *verifyClient && caFile == "" {
		return nil, fmt.Errorf("auto-tls listener with verifyClient=true requires caFile")
	}

	var tlsCfg *tls.Config
	requireTLS := mode == "strict" || mode == "required" || mode == "remote_only"
	if mode != "disabled" && (certFile != "" || keyFile != "") {
		if certFile == "" || keyFile == "" {
			return nil, fmt.Errorf("auto-tls listener requires both certFile and keyFile")
		}
		certExists := utils.FileExists(certFile)
		keyExists := utils.FileExists(keyFile)
		if requireTLS || certExists || keyExists {
			cert, err := tls.LoadX509KeyPair(certFile, keyFile)
			if err != nil {
				return nil, fmt.Errorf("failed to load server TLS keypair (%s, %s): %w", certFile, keyFile, err)
			}
			tlsCfg = &tls.Config{
				Certificates: []tls.Certificate{cert},
				MinVersion:   tls.VersionTLS12,
			}
			shouldVerify := caFile != ""
			if verifyClient != nil {
				shouldVerify = *verifyClient
			}
			if shouldVerify {
				caPEM, err := os.ReadFile(caFile)
				if err != nil {
					return nil, fmt.Errorf("failed to read CA file %s: %w", caFile, err)
				}
				caPool := x509.NewCertPool()
				if !caPool.AppendCertsFromPEM(caPEM) {
					return nil, fmt.Errorf("failed to parse CA PEM from %s", caFile)
				}
				tlsCfg.ClientCAs = caPool
				tlsCfg.ClientAuth = tls.RequireAndVerifyClientCert
			}
		}
	}

	if requireTLS && tlsCfg == nil {
		return nil, fmt.Errorf("auto-tls listener with mode %q requires server certFile and keyFile", mode)
	}

	ln, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}

	if keepAlivePeriod <= 0 {
		keepAlivePeriod = models.LocalTCPKeepAlivePeriod
	}

	return &AutoTLSListener{
		Listener:           ln,
		Timeout:            timeout,
		keepAlivePeriod:    keepAlivePeriod,
		tlsMode:            mode,
		tlsConfig:          tlsCfg,
		clientCertRequired: tlsCfg != nil && tlsCfg.ClientAuth == tls.RequireAndVerifyClientCert,
	}, nil
}

// -----------------------------------------------------------------------------

// Accept waits for the next TCP peer, peeks 1 byte for TLS ClientHello (0x16),
// and upgrades remote or TLS peers to mTLS while permitting local plaintext peers.
func (l *AutoTLSListener) Accept() (interfaces.TransportConnection, error) {
	for {
		rawConn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}

		applyRawTCPOptions(rawConn, l.keepAlivePeriod)

		peekTimeout := l.Timeout
		if peekTimeout <= 0 || peekTimeout > 5*time.Second {
			peekTimeout = 5 * time.Second
		}
		_ = rawConn.SetReadDeadline(time.Now().Add(peekTimeout))

		br := bufio.NewReader(rawConn)
		peekBytes, peekErr := br.Peek(1)
		if peekErr != nil {
			_ = rawConn.Close()
			if errors.Is(peekErr, io.EOF) || errors.Is(peekErr, io.ErrUnexpectedEOF) {
				// Clean probe / healthcheck disconnect prior to sending handshake bytes.
				continue
			}
			return nil, fmt.Errorf("auto-tls pre-handshake peek failed from %s: %w", rawConn.RemoteAddr(), peekErr)
		}
		_ = rawConn.SetReadDeadline(time.Time{})

		if peekBytes[0] == tlsRecordHandshakeByte {
			if l.tlsConfig == nil {
				_ = rawConn.Close()
				return nil, fmt.Errorf("TLS ClientHello received from %s while server TLS is unconfigured", rawConn.RemoteAddr())
			}
			pConn := &peekedNetConn{Conn: rawConn, r: br}
			tlsConn := tls.Server(pConn, l.tlsConfig)
			_ = tlsConn.SetDeadline(time.Now().Add(peekTimeout))
			if hsErr := tlsConn.Handshake(); hsErr != nil {
				_ = tlsConn.Close()
				return nil, fmt.Errorf("mTLS server handshake failed from %s: %w", rawConn.RemoteAddr(), hsErr)
			}
			_ = tlsConn.SetDeadline(time.Time{})

			socket := NewFramedTCPSocket(tlsConn, l.Timeout)
			socket.IsTLS = true
			socket.ClientCertRequired = l.clientCertRequired
			socket.VerifiedPeerNames = utils.ExtractVerifiedCertIdentities(tlsConn.ConnectionState())
			return socket, nil
		}

		// Plaintext wire traffic (e.g., 4-byte BE length header starting with 0x00)
		if l.tlsMode == "strict" || l.tlsMode == "required" {
			_ = rawConn.Close()
			return nil, fmt.Errorf("unauthorized plaintext connection from %s: strict TLS required", rawConn.RemoteAddr())
		}

		if l.tlsMode != "disabled" && !utils.GetMachineDetector().IsLocalAddress(rawConn.RemoteAddr().String()) {
			_ = rawConn.Close()
			return nil, fmt.Errorf("%w: unauthorized plaintext connection from non-local peer %s in mode %q", utils.ErrTLSCredentialsRequired, rawConn.RemoteAddr(), l.tlsMode)
		}

		// Reuse rawConn (*net.TCPConn) and the single peek bufio.Reader directly so
		// local plaintext traffic avoids double-buffering and preserves writev(2) zero-copy I/O.
		return NewFramedTCPSocketWithReader(rawConn, br, l.Timeout), nil
	}
}

// -----------------------------------------------------------------------------

// Close stops the underlying TCP listener.
func (l *AutoTLSListener) Close() error {
	return l.Listener.Close()
}

// -----------------------------------------------------------------------------

// Addr returns the listener's bound network address.
func (l *AutoTLSListener) Addr() net.Addr {
	return l.Listener.Addr()
}

// -----------------------------------------------------------------------------

func applyRawTCPOptions(conn net.Conn, keepAlivePeriod time.Duration) {
	if keepAlivePeriod <= 0 {
		keepAlivePeriod = models.LocalTCPKeepAlivePeriod
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetKeepAlive(true)
		_ = tcpConn.SetKeepAlivePeriod(keepAlivePeriod)
		_ = tcpConn.SetNoDelay(true)
		_ = tcpConn.SetReadBuffer(4 * 1024 * 1024)
		_ = tcpConn.SetWriteBuffer(4 * 1024 * 1024)
	}
}
