package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests verifying framed TCP connection read/write symmetry, payload integrity
// across varying buffer sizes, consecutive frame streams, and short buffer recovery.
//
// DATA FLOW:
// 1. Input: Byte payloads spanning edge cases (0B, 1B, 1KB, 64KB, 1MB).
// 2. Logic: Writes frames through FramedTCPSocket and verifies Read & ReadMessage output.
// 3. Output: Pass/fail assertions validating wire format parity and zero regression.
//
// KEY PARAMETERS:
// - t: Testing handle.
// =============================================================================

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------

func TestFramedTCP_WriteRead_VaryingSizes(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	testPayloadSizes := []int{1, 4, 128, 1024, 65536, 524288}

	for _, size := range testPayloadSizes {
		t.Run(fmt.Sprintf("%dB", size), func(t *testing.T) {
			payload := make([]byte, size)
			_, _ = rand.Read(payload)

			srvErrCh := make(chan error, 1)
			go func() {
				conn, aErr := ln.Accept()
				if aErr != nil {
					srvErrCh <- fmt.Errorf("server accept error: %w", aErr)
					return
				}
				defer func() { _ = conn.Close() }()

				serverSock := NewFramedTCPSocket(conn, 2*time.Second)

				// 1. Read with Read()
				buf := make([]byte, size+100)
				n, rErr := serverSock.Read(buf)
				if rErr != nil {
					srvErrCh <- fmt.Errorf("server Read failed: %w", rErr)
					return
				}
				if n != size {
					srvErrCh <- fmt.Errorf("expected %d bytes read, got %d", size, n)
					return
				}
				if !bytes.Equal(buf[:n], payload) {
					srvErrCh <- errors.New("payload mismatch on Read")
					return
				}

				// 2. Echo back with ReadMessage counterpart
				msg, rErr := serverSock.ReadMessage()
				if rErr != nil {
					srvErrCh <- fmt.Errorf("server ReadMessage failed: %w", rErr)
					return
				}
				if len(msg) != size {
					srvErrCh <- fmt.Errorf("expected ReadMessage size %d, got %d", size, len(msg))
					return
				}
				if !bytes.Equal(msg, payload) {
					srvErrCh <- errors.New("payload mismatch on ReadMessage")
					return
				}

				// Echo back
				wN, wErr := serverSock.Write(msg)
				if wErr != nil {
					srvErrCh <- fmt.Errorf("server Write failed: %w", wErr)
					return
				}
				if wN != size {
					srvErrCh <- fmt.Errorf("server Write returned %d, expected %d", wN, size)
					return
				}
				srvErrCh <- nil
			}()

			clientConn, err := net.Dial("tcp", ln.Addr().String())
			if err != nil {
				t.Fatalf("Client dial failed: %v", err)
			}
			defer func() { _ = clientConn.Close() }()

			clientSock := NewFramedTCPSocket(clientConn, 2*time.Second)

			// 1. Client writes payload for server.Read()
			n, err := clientSock.Write(payload)
			if err != nil {
				t.Fatalf("Client Write 1 failed: %v", err)
			}
			if n != size {
				t.Fatalf("Client Write returned %d, expected %d", n, size)
			}

			// 2. Client writes payload for server.ReadMessage()
			n, err = clientSock.Write(payload)
			if err != nil {
				t.Fatalf("Client Write 2 failed: %v", err)
			}
			if n != size {
				t.Fatalf("Client Write returned %d, expected %d", n, size)
			}

			// 3. Client reads echo
			echoBuf := make([]byte, size)
			echoN, err := clientSock.Read(echoBuf)
			if err != nil {
				t.Fatalf("Client Read echo failed: %v", err)
			}
			if echoN != size {
				t.Fatalf("Echo byte count %d != size %d", echoN, size)
			}
			if !bytes.Equal(echoBuf, payload) {
				t.Fatalf("Echo payload mismatch")
			}

			if err := <-srvErrCh; err != nil {
				t.Fatal(err)
			}
		})
	}
}

// -----------------------------------------------------------------------------

