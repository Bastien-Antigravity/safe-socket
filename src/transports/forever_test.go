package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Validates timeout parity and infinite (forever) timeout configurations across transports.
//
// DATA FLOW:
// 1. Input: Transports configured with 0 timeout (forever).
// 2. Logic: Asserts that sockets do not prematurely time out when idle.
// 3. Output: Pass/fail unit test assertions.
//
// KEY PARAMETERS:
// - t: Testing handle.
// =============================================================================

import (
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------

func TestForeverTimeoutParity(t *testing.T) {
	t.Run("TCP_Forever", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()

		srvErrCh := make(chan error, 1)
		go func() {
			conn, aErr := ln.Accept()
			if aErr != nil {
				srvErrCh <- aErr
				return
			}
			sock := NewFramedTCPSocket(conn, 100*time.Millisecond)
			_ = sock.SetIdleTimeout(0)
			time.Sleep(500 * time.Millisecond)
			buf := make([]byte, 10)
			_, rErr := sock.Read(buf)
			_ = sock.Close()
			srvErrCh <- rErr
		}()

		clientConn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("TCP dial failed: %v", err)
		}
		clientSock := NewFramedTCPSocket(clientConn, 0)
		time.Sleep(400 * time.Millisecond)

		_, err = clientSock.Write([]byte("hello"))
		if err != nil {
			t.Errorf("TCP should not timeout after SetIdleTimeout(0), got: %v", err)
		}
		_ = clientSock.Close()
		if sErr := <-srvErrCh; sErr != nil {
			t.Errorf("TCP server should not timeout after SetIdleTimeout(0), got: %v", sErr)
		}
	})

	t.Run("UDP_Forever", func(t *testing.T) {
		addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		serverConn, err := net.ListenUDP("udp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = serverConn.Close() }()

		srvErrCh := make(chan error, 1)
		go func() {
			sock := NewUdpSocket(serverConn, 100*time.Millisecond)
			_ = sock.SetIdleTimeout(0)
			time.Sleep(500 * time.Millisecond)
			buf := make([]byte, 1024)
			_, rErr := sock.Read(buf)
			srvErrCh <- rErr
		}()

		clientConn, err := net.DialUDP("udp", nil, serverConn.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatalf("UDP dial failed: %v", err)
		}
		clientSock := NewUdpSocket(clientConn, 0)
		time.Sleep(400 * time.Millisecond)

		_, err = clientSock.Write([]byte("hello"))
		if err != nil {
			t.Errorf("UDP should not timeout after SetIdleTimeout(0), got: %v", err)
		}
		_ = clientSock.Close()
		if sErr := <-srvErrCh; sErr != nil {
			t.Errorf("UDP server should not timeout after SetIdleTimeout(0), got: %v", sErr)
		}
	})
}

// -----------------------------------------------------------------------------

func TestNegativeIdleTimeoutClearsExistingDeadline(t *testing.T) {
	t.Run("FramedTCP_NegativeDisablesDeadline", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = ln.Close() }()

		srvErrCh := make(chan error, 1)
		go func() {
			conn, aErr := ln.Accept()
			if aErr != nil {
				srvErrCh <- aErr
				return
			}
			sock := NewFramedTCPSocket(conn, 60*time.Millisecond)
			_ = sock.SetIdleTimeout(-1 * time.Second)
			time.Sleep(180 * time.Millisecond)
			_, rErr := sock.ReadMessage()
			_ = sock.Close()
			srvErrCh <- rErr
		}()

		clientConn, err := net.Dial("tcp", ln.Addr().String())
		if err != nil {
			t.Fatalf("TCP dial failed: %v", err)
		}
		clientSock := NewFramedTCPSocket(clientConn, 60*time.Millisecond)
		_ = clientSock.SetIdleTimeout(-1 * time.Second)
		time.Sleep(180 * time.Millisecond)

		if _, err = clientSock.Write([]byte("after-neg-disable")); err != nil {
			t.Errorf("TCP Write should not timeout after SetIdleTimeout(-1s), got: %v", err)
		}
		_ = clientSock.Close()
		if sErr := <-srvErrCh; sErr != nil {
			t.Errorf("TCP Read should not timeout after SetIdleTimeout(-1s), got: %v", sErr)
		}
	})

	t.Run("UDP_NegativeDisablesDeadline", func(t *testing.T) {
		addr, err := net.ResolveUDPAddr("udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		serverConn, err := net.ListenUDP("udp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = serverConn.Close() }()

		srvErrCh := make(chan error, 1)
		go func() {
			sock := NewUdpSocket(serverConn, 60*time.Millisecond)
			_ = sock.SetIdleTimeout(-1 * time.Second)
			time.Sleep(180 * time.Millisecond)
			buf := make([]byte, 128)
			_, rErr := sock.Read(buf)
			srvErrCh <- rErr
		}()

		clientConn, err := net.DialUDP("udp", nil, serverConn.LocalAddr().(*net.UDPAddr))
		if err != nil {
			t.Fatalf("UDP dial failed: %v", err)
		}
		clientSock := NewUdpSocket(clientConn, 60*time.Millisecond)
		_ = clientSock.SetIdleTimeout(-1 * time.Second)
		time.Sleep(180 * time.Millisecond)

		if _, err = clientSock.Write([]byte("udp-after-neg")); err != nil {
			t.Errorf("UDP Write should not timeout after SetIdleTimeout(-1s), got: %v", err)
		}
		_ = clientSock.Close()
		if sErr := <-srvErrCh; sErr != nil {
			t.Errorf("UDP Read should not timeout after SetIdleTimeout(-1s), got: %v", sErr)
		}
	})
}

