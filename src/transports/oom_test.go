package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests verifying Out-Of-Memory (OOM) boundary protection in framed TCP sockets.
//
// DATA FLOW:
// 1. Input: Malicious frame length header exceeding MaxPayloadSize (64MB).
// 2. Logic: Asserts that transport detects payload boundary violation and drops connection.
// 3. Output: Pass/fail unit test assertions.
//
// KEY PARAMETERS:
// - t: Testing handle.
// =============================================================================

import (
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

func TestOOMProtection(t *testing.T) {
	// 1. Start a real listener
	addr := "127.0.0.1:0"
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if strings.Contains(err.Error(), "operation not permitted") {
			t.Skipf("Loopback listen not permitted in sandbox: %v", err)
		}
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	actualAddr := ln.Addr().String()

	// 2. Accept loop in background
	errChan := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		socket := NewFramedTCPSocket(conn, 1*time.Second)
		_, err = socket.ReadMessage()
		errChan <- err
	}()

	// 3. Client: Send an oversized header
	client, err := net.Dial("tcp", actualAddr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	// Send 70MB length (Max is 64MB)
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, 70*1024*1024)
	_, _ = client.Write(header)

	// 4. Verify the server dropped the connection with ErrFrameTooLarge
	select {
	case err := <-errChan:
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge for oversized payload, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("timeout waiting for server to reject connection")
	}
}

// -----------------------------------------------------------------------------

func TestOOMProtection_ClosesCorruptedStream_InMemory(t *testing.T) {
	t.Run("ReadMessage", func(t *testing.T) {
		serverConn, clientConn := net.Pipe()
		defer func() { _ = clientConn.Close() }()
		defer func() { _ = serverConn.Close() }()

		sock := NewFramedTCPSocket(serverConn, 0)

		writeErr := make(chan error, 1)
		go func() {
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], MaxPayloadSize+1)
			if _, err := clientConn.Write(header[:]); err != nil {
				writeErr <- err
				return
			}
			// Attempt to send trailing bytes after oversized frame; peer close should unblock/fail it
			valid := make([]byte, 9)
			binary.BigEndian.PutUint32(valid[:4], 5)
			copy(valid[4:], "hello")
			_, err := clientConn.Write(valid)
			writeErr <- err
		}()

		_, err := sock.ReadMessage()
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", err)
		}

		// Subsequent read must fail cleanly because underlying Conn was closed
		if _, err2 := sock.ReadMessage(); err2 == nil {
			t.Fatal("expected second ReadMessage after oversized frame to fail on closed stream")
		}

		select {
		case wErr := <-writeErr:
			if wErr == nil {
				t.Fatal("expected peer write of trailing bytes to fail once receiver closed Conn")
			}
		case <-time.After(1 * time.Second):
			t.Fatal("timed out waiting for peer write to abort after receiver close")
		}
	})

	t.Run("Read", func(t *testing.T) {
		serverConn, clientConn := net.Pipe()
		defer func() { _ = clientConn.Close() }()
		defer func() { _ = serverConn.Close() }()

		sock := NewFramedTCPSocket(serverConn, 0)

		go func() {
			var header [4]byte
			binary.BigEndian.PutUint32(header[:], MaxPayloadSize+1)
			_, _ = clientConn.Write(header[:])
		}()

		buf := make([]byte, 64)
		_, err := sock.Read(buf)
		if !errors.Is(err, ErrFrameTooLarge) {
			t.Fatalf("expected ErrFrameTooLarge, got %v", err)
		}

		// Conn must be closed so peer writes fail immediately
		if _, wErr := clientConn.Write([]byte{1, 2, 3}); wErr == nil {
			t.Fatal("expected peer write to fail after Read closed corrupted Conn")
		}
	})
}
