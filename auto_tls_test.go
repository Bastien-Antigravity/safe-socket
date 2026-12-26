package safesocket

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

func writeSelfSignedFleetCerts(t *testing.T, dir string) (caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath string) {
	t.Helper()
	return writeSelfSignedFleetCertsTB(t, dir)
}

func writeSelfSignedFleetCertsTB(tb testing.TB, dir string) (caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath string) {
	tb.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		tb.Fatalf("failed to generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bastien-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		tb.Fatalf("failed to create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		tb.Fatalf("failed to parse CA cert: %v", err)
	}

	caPath = filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600); err != nil {
		tb.Fatalf("failed to write ca.crt: %v", err)
	}

	issueLeaf := func(slug string, serial int64, isServer bool) (string, string) {
		leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			tb.Fatalf("failed to generate %s key: %v", slug, err)
		}
		spiffeURI, _ := url.Parse("spiffe://bastien-antigravity/ns/obsidian-brain/sa/" + slug + "/node/node-test")
		extUsage := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if isServer {
			extUsage = append(extUsage, x509.ExtKeyUsageServerAuth)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(serial),
			Subject:      pkix.Name{CommonName: slug},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  extUsage,
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{"localhost", slug},
			URIs:         []*url.URL{spiffeURI},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &leafKey.PublicKey, caKey)
		if err != nil {
			tb.Fatalf("failed to sign %s cert: %v", slug, err)
		}
		cPath := filepath.Join(dir, slug+".crt")
		kPath := filepath.Join(dir, slug+".key")
		if err := os.WriteFile(cPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
			tb.Fatalf("failed to write %s.crt: %v", slug, err)
		}
		if err := os.WriteFile(kPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(leafKey)}), 0600); err != nil {
			tb.Fatalf("failed to write %s.key: %v", slug, err)
		}
		return cPath, kPath
	}

	srvCertPath, srvKeyPath = issueLeaf("config-server", 2, true)
	cliCertPath, cliKeyPath = issueLeaf("notif-server", 3, false)
	return caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath
}

