package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements server listener implementations for cleartext and TLS-secured framed TCP sockets.
//
// DATA FLOW:
// 1. Input: Bind address string, idle timeout duration, and TLS configuration.
// 2. Logic: Binds net.Listen, accepts raw TCP connections, and wraps them in FramedTCPSocket.
// 3. Output: FramedTCPListener conforming to interfaces.TransportListener.
//
// KEY PARAMETERS:
// - Listen: Binds cleartext framed TCP server socket.
// - ListenTLS: Binds TLS-secured framed TCP server socket.
// =============================================================================

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// FramedTCPListener implements interfaces.TransportListener.
type FramedTCPListener struct {
	Listener           net.Listener
	Timeout            time.Duration
	keepAlivePeriod    time.Duration
	clientCertRequired bool
}

// -----------------------------------------------------------------------------

// Accept waits for and returns the next connection to the listener.
func (l *FramedTCPListener) Accept() (interfaces.TransportConnection, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}

	var isTLS bool
	var verifiedPeerNames []string
	if tlsConn, ok := conn.(*tls.Conn); ok {
		hsTimeout := l.Timeout
		if hsTimeout <= 0 || hsTimeout > 5*time.Second {
			hsTimeout = 5 * time.Second
		}
		_ = tlsConn.SetDeadline(time.Now().Add(hsTimeout))
		if hsErr := tlsConn.Handshake(); hsErr != nil {
			_ = tlsConn.Close()
			return nil, fmt.Errorf("TLS server handshake failed from %s: %w", conn.RemoteAddr(), hsErr)
		}
		_ = tlsConn.SetDeadline(time.Time{})
		isTLS = true
		verifiedPeerNames = utils.ExtractVerifiedCertIdentities(tlsConn.ConnectionState())
	}

	// Wrap the raw net.Conn in our FramedTCPSocket
	socket := NewFramedTCPSocket(conn, l.Timeout)
	socket.IsTLS = isTLS
	socket.ClientCertRequired = l.clientCertRequired
	socket.VerifiedPeerNames = verifiedPeerNames

	// Apply TCP Optimizations
	keepAlive := l.keepAlivePeriod
	if keepAlive <= 0 {
		keepAlive = models.LocalTCPKeepAlivePeriod
	}
	_ = socket.SetKeepAlive(keepAlive)
	_ = socket.SetNoDelay(true)
	_ = socket.SetReadBuffer(4 * 1024 * 1024)
	_ = socket.SetWriteBuffer(4 * 1024 * 1024)

	return socket, nil
}

// -----------------------------------------------------------------------------

// Close closes the listener.
func (l *FramedTCPListener) Close() error {
	return l.Listener.Close()
}

// -----------------------------------------------------------------------------

// Addr returns the listener's network address.
func (l *FramedTCPListener) Addr() net.Addr {
	return l.Listener.Addr()
}

// -----------------------------------------------------------------------------

// Listen creates a new FramedTCPListener.
func Listen(address string, timeout time.Duration) (interfaces.TransportListener, error) {
	return ListenWithKeepAlive(address, timeout, defaultKeepAlivePeriod())
}

// ListenWithKeepAlive creates a FramedTCPListener with an explicit OS TCP keepalive period.
func ListenWithKeepAlive(address string, timeout, keepAlivePeriod time.Duration) (interfaces.TransportListener, error) {
	ln, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	if keepAlivePeriod <= 0 {
		keepAlivePeriod = models.LocalTCPKeepAlivePeriod
	}
	return &FramedTCPListener{
		Listener:        ln,
		Timeout:         timeout,
		keepAlivePeriod: keepAlivePeriod,
	}, nil
}

// ListenTLS creates a new TLS-enabled FramedTCPListener.
func ListenTLS(address string, timeout time.Duration, certFile, keyFile, caFile string) (interfaces.TransportListener, error) {
	return ListenTLSWithKeepAlive(address, timeout, defaultKeepAlivePeriod(), certFile, keyFile, caFile)
}

// ListenTLSWithKeepAlive creates a TLS-enabled FramedTCPListener with an explicit OS TCP keepalive period.
func ListenTLSWithKeepAlive(address string, timeout, keepAlivePeriod time.Duration, certFile, keyFile, caFile string) (interfaces.TransportListener, error) {
	if certFile == "" || keyFile == "" {
		return nil, fmt.Errorf("TLS listener requires certFile and keyFile")
	}

	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("failed to load server key pair: %w", err)
	}

	tlsConfig := &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}

	// Load CA if provided (for mTLS)
	if caFile != "" {
		caCert, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read CA file: %w", err)
		}
		caCertPool := x509.NewCertPool()
		if !caCertPool.AppendCertsFromPEM(caCert) {
			return nil, fmt.Errorf("failed to parse CA PEM from %s", caFile)
		}
		tlsConfig.ClientCAs = caCertPool
		tlsConfig.ClientAuth = tls.RequireAndVerifyClientCert
	}

	ln, err := tls.Listen("tcp", address, tlsConfig)
	if err != nil {
		return nil, err
	}

	if keepAlivePeriod <= 0 {
		keepAlivePeriod = models.LocalTCPKeepAlivePeriod
	}

	return &FramedTCPListener{
		Listener:           ln,
		Timeout:            timeout,
		keepAlivePeriod:    keepAlivePeriod,
		clientCertRequired: tlsConfig.ClientAuth == tls.RequireAndVerifyClientCert,
	}, nil
}