func TestFramedTCP_ConsecutiveFrames(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	const frameCount = 100
	done := make(chan struct{})

	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			t.Errorf("Server accept error: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()

		serverSock := NewFramedTCPSocket(conn, 2*time.Second)
		for i := 0; i < frameCount; i++ {
			msg, err := serverSock.ReadMessage()
			if err != nil {
				t.Errorf("Frame %d ReadMessage error: %v", i, err)
				return
			}
			expected := []byte{byte(i % 256), 0xAA, 0xBB}
			if !bytes.Equal(msg, expected) {
				t.Errorf("Frame %d mismatch: got %v, want %v", i, msg, expected)
				return
			}
		}
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Client dial failed: %v", err)
	}
	defer func() { _ = clientConn.Close() }()

	clientSock := NewFramedTCPSocket(clientConn, 2*time.Second)
	for i := 0; i < frameCount; i++ {
		payload := []byte{byte(i % 256), 0xAA, 0xBB}
		n, err := clientSock.Write(payload)
		if err != nil {
			t.Fatalf("Write frame %d failed: %v", i, err)
		}
		if n != len(payload) {
			t.Fatalf("Write frame %d returned n=%d, expected %d", i, n, len(payload))
		}
	}

	<-done
}

// -----------------------------------------------------------------------------

func TestFramedTCP_ShortBufferRecovery(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	payload := []byte("A_LONGER_MESSAGE_THAN_SHORT_BUFFER")

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		s := NewFramedTCPSocket(conn, 2*time.Second)
		_, _ = s.Write(payload)
	}()

	clientConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Client dial failed: %v", err)
	}
	defer func() { _ = clientConn.Close() }()

	clientSock := NewFramedTCPSocket(clientConn, 2*time.Second)

	// 1. Attempt to read into too small buffer
	tooShort := make([]byte, 5)
	_, err = clientSock.Read(tooShort)
	if err != io.ErrShortBuffer {
		t.Fatalf("Expected io.ErrShortBuffer, got %v", err)
	}

	// 2. Retry with adequate buffer - header must NOT have been lost!
	properBuf := make([]byte, 100)
	n, err := clientSock.Read(properBuf)
	if err != nil {
		t.Fatalf("Retry read failed: %v", err)
	}
	if !bytes.Equal(properBuf[:n], payload) {
		t.Fatalf("Payload mismatch after short buffer recovery: got %q, want %q", properBuf[:n], payload)
	}
}

// -----------------------------------------------------------------------------

type failingWriteConn struct {
	net.Conn
	writeCalls int
	closed     bool
}

func (f *failingWriteConn) Write(p []byte) (int, error) {
	f.writeCalls++
	if len(p) > 2 {
		return 2, errors.New("simulated mid-frame write failure")
	}
	return 0, errors.New("simulated write failure")
}

func (f *failingWriteConn) Close() error {
	f.closed = true
	return nil
}

func (f *failingWriteConn) SetReadDeadline(time.Time) error  { return nil }
func (f *failingWriteConn) SetWriteDeadline(time.Time) error { return nil }

func TestFramedTCP_TLSUnwrapAndCloseOnPartialWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("Failed to listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := ln.Accept()
		if err == nil {
			_ = c.Close()
		}
	}()

	rawTCP, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("Failed to dial: %v", err)
	}
	defer func() { _ = rawTCP.Close() }()

	tlsConn := tls.Client(rawTCP, &tls.Config{InsecureSkipVerify: true})
	sock := NewFramedTCPSocket(tlsConn, time.Second)

	if sock.underlyingTCPConn() == nil {
		t.Fatal("Expected underlyingTCPConn() to unwrap *tls.Conn to *net.TCPConn")
	}
	if err := sock.SetNoDelay(true); err != nil {
		t.Fatalf("SetNoDelay failed on TLS connection: %v", err)
	}
	if err := sock.SetKeepAlive(30 * time.Second); err != nil {
		t.Fatalf("SetKeepAlive failed on TLS connection: %v", err)
	}
	<-done

	mock := &failingWriteConn{}
	failSock := NewFramedTCPSocket(mock, 0)
	_, err = failSock.Write([]byte("payload"))
	if err == nil {
		t.Fatal("Expected Write to fail")
	}
	if mock.writeCalls != 1 {
		t.Fatalf("Expected single contiguous frame Write syscall, got %d", mock.writeCalls)
	}
	if !mock.closed {
		t.Fatal("Expected partial/failed Write to close underlying socket immediately")
	}
}

// -----------------------------------------------------------------------------

