package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests for Phase 3 SafeSocket hot-path optimizations:
// - 128-byte cache-line padding across shared-memory atomic header fields
// - Forever-mode dead-peer PID liveness exit (preventing infinite spin stalls)
// - Coalesced SetReadDeadline / SetWriteDeadline syscalls on burst TCP traffic
//
// DATA FLOW:
// 1. Verifies SHM offset strides >= 128B and < MetaSize.
// 2. Opens SHM client/server with Deadline=0, injects non-existent PeerPID, asserts io.EOF.
// 3. Streams 500 frames across net.Pipe() wrapped with deadline counters, asserting <= 2 syscalls.
//
// KEY PARAMETERS:
// - None (Standalone Zone 1 test suite).
// =============================================================================

import (
	"errors"
	"io"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------

func TestShmHeader128ByteCacheLineAlignment(t *testing.T) {
	offsets := []int{
		OffsetHeadA,
		OffsetTailA,
		OffsetHeadB,
		OffsetTailB,
		OffsetServerStatus,
		OffsetClientStatus,
		OffsetServerActivity,
		OffsetClientActivity,
	}

	for i, off := range offsets {
		if off < 0 || off >= MetaSize {
			t.Fatalf("offset %d (%d) out of MetaSize=%d bounds", i, off, MetaSize)
		}
		if off%128 != 0 {
			t.Fatalf("offset %d (%d) is not 128-byte aligned", i, off)
		}
		if i > 0 && off-offsets[i-1] < 128 {
			t.Fatalf("offsets %d (%d) and %d (%d) share a 128-byte cache line", i-1, offsets[i-1], i, off)
		}
	}
}

// -----------------------------------------------------------------------------

func TestShmDeadPeerDetection_ForeverMode(t *testing.T) {
	shmPath := filepath.Join(t.TempDir(), "phase3_dead_peer.shm")
	ln, err := ListenShm(shmPath, 0)
	if err != nil {
		t.Fatalf("ListenShm failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	type acceptRes struct {
		conn io.ReadWriteCloser
		err  error
	}
	acceptCh := make(chan acceptRes, 1)
	go func() {
		c, aErr := ln.Accept()
		acceptCh <- acceptRes{conn: c, err: aErr}
	}()

	cliConn, err := ConnectShm(shmPath, 0)
	if err != nil {
		t.Fatalf("ConnectShm failed: %v", err)
	}
	defer func() { _ = cliConn.Close() }()

	res := <-acceptCh
	if res.err != nil {
		t.Fatalf("Accept failed: %v", res.err)
	}
	srvSock := res.conn.(*ShmTransport)
	defer func() { _ = srvSock.Close() }()

	// Inject a PID known to be dead while ClientStatus stays StatusConnected
	const deadPID uint64 = 99999999
	if isProcessAlive(deadPID) {
		t.Skipf("Synthetic PID %d unexpectedly exists on host", deadPID)
	}
	atomic.StoreUint64(srvSock.PeerPID, deadPID)

	done := make(chan error, 1)
	go func() {
		_, rErr := srvSock.ReadMessage()
		done <- rErr
	}()

	select {
	case rErr := <-done:
		if !errors.Is(rErr, io.EOF) {
			t.Fatalf("expected io.EOF on dead SHM peer in forever mode, got %v", rErr)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("ReadMessage spun past 1s instead of exiting on dead SHM peer")
	}
}

// -----------------------------------------------------------------------------

type countingDeadlineConn struct {
	net.Conn
	readDeadlines  atomic.Int64
	writeDeadlines atomic.Int64
}

func (c *countingDeadlineConn) SetReadDeadline(t time.Time) error {
	c.readDeadlines.Add(1)
	return c.Conn.SetReadDeadline(t)
}

func (c *countingDeadlineConn) SetWriteDeadline(t time.Time) error {
	c.writeDeadlines.Add(1)
	return c.Conn.SetWriteDeadline(t)
}

func TestFramedTCPSocket_CoalescesDeadlineSyscalls(t *testing.T) {
	c1, c2 := net.Pipe()
	wCounting := &countingDeadlineConn{Conn: c1}
	rCounting := &countingDeadlineConn{Conn: c2}

	writerSock := NewFramedTCPSocket(wCounting, 1*time.Second)
	readerSock := NewFramedTCPSocket(rCounting, 1*time.Second)
	defer func() { _ = writerSock.Close() }()
	defer func() { _ = readerSock.Close() }()

	const frames = 500
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < frames; i++ {
			if _, err := writerSock.Write([]byte("burst-frame")); err != nil {
				return
			}
		}
	}()

	for i := 0; i < frames; i++ {
		msg, err := readerSock.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage %d failed: %v", i, err)
		}
		if string(msg) != "burst-frame" {
			t.Fatalf("unexpected frame %q", string(msg))
		}
	}
	wg.Wait()

	if wd := wCounting.writeDeadlines.Load(); wd > 2 {
		t.Fatalf("expected coalesced SetWriteDeadline calls <= 2 over 500 rapid frames, got %d", wd)
	}
	if rd := rCounting.readDeadlines.Load(); rd > 2 {
		t.Fatalf("expected coalesced SetReadDeadline calls <= 2 over 500 rapid frames, got %d", rd)
	}
}
