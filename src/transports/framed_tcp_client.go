package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Implements client dialing functions for plain and TLS-secured framed TCP connections.
//
// DATA FLOW:
// 1. Input: Target network address, connection timeout duration, and optional TLS credentials.
// 2. Logic: Executes net.DialTimeout, configures TCP keep-alives and buffers, and wraps net.Conn.
// 3. Output: Initialized TransportConnection instance ready for framed I/O.
//
// KEY PARAMETERS:
// - Connect: Establishes cleartext framed TCP connection.
// - ConnectTLS: Establishes TLS-secured framed TCP connection.
// =============================================================================

import (
	"context"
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

// -----------------------------------------------------------------------------

func defaultKeepAlivePeriod() time.Duration {
	if models.IsDockerRuntime() {
		return models.DockerTCPKeepAlivePeriod
	}
	return models.LocalTCPKeepAlivePeriod
}

// -----------------------------------------------------------------------------

// Connect dialer helper for FramedTCPSocket.
func Connect(address string, timeout time.Duration) (interfaces.TransportConnection, error) {
	return ConnectContext(context.Background(), address, timeout)
}

// -----------------------------------------------------------------------------

// ConnectContext dials a cleartext FramedTCPSocket honoring ctx cancellation and timeout.
func ConnectContext(ctx context.Context, address string, timeout time.Duration) (interfaces.TransportConnection, error) {
	return ConnectContextWithKeepAlive(ctx, address, timeout, defaultKeepAlivePeriod())
}

// ConnectContextWithKeepAlive dials a cleartext FramedTCPSocket with explicit OS TCP keepalive.
func ConnectContextWithKeepAlive(ctx context.Context, address string, timeout, keepAlivePeriod time.Duration) (interfaces.TransportConnection, error) {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return wrapTCP(conn, timeout, keepAlivePeriod), nil
}

// -----------------------------------------------------------------------------

// ConnectTLS dialer helper for TLS-wrapped FramedTCPSocket.
func ConnectTLS(address string, timeout time.Duration, certFile, keyFile, caFile, serverName string, skipVerify bool) (interfaces.TransportConnection, error) {
	return ConnectTLSContext(context.Background(), address, timeout, certFile, keyFile, caFile, serverName, skipVerify)
}

// -----------------------------------------------------------------------------

// ConnectTLSContext dials a TLS-wrapped FramedTCPSocket honoring ctx cancellation and timeout.
func ConnectTLSContext(ctx context.Context, address string, timeout time.Duration, certFile, keyFile, caFile, serverName string, skipVerify bool) (interfaces.TransportConnection, error) {
	return ConnectTLSContextWithKeepAlive(ctx, address, timeout, defaultKeepAlivePeriod(), certFile, keyFile, caFile, serverName, skipVerify)
}

// ConnectTLSContextWithKeepAlive dials a TLS-wrapped FramedTCPSocket with explicit OS TCP keepalive.
func ConnectTLSContextWithKeepAlive(ctx context.Context, address string, timeout, keepAlivePeriod time.Duration, certFile, keyFile, caFile, serverName string, skipVerify bool) (interfaces.TransportConnection, error) {
	if (certFile != "") != (keyFile != "") {
		return nil, fmt.Errorf("TLS client requires both certFile and keyFile when client certificate is configured")
	}

	tlsConfig := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         serverName,
		InsecureSkipVerify: skipVerify,
	}

	// 1. Load Client Certificate if provided
	if certFile != "" && keyFile != "" {
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load client key pair: %w", err)
		}
		tlsConfig.Certificates = []tls.Certificate{cert}
	}

	// 2. Load CA if provided (for mTLS or custom CA)
	if caFile != "" {
		caCert, err := os.ReadFile(caFile)
		if err != nil {
			return nil, fmt.Errorf("failed to read CA file: %w", err)
		}
		caCertPool := x509.NewCertPool()
		if !caCertPool.AppendCertsFromPEM(caCert) {
			return nil, fmt.Errorf("failed to parse CA PEM from %s", caFile)
		}
		tlsConfig.RootCAs = caCertPool
	}

	// 3. Dial with TLS honoring context cancellation
	tlsDialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: timeout},
		Config:    tlsConfig,
	}
	rawConn, err := tlsDialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}

	socket := wrapTCP(rawConn, timeout, keepAlivePeriod)
	if framed, ok := socket.(*FramedTCPSocket); ok {
		framed.IsTLS = true
		if tlsConn, ok := rawConn.(*tls.Conn); ok {
			framed.VerifiedPeerNames = utils.ExtractVerifiedCertIdentities(tlsConn.ConnectionState())
		}
	}
	return socket, nil
}

func wrapTCP(conn net.Conn, timeout, keepAlivePeriod time.Duration) interfaces.TransportConnection {
	// Note: We deliberately use the 'timeout' for both connection AND subsequent read/writes
	socket := NewFramedTCPSocket(conn, timeout)

	if keepAlivePeriod <= 0 {
		keepAlivePeriod = models.LocalTCPKeepAlivePeriod
	}

	// Apply TCP Optimizations
	// 1. KeepAlive (detect dead peers: 30s local, 15s Docker)
	_ = socket.SetKeepAlive(keepAlivePeriod)

	// 2. NoDelay (Disable Nagle's algorithm for lower latency)
	_ = socket.SetNoDelay(true)

	// 3. Buffer Sizes (High throughput support)
	_ = socket.SetReadBuffer(4 * 1024 * 1024)
	_ = socket.SetWriteBuffer(4 * 1024 * 1024)

	return socket
}