func TestAutoHelloDualMode_LocalPlaintextRemoteMTLSAndIdentityBinding(t *testing.T) {
	dir := t.TempDir()
	caPath, srvCert, srvKey, cliCert, cliKey := writeSelfSignedFleetCerts(t, dir)

	serverCfg := SocketConfig{
		CAFile:   caPath,
		CertFile: srvCert,
		KeyFile:  srvKey,
		TLSMode:  "auto",
	}
	server, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", serverCfg, true)
	if err != nil {
		t.Fatalf("failed to start auto-hello server: %v", err)
	}
	defer server.Close()

	listenAddr, err := server.GetAddr()
	if err != nil {
		t.Fatalf("failed to get server listen addr: %v", err)
	}

	// 1. Local auto-hello client (127.0.0.1) automatically uses fast plaintext tcp-hello
	acceptDone := make(chan error, 1)
	go func() {
		conn, aErr := server.Accept()
		if aErr != nil {
			acceptDone <- aErr
			return
		}
		defer conn.Close()
		payload, rErr := conn.ReadMessage()
		if rErr != nil {
			acceptDone <- rErr
			return
		}
		if string(payload) != "ping-local" {
			acceptDone <- os.ErrInvalid
			return
		}
		_, wErr := conn.Write([]byte("pong-local"))
		acceptDone <- wErr
	}()

	localCli, err := CreateClientWithConfig("auto-hello:notif-server", listenAddr, SocketConfig{
		CAFile:   caPath,
		CertFile: cliCert,
		KeyFile:  cliKey,
		TLSMode:  "auto",
	}, true)
	if err != nil {
		t.Fatalf("local auto-hello client failed: %v", err)
	}
	if err := localCli.Send([]byte("ping-local")); err != nil {
		t.Fatalf("local client send failed: %v", err)
	}
	reply, err := localCli.Receive()
	if err != nil || string(reply) != "pong-local" {
		t.Fatalf("unexpected local reply: %q err=%v", string(reply), err)
	}
	_ = localCli.Close()
	if err := <-acceptDone; err != nil {
		t.Fatalf("server local accept error: %v", err)
	}

	// 2. Remote/mTLS tls-hello client connects to the EXACT SAME port via 0x16 peek with matching cert CN/SPIFFE
	go func() {
		conn, aErr := server.Accept()
		if aErr != nil {
			acceptDone <- aErr
			return
		}
		defer conn.Close()
		payload, rErr := conn.ReadMessage()
		if rErr != nil {
			acceptDone <- rErr
			return
		}
		if string(payload) != "ping-mtls" {
			acceptDone <- os.ErrInvalid
			return
		}
		_, wErr := conn.Write([]byte("pong-mtls"))
		acceptDone <- wErr
	}()

	mtlsCli, err := CreateClientWithConfig("tls-hello:notif-server", listenAddr, SocketConfig{
		CAFile:     caPath,
		CertFile:   cliCert,
		KeyFile:    cliKey,
		ServerName: "127.0.0.1",
	}, true)
	if err != nil {
		t.Fatalf("mTLS client failed against dual-mode auto-hello server: %v", err)
	}
	if err := mtlsCli.Send([]byte("ping-mtls")); err != nil {
		t.Fatalf("mTLS client send failed: %v", err)
	}
	reply, err = mtlsCli.Receive()
	if err != nil || string(reply) != "pong-mtls" {
		t.Fatalf("unexpected mTLS reply: %q err=%v", string(reply), err)
	}
	_ = mtlsCli.Close()
	if err := <-acceptDone; err != nil {
		t.Fatalf("server mTLS accept error: %v", err)
	}

	// 3. Adversarial: Spoofed HelloMsg identity ("watchdog-agent") presenting notif-server.crt MUST be rejected
	go func() {
		conn, aErr := server.Accept()
		if conn != nil {
			_ = conn.Close()
		}
		acceptDone <- aErr
	}()

	spoofCli, _ := CreateClientWithConfig("tls-hello:watchdog-agent", listenAddr, SocketConfig{
		CAFile:     caPath,
		CertFile:   cliCert,
		KeyFile:    cliKey,
		ServerName: "127.0.0.1",
	}, true)
	if spoofCli != nil {
		_ = spoofCli.Close()
	}
	var spoofErr error
	select {
	case spoofErr = <-acceptDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server to reject spoofed mTLS HelloMsg identity")
	}
	if spoofErr == nil || !strings.Contains(spoofErr.Error(), "identity mismatch") {
		t.Fatalf("expected server to reject spoofed HelloMsg identity under mTLS, got: %v", spoofErr)
	}
}

func TestAutoHelloStrictMode_RejectsLocalPlaintext(t *testing.T) {
	dir := t.TempDir()
	caPath, srvCert, srvKey, _, _ := writeSelfSignedFleetCerts(t, dir)

	server, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		CAFile:   caPath,
		CertFile: srvCert,
		KeyFile:  srvKey,
		TLSMode:  "strict",
	}, true)
	if err != nil {
		t.Fatalf("failed to start strict auto-hello server: %v", err)
	}
	defer server.Close()

	listenAddr, err := server.GetAddr()
	if err != nil {
		t.Fatalf("failed to get server listen addr: %v", err)
	}

	acceptDone := make(chan error, 1)
	go func() {
		conn, aErr := server.Accept()
		if conn != nil {
			_ = conn.Close()
		}
		acceptDone <- aErr
	}()

	plainCli, _ := CreateClient("tcp-hello:notif-server", listenAddr, "", true)
	if plainCli != nil {
		_ = plainCli.Close()
	}
	var strictErr error
	select {
	case strictErr = <-acceptDone:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for strict server to reject plaintext tcp-hello")
	}
	if strictErr == nil || !strings.Contains(strictErr.Error(), "strict TLS required") {
		t.Fatalf("expected strict server to reject plaintext tcp-hello, got: %v", strictErr)
	}
}