func TestFramedTCP_ConcurrentReadAndReadMessageSerialization(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	const totalFrames = 200
	writerDone := make(chan error, 1)
	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			writerDone <- aErr
			return
		}
		defer func() { _ = conn.Close() }()
		srv := NewFramedTCPSocket(conn, 3*time.Second)
		for i := 0; i < totalFrames; i++ {
			msg := fmt.Sprintf("frame-%04d", i)
			if _, wErr := srv.Write([]byte(msg)); wErr != nil {
				writerDone <- wErr
				return
			}
		}
		writerDone <- nil
	}()

	cliConn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = cliConn.Close() }()
	cli := NewFramedTCPSocket(cliConn, 3*time.Second)

	var seenMu sync.Mutex
	seen := make(map[string]int, totalFrames)
	var wg sync.WaitGroup

	// 16 concurrent readers mixing Read() and ReadMessage() on the same FramedTCPSocket
	for w := 0; w < 16; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			buf := make([]byte, 64)
			for {
				var payload string
				var rErr error
				if workerID%2 == 0 {
					var msg []byte
					msg, rErr = cli.ReadMessage()
					payload = string(msg)
				} else {
					var n int
					n, rErr = cli.Read(buf)
					payload = string(buf[:n])
				}
				if rErr != nil {
					return
				}
				seenMu.Lock()
				seen[payload]++
				seenMu.Unlock()
			}
		}(w)
	}

	if err := <-writerDone; err != nil {
		t.Fatalf("writer error: %v", err)
	}
	wg.Wait()

	if len(seen) != totalFrames {
		t.Fatalf("expected %d unique intact frames across concurrent readers, got %d", totalFrames, len(seen))
	}
	for i := 0; i < totalFrames; i++ {
		key := fmt.Sprintf("frame-%04d", i)
		if seen[key] != 1 {
			t.Fatalf("frame %q count = %d, want 1", key, seen[key])
		}
	}
}

// -----------------------------------------------------------------------------

func TestFramedTCP_FragmentedHeaderAndPartialHeaderTimeoutRecovery(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer func() { _ = serverConn.Close() }()
	defer func() { _ = clientConn.Close() }()

	readerSock := NewFramedTCPSocket(serverConn, 0)
	payload := []byte("recovered-after-partial-header-timeout")

	var frame []byte
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	frame = append(frame, hdr[:]...)
	frame = append(frame, payload...)

	// 1. Write only first 2 bytes of the 4-byte header, then trigger a read deadline timeout
	wroteTwo := make(chan struct{})
	go func() {
		_, _ = clientConn.Write(frame[:2])
		close(wroteTwo)
	}()

	_ = readerSock.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	_, err := readerSock.ReadMessage()
	<-wroteTwo
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("expected timeout on partial 2-byte header, got %v", err)
	}

	// 2. Extend deadline and stream remaining 2 header bytes (1 byte at a time) + fragmented body
	_ = readerSock.SetReadDeadline(time.Now().Add(2 * time.Second))
	go func() {
		_, _ = clientConn.Write(frame[2:3])
		time.Sleep(5 * time.Millisecond)
		_, _ = clientConn.Write(frame[3:4])
		time.Sleep(5 * time.Millisecond)
		mid := 4 + len(payload)/2
		_, _ = clientConn.Write(frame[4:mid])
		time.Sleep(5 * time.Millisecond)
		_, _ = clientConn.Write(frame[mid:])
	}()

	got, err := readerSock.ReadMessage()
	if err != nil {
		t.Fatalf("expected lossless recovery after partial header timeout, got err: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("recovered payload mismatch: got %q, want %q", got, payload)
	}
}

// -----------------------------------------------------------------------------

