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
	"net"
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