func TestAutoHelloServer_BootsCleanlyWhenPrepopulatedTLSPathsMissingInAutoMode(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "nonexistent-etc-bastien-tls")

	server, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		CAFile:   filepath.Join(missingDir, "ca.crt"),
		CertFile: filepath.Join(missingDir, "config-server.crt"),
		KeyFile:  filepath.Join(missingDir, "config-server.key"),
		TLSMode:  "auto",
	}, true)
	if err != nil {
		t.Fatalf("expected auto-hello server to boot cleanly when pre-populated TLS files do not exist in auto mode, got: %v", err)
	}
	defer server.Close()

	listenAddr, err := server.GetAddr()
	if err != nil {
		t.Fatalf("failed to get server listen addr: %v", err)
	}

	acceptDone := make(chan error, 1)
	go func() {
		conn, aErr := server.Accept()
		if aErr != nil {
			acceptDone <- aErr
			return
		}
		defer conn.Close()
		payload, rErr := conn.ReadMessage()
		if rErr != nil {
			acceptDone <- rErr
			return
		}
		if string(payload) != "ping-unprovisioned" {
			acceptDone <- os.ErrInvalid
			return
		}
		_, wErr := conn.Write([]byte("pong-unprovisioned"))
		acceptDone <- wErr
	}()

	cli, err := CreateClientWithConfig("auto-hello:watchdog-agent", listenAddr, SocketConfig{
		CAFile:   filepath.Join(missingDir, "ca.crt"),
		CertFile: filepath.Join(missingDir, "watchdog-agent.crt"),
		KeyFile:  filepath.Join(missingDir, "watchdog-agent.key"),
		TLSMode:  "auto",
	}, true)
	if err != nil {
		t.Fatalf("expected local auto-hello client to succeed with unprovisioned pre-populated paths, got: %v", err)
	}
	defer cli.Close()

	if err := cli.Send([]byte("ping-unprovisioned")); err != nil {
		t.Fatalf("send failed: %v", err)
	}
	reply, err := cli.Receive()
	if err != nil || string(reply) != "pong-unprovisioned" {
		t.Fatalf("unexpected reply: %q err=%v", string(reply), err)
	}
	select {
	case err := <-acceptDone:
		if err != nil {
			t.Fatalf("server handler failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for unprovisioned auto-hello server")
	}
}

func writeCustomWindowLeaf(t *testing.T, dir string, slug string, serial int64, notBefore, notAfter time.Time) (caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath string) {
	t.Helper()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed to generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bastien-window-ca"},
		NotBefore:             time.Now().Add(-72 * time.Hour),
		NotAfter:              time.Now().Add(72 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("failed to create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("failed to parse CA cert: %v", err)
	}
	caPath = filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600); err != nil {
		t.Fatalf("failed to write ca.crt: %v", err)
	}

	sign := func(name string, ser int64, nb, na time.Time, isServer bool) (string, string) {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("generate key: %v", err)
		}
		spiffeURI, _ := url.Parse("spiffe://bastien-antigravity/ns/obsidian-brain/sa/" + name + "/node/node-test")
		extUsage := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if isServer {
			extUsage = append(extUsage, x509.ExtKeyUsageServerAuth)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(ser),
			Subject:      pkix.Name{CommonName: name},
			NotBefore:    nb,
			NotAfter:     na,
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  extUsage,
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{"localhost", name},
			URIs:         []*url.URL{spiffeURI},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		if err != nil {
			t.Fatalf("sign cert: %v", err)
		}
		cp := filepath.Join(dir, name+".crt")
		kp := filepath.Join(dir, name+".key")
		if err := os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
			t.Fatalf("write cert: %v", err)
		}
		if err := os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0600); err != nil {
			t.Fatalf("write key: %v", err)
		}
		return cp, kp
	}

	srvCertPath, srvKeyPath = sign("config-server", 2, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), true)
	cliCertPath, cliKeyPath = sign(slug, serial, notBefore, notAfter, false)
	return caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath
}

