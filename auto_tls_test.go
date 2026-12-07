package safesocket

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeSelfSignedFleetCerts(t *testing.T, dir string) (caPath, srvCertPath, srvKeyPath, cliCertPath, cliKeyPath string) {
	t.Helper()

	caKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("failed to generate CA key: %v", err)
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

	issueLeaf := func(slug string, serial int64, isServer bool) (string, string) {
		leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatalf("failed to generate %s key: %v", slug, err)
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
			t.Fatalf("failed to sign %s cert: %v", slug, err)
		}
		cPath := filepath.Join(dir, slug+".crt")
		kPath := filepath.Join(dir, slug+".key")
		if err := os.WriteFile(cPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
			t.Fatalf("failed to write %s.crt: %v", slug, err)
		}
		if err := os.WriteFile(kPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(leafKey)}), 0600); err != nil {
			t.Fatalf("failed to write %s.key: %v", slug, err)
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