// -----------------------------------------------------------------------------

func TestUdpTransientSession_ConcurrentCloseWriteAndSharedListenerSafety(t *testing.T) {
	lnRaw, err := ListenUDP("127.0.0.1:0", 2*time.Second)
	if err != nil {
		t.Fatalf("ListenUDP failed: %v", err)
	}
	ln := lnRaw.(*UdpListener)
	defer func() { _ = ln.Close() }()

	peer1Conn, err := net.DialUDP("udp", nil, ln.Addr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("DialUDP peer1 failed: %v", err)
	}
	peer1 := NewUdpSocket(peer1Conn, 2*time.Second)
	defer func() { _ = peer1.Close() }()

	if _, err := peer1.Write([]byte("hello-peer1")); err != nil {
		t.Fatalf("peer1 initial write failed: %v", err)
	}

	sess1, err := ln.Accept()
	if err != nil {
		t.Fatalf("Accept peer1 failed: %v", err)
	}
	if _, err := sess1.ReadMessage(); err != nil {
		t.Fatalf("sess1 ReadMessage failed: %v", err)
	}
	if _, err := sess1.Write([]byte("reply-peer1")); err != nil {
		t.Fatalf("sess1 reply write failed: %v", err)
	}

	// Connected client ReadMessage must NOT corrupt subsequent Write on macOS/Linux
	if msg, err := peer1.ReadMessage(); err != nil || string(msg) != "reply-peer1" {
		t.Fatalf("peer1 ReadMessage = %q err=%v, want reply-peer1", string(msg), err)
	}
	if _, err := peer1.Write([]byte("second-from-peer1")); err != nil {
		t.Fatalf("connected client Write after ReadMessage failed: %v", err)
	}

	// Concurrent Write / LocalAddr / RemoteAddr / Close on transient session must be race-free
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				_, _ = sess1.Write([]byte("race-check"))
				_ = sess1.LocalAddr()
				_ = sess1.RemoteAddr()
			}
		}()
	}
	time.Sleep(2 * time.Millisecond)
	_ = sess1.Close()
	wg.Wait()

	if _, err := sess1.Write([]byte("after-close")); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("expected net.ErrClosed writing to closed transient session, got %v", err)
	}

	// Shared UDP listener must remain open and accept a second independent peer
	peer2Conn, err := net.DialUDP("udp", nil, ln.Addr().(*net.UDPAddr))
	if err != nil {
		t.Fatalf("DialUDP peer2 failed: %v", err)
	}
	defer func() { _ = peer2Conn.Close() }()

	if _, err := peer2Conn.Write([]byte("hello-peer2")); err != nil {
		t.Fatalf("peer2 write failed: %v", err)
	}
	sess2, err := ln.Accept()
	if err != nil {
		t.Fatalf("shared UDP listener failed to accept peer2 after sess1 Close: %v", err)
	}
	defer func() { _ = sess2.Close() }()

	got, err := sess2.ReadMessage()
	if err != nil || string(got) != "hello-peer2" {
		t.Fatalf("sess2 ReadMessage = %q err=%v, want hello-peer2", string(got), err)
	}
}