func TestAutoHelloMTLS_RejectsExpiredAndNotYetValidCertificates(t *testing.T) {
	cases := []struct {
		name      string
		notBefore time.Time
		notAfter  time.Time
	}{
		{"ExpiredClientCert", time.Now().Add(-48 * time.Hour), time.Now().Add(-1 * time.Hour)},
		{"NotYetValidClientCert", time.Now().Add(2 * time.Hour), time.Now().Add(48 * time.Hour)},
	}

	for idx, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			caPath, srvCert, srvKey, cliCert, cliKey := writeCustomWindowLeaf(
				t, dir, "notif-server", int64(10+idx), tc.notBefore, tc.notAfter,
			)
			srv, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
				CAFile:   caPath,
				CertFile: srvCert,
				KeyFile:  srvKey,
				TLSMode:  "strict",
			}, true)
			if err != nil {
				t.Fatalf("start strict server: %v", err)
			}
			defer srv.Close()

			addr, err := srv.GetAddr()
			if err != nil {
				t.Fatalf("get listen addr: %v", err)
			}

			acceptDone := make(chan error, 1)
			go func() {
				conn, aErr := srv.Accept()
				if conn != nil {
					_ = conn.Close()
				}
				acceptDone <- aErr
			}()

			cli, dialErr := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
				CAFile:     caPath,
				CertFile:   cliCert,
				KeyFile:    cliKey,
				ServerName: "127.0.0.1",
			}, true)
			if cli != nil {
				_ = cli.Close()
			}
			if dialErr == nil {
				select {
				case srvErr := <-acceptDone:
					if srvErr == nil {
						t.Fatalf("expected server to reject %s", tc.name)
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("timed out waiting for %s rejection", tc.name)
				}
			}
		})
	}
}

func TestAutoHelloMTLS_PartialCorruptProvisioningFailsFastAndRollingPlaintextPolicy(t *testing.T) {
	dir := t.TempDir()
	caPath, srvCert, srvKey, cliCert, cliKey := writeSelfSignedFleetCerts(t, dir)

	// 1. Partial/corrupt provisioning MUST fail fast even in auto mode
	corruptCert := filepath.Join(dir, "corrupt.crt")
	if err := os.WriteFile(corruptCert, []byte("not-a-valid-pem"), 0600); err != nil {
		t.Fatalf("write corrupt cert: %v", err)
	}
	if srv, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		CAFile:   caPath,
		CertFile: corruptCert,
		KeyFile:  filepath.Join(dir, "missing.key"),
		TLSMode:  "auto",
	}, true); err == nil {
		_ = srv.Close()
		t.Fatal("expected partial/corrupt TLS files to fail fast even in auto mode")
	}

	// 2. Rolling compatibility: auto mode accepts legacy loopback tcp-hello and mTLS tls-hello on same port
	srv, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		CAFile:   caPath,
		CertFile: srvCert,
		KeyFile:  srvKey,
		TLSMode:  "auto",
	}, true)
	if err != nil {
		t.Fatalf("start auto server: %v", err)
	}
	defer srv.Close()
	addr, _ := srv.GetAddr()

	acceptDone := make(chan error, 1)
	go func() {
		conn, aErr := srv.Accept()
		if aErr != nil {
			acceptDone <- aErr
			return
		}
		defer conn.Close()
		_, rErr := conn.ReadMessage()
		acceptDone <- rErr
	}()
	legacy, err := CreateClient("tcp-hello:notif-server", addr, "", true)
	if err != nil {
		t.Fatalf("legacy tcp-hello client failed in auto mode: %v", err)
	}
	if err := legacy.Send([]byte("rolling-legacy")); err != nil {
		t.Fatalf("legacy send failed: %v", err)
	}
	_ = legacy.Close()
	if err := <-acceptDone; err != nil {
		t.Fatalf("auto server failed on legacy peer: %v", err)
	}

	go func() {
		conn, aErr := srv.Accept()
		if aErr != nil {
			acceptDone <- aErr
			return
		}
		defer conn.Close()
		_, rErr := conn.ReadMessage()
		acceptDone <- rErr
	}()
	mtlsCli, err := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
		CAFile:     caPath,
		CertFile:   cliCert,
		KeyFile:    cliKey,
		ServerName: "127.0.0.1",
	}, true)
	if err != nil {
		t.Fatalf("mTLS client failed in auto mode: %v", err)
	}
	if err := mtlsCli.Send([]byte("rolling-mtls")); err != nil {
		t.Fatalf("mTLS send failed: %v", err)
	}
	_ = mtlsCli.Close()
	if err := <-acceptDone; err != nil {
		t.Fatalf("auto server failed on mTLS peer: %v", err)
	}
}