func TestFramedTCP_TruncatedHeaderEOFAndPartialBodyClosesStream(t *testing.T) {
	t.Run("CleanZeroByteEOF", func(t *testing.T) {
		srv, cli := net.Pipe()
		sock := NewFramedTCPSocket(srv, 0)
		_ = cli.Close()
		_, err := sock.ReadMessage()
		if !errors.Is(err, io.EOF) {
			t.Fatalf("expected clean io.EOF on 0-byte disconnect, got %v", err)
		}
	})

	t.Run("TruncatedHeaderEOFClosesAndReturnsUnexpectedEOF", func(t *testing.T) {
		srv, cli := net.Pipe()
		sock := NewFramedTCPSocket(srv, 0)
		go func() {
			_, _ = cli.Write([]byte{0x00, 0x00})
			_ = cli.Close()
		}()
		_, err := sock.ReadMessage()
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("expected io.ErrUnexpectedEOF on 2-byte truncated header, got %v", err)
		}
	})

	t.Run("PartialBodyTimeoutClosesStreamFailClosed", func(t *testing.T) {
		srv, cli := net.Pipe()
		defer func() { _ = cli.Close() }()
		sock := NewFramedTCPSocket(srv, 0)

		go func() {
			var hdr [4]byte
			binary.BigEndian.PutUint32(hdr[:], 100)
			_, _ = cli.Write(hdr[:])
			_, _ = cli.Write(bytes.Repeat([]byte("Z"), 20)) // Only 20 of 100 bytes sent
		}()

		_ = sock.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		_, err := sock.ReadMessage()
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatalf("expected timeout on incomplete body, got %v", err)
		}

		// Underlying connection MUST have been closed to prevent payload-as-header desync
		_ = sock.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		if _, followErr := sock.ReadMessage(); followErr == nil {
			t.Fatal("expected stream to remain closed after partial body timeout")
		}
	})

	t.Run("ReadMessageBoundedPreservesHeaderOnShortLimit", func(t *testing.T) {
		srv, cli := net.Pipe()
		defer func() { _ = srv.Close() }()
		defer func() { _ = cli.Close() }()
		reader := NewFramedTCPSocket(srv, 2*time.Second)
		writer := NewFramedTCPSocket(cli, 2*time.Second)

		payload := []byte("bounded-header-preservation-payload")
		go func() {
			_, _ = writer.Write(payload)
		}()

		if _, err := reader.ReadMessageBounded(8); !errors.Is(err, io.ErrShortBuffer) {
			t.Fatalf("expected io.ErrShortBuffer for oversized bounded read, got %v", err)
		}
		full, err := reader.ReadMessageBounded(1024)
		if err != nil || !bytes.Equal(full, payload) {
			t.Fatalf("expected preserved frame %q, got %q err=%v", payload, full, err)
		}
	})
}

type zeroWriteConn struct {
	net.Conn
	closed bool
}

func (z *zeroWriteConn) Write(_ []byte) (int, error) {
	return 0, errors.New("connection reset before write")
}
func (z *zeroWriteConn) Close() error                     { z.closed = true; return nil }
func (z *zeroWriteConn) SetReadDeadline(time.Time) error  { return nil }
func (z *zeroWriteConn) SetWriteDeadline(time.Time) error { return nil }

func TestFramedTCP_WriteOutcomeClassification(t *testing.T) {
	t.Run("ZeroWireBytesIsNotSent", func(t *testing.T) {
		mock := &zeroWriteConn{}
		sock := NewFramedTCPSocket(mock, 0)
		n, err := sock.Write([]byte("payload"))
		if err == nil {
			t.Fatal("expected Write to fail on zero-byte reset")
		}
		if n != 0 {
			t.Fatalf("expected 0 payload bytes, got %d", n)
		}
		if IsDeliveryUnknown(err) {
			t.Fatalf("expected NOT_SENT (IsDeliveryUnknown == false) when 0 wire bytes left, got %v", err)
		}
		if !mock.closed {
			t.Fatal("expected failed socket to be closed")
		}
	})

	t.Run("PartialWireBytesIsDeliveryUnknown", func(t *testing.T) {
		mock := &failingWriteConn{}
		sock := NewFramedTCPSocket(mock, 0)
		_, err := sock.Write([]byte("payload"))
		if err == nil {
			t.Fatal("expected Write to fail on mid-frame error")
		}
		if !IsDeliveryUnknown(err) {
			t.Fatalf("expected DELIVERY_UNKNOWN (IsDeliveryUnknown == true), got %v", err)
		}
		var dErr *WriteDeliveryUnknownError
		if !errors.As(err, &dErr) || dErr.WireBytesWritten != 2 {
			t.Fatalf("expected WireBytesWritten == 2, got %+v", dErr)
		}
		if !mock.closed {
			t.Fatal("expected partial-write socket to be closed")
		}
	})
}