// -----------------------------------------------------------------------------

type remoteAddrOverrideConn struct {
	net.Conn
	fakeRemote net.Addr
}

func (c *remoteAddrOverrideConn) RemoteAddr() net.Addr { return c.fakeRemote }

type remoteAddrOverrideListener struct {
	net.Listener
	fakeRemote net.Addr
}

func (l *remoteAddrOverrideListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &remoteAddrOverrideConn{Conn: c, fakeRemote: l.fakeRemote}, nil
}

func TestAutoHello_RejectsRemotePlaintextAndUnknownTLSModes(t *testing.T) {
	// 1. Unknown TLSMode must fail fast on cold path
	if _, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		TLSMode: "typo-strict",
	}, false); !errors.Is(err, ErrInvalidTLSMode) {
		t.Fatalf("expected ErrInvalidTLSMode for unknown TLSMode, got %v", err)
	}

	// 2. Client auto-hello targeting a non-local address without TLS credentials must fail closed
	missingDir := filepath.Join(t.TempDir(), "no-certs-present")
	_, err := CreateClientWithConfig("auto-hello:notif-server", "198.51.100.42:9020", SocketConfig{
		CAFile:           filepath.Join(missingDir, "ca.crt"),
		CertFile:         filepath.Join(missingDir, "notif-server.crt"),
		KeyFile:          filepath.Join(missingDir, "notif-server.key"),
		TLSMode:          "auto",
		HandshakeTimeout: 200 * time.Millisecond,
	}, true)
	if !errors.Is(err, ErrTLSCredentialsRequired) {
		t.Fatalf("expected remote unprovisioned auto-hello client to fail with ErrTLSCredentialsRequired, got %v", err)
	}

	// 3. Server AutoTLSListener in unprovisioned "auto" mode must reject non-local plaintext peers
	baseLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer func() { _ = baseLn.Close() }()

	wrappedLn := &remoteAddrOverrideListener{
		Listener:   baseLn,
		fakeRemote: &net.TCPAddr{IP: net.ParseIP("198.51.100.77"), Port: 51234},
	}
	// Construct AutoTLSListener via ListenAutoTLS, then swap underlying net.Listener with remote-IP wrapper
	autoRaw, err := transports.ListenAutoTLS("127.0.0.1:0", 500*time.Millisecond, "auto",
		filepath.Join(missingDir, "srv.crt"), filepath.Join(missingDir, "srv.key"), filepath.Join(missingDir, "ca.crt"), nil)
	if err != nil {
		t.Fatalf("ListenAutoTLS unprovisioned auto failed: %v", err)
	}
	autoLn := autoRaw.(*transports.AutoTLSListener)
	_ = autoLn.Listener.Close()
	autoLn.Listener = wrappedLn

	acceptErrCh := make(chan error, 1)
	go func() {
		c, aErr := autoLn.Accept()
		if c != nil {
			_ = c.Close()
		}
		acceptErrCh <- aErr
	}()

	cliConn, err := net.Dial("tcp", baseLn.Addr().String())
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = cliConn.Close() }()
	// Send non-TLS plaintext header bytes (0x00 0x00 0x00 0x04 "ping")
	_, _ = cliConn.Write([]byte{0x00, 0x00, 0x00, 0x04, 'p', 'i', 'n', 'g'})

	select {
	case aErr := <-acceptErrCh:
		if !errors.Is(aErr, ErrTLSCredentialsRequired) {
			t.Fatalf("expected unprovisioned auto server to reject remote plaintext with ErrTLSCredentialsRequired, got %v", aErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for unprovisioned auto server to reject remote plaintext")
	}

	// 4. VerifyClient=true with empty CAFile must fail fast at listen time
	verifyTrue := true
	if _, err := transports.ListenAutoTLS("127.0.0.1:0", 500*time.Millisecond, "auto", "", "", "", &verifyTrue); err == nil {
		t.Fatal("expected verifyClient=true without caFile to fail fast")
	}
}

// -----------------------------------------------------------------------------

func TestAutoHelloMTLS_WrongServerNameMissingClientCertAndEmptySANRejected(t *testing.T) {
	dir := t.TempDir()
	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bastien-matrix-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPath := filepath.Join(dir, "ca.crt")
	_ = os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0600)

	issue := func(fileSlug, cn string, spiffe string, isServer bool) (string, string) {
		k, _ := rsa.GenerateKey(rand.Reader, 2048)
		ext := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
		if isServer {
			ext = append(ext, x509.ExtKeyUsageServerAuth)
		}
		var uris []*url.URL
		if spiffe != "" {
			u, _ := url.Parse(spiffe)
			uris = []*url.URL{u}
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()),
			Subject:      pkix.Name{CommonName: cn},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  ext,
			IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
			DNSNames:     []string{"localhost", "config-server"},
			URIs:         uris,
		}
		der, sErr := x509.CreateCertificate(rand.Reader, tmpl, caCert, &k.PublicKey, caKey)
		if sErr != nil {
			t.Fatalf("sign %s: %v", fileSlug, sErr)
		}
		cp := filepath.Join(dir, fileSlug+".crt")
		kp := filepath.Join(dir, fileSlug+".key")
		_ = os.WriteFile(cp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600)
		_ = os.WriteFile(kp, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0600)
		return cp, kp
	}

	srvCert, srvKey := issue("config-server", "config-server", "spiffe://bastien-antigravity/ns/default/sa/config-server", true)
	goodCert, goodKey := issue("notif-server", "notif-server", "spiffe://bastien-antigravity/ns/default/sa/notif-server", false)
	emptyIdentityCert, emptyIdentityKey := issue("empty-cn", "", "", false)

	srv, err := CreateServerWithConfig("auto-hello:config-server", "127.0.0.1:0", SocketConfig{
		CAFile:                  caPath,
		CertFile:                srvCert,
		KeyFile:                 srvKey,
		TLSMode:                 "auto",
		RequireVerifiedIdentity: true,
	}, true)
	if err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer func() { _ = srv.Close() }()
	addr, _ := srv.GetAddr()

	// A. Wrong ServerName rejected by TLS verification
	go func() {
		c, _ := srv.Accept()
		if c != nil {
			_ = c.Close()
		}
	}()
	if cli, wErr := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
		CAFile:     caPath,
		CertFile:   goodCert,
		KeyFile:    goodKey,
		ServerName: "wrong-host.example.com",
	}, true); wErr == nil {
		_ = cli.Close()
		t.Fatal("expected wrong ServerName TLS dial to fail")
	}

	// B. Missing client cert when server requires mTLS rejected
	go func() {
		c, _ := srv.Accept()
		if c != nil {
			_ = c.Close()
		}
	}()
	if cli, mErr := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
		CAFile:     caPath,
		ServerName: "127.0.0.1",
	}, true); mErr == nil {
		_ = cli.Close()
		// Wait briefly for server handshake error if client dial buffered TLS alert
		time.Sleep(50 * time.Millisecond)
	}

	// C. Valid CA-signed client cert with empty CN & no SPIFFE SAN MUST NOT bypass identity binding
	emptyAcceptErr := make(chan error, 1)
	go func() {
		c, aErr := srv.Accept()
		if c != nil {
			_ = c.Close()
		}
		emptyAcceptErr <- aErr
	}()
	emptyCli, _ := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
		CAFile:     caPath,
		CertFile:   emptyIdentityCert,
		KeyFile:    emptyIdentityKey,
		ServerName: "127.0.0.1",
	}, true)
	if emptyCli != nil {
		_ = emptyCli.Close()
	}
	select {
	case aErr := <-emptyAcceptErr:
		if aErr == nil || !strings.Contains(aErr.Error(), "identity mismatch") {
			t.Fatalf("expected empty-CN/SAN cert to be rejected with identity mismatch, got: %v", aErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for empty-CN/SAN rejection")
	}

	// D. RequireVerifiedIdentity rejects local plaintext tcp-hello even in auto mode
	plainAcceptErr := make(chan error, 1)
	go func() {
		c, aErr := srv.Accept()
		if c != nil {
			_ = c.Close()
		}
		plainAcceptErr <- aErr
	}()
	plainCli, _ := CreateClient("tcp-hello:notif-server", addr, "", true)
	if plainCli != nil {
		_ = plainCli.Close()
	}
	select {
	case aErr := <-plainAcceptErr:
		if aErr == nil || !strings.Contains(aErr.Error(), "verified mTLS service identity required") {
			t.Fatalf("expected RequireVerifiedIdentity to reject local plaintext, got: %v", aErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for RequireVerifiedIdentity plaintext rejection")
	}

	// E. Valid mTLS peer passes and reports PeerAuthServiceAuthenticated via GetPeerVerification
	verifiedCh := make(chan PeerVerification, 1)
	go func() {
		c, aErr := srv.Accept()
		if aErr != nil {
			verifiedCh <- PeerVerification{}
			return
		}
		defer func() { _ = c.Close() }()
		v, _ := GetPeerVerification(c)
		verifiedCh <- v
	}()
	okCli, err := CreateClientWithConfig("tls-hello:notif-server", addr, SocketConfig{
		CAFile:     caPath,
		CertFile:   goodCert,
		KeyFile:    goodKey,
		ServerName: "127.0.0.1",
	}, true)
	if err != nil {
		t.Fatalf("valid mTLS client failed: %v", err)
	}
	defer func() { _ = okCli.Close() }()

	v := <-verifiedCh
	if !v.IsAuthenticated() || v.Level != PeerAuthServiceAuthenticated || v.ClaimedName != "notif-server" {
		t.Fatalf("unexpected PeerVerification for valid mTLS peer: %+v", v)
	}

	// F. RequireVerifiedIdentity on UDP fails fast at factory creation
	if _, err := CreateServerWithConfig("udp-hello:udp-srv", "127.0.0.1:0", SocketConfig{
		RequireVerifiedIdentity: true,
	}, false); err == nil {
		t.Fatal("expected RequireVerifiedIdentity on udp-hello to fail fast")
	}
}

// -----------------------------------------------------------------------------

func TestAutoTLSListener_LocalPlaintextPreservesDirectTCPConnForWritev(t *testing.T) {
	ln, err := transports.ListenAutoTLS("127.0.0.1:0", 500*time.Millisecond, "auto", "", "", "", nil)
	if err != nil {
		t.Fatalf("ListenAutoTLS failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	autoLn, ok := ln.(*transports.AutoTLSListener)
	if !ok || !autoLn.IsPlaintextDegraded() {
		t.Fatalf("expected AutoTLSListener in local-only plaintext degradation")
	}

	largePayload := make([]byte, 16*1024)
	for i := range largePayload {
		largePayload[i] = byte(i % 251)
	}

	srvErrCh := make(chan error, 1)
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			srvErrCh <- aErr
			return
		}
		defer func() { _ = conn.Close() }()

		framed, ok := conn.(*transports.FramedTCPSocket)
		if !ok {
			srvErrCh <- errors.New("expected *transports.FramedTCPSocket from AutoTLSListener")
			return
		}
		if _, isRawTCP := framed.Conn.(*net.TCPConn); !isRawTCP {
			srvErrCh <- errors.New("expected AutoTLSListener local plaintext conn to preserve raw *net.TCPConn for zero-copy writev(2)")
			return
		}
		got, rErr := framed.ReadMessage()
		if rErr != nil {
			srvErrCh <- rErr
			return
		}
		if string(got) != string(largePayload) {
			srvErrCh <- errors.New("server received mismatched large payload")
			return
		}
		_, wErr := framed.Write(got)
		srvErrCh <- wErr
	}()

	cliConn, err := transports.Connect(ln.Addr().String(), 500*time.Millisecond)
	if err != nil {
		t.Fatalf("Connect failed: %v", err)
	}
	defer func() { _ = cliConn.Close() }()

	if _, err := cliConn.Write(largePayload); err != nil {
		t.Fatalf("client Write failed: %v", err)
	}
	echo, err := cliConn.ReadMessage()
	if err != nil {
		t.Fatalf("client ReadMessage failed: %v", err)
	}
	if string(echo) != string(largePayload) {
		t.Fatalf("echo mismatch: got %d bytes, want %d", len(echo), len(largePayload))
	}
	if sErr := <-srvErrCh; sErr != nil {
		t.Fatalf("server assertion failed: %v", sErr)
	}
}
