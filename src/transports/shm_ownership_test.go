package transports

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests validating hardened SHM session ownership (0600 file permissions,
// exclusive atomic client claim rejecting concurrent attaches with ErrShmBusy,
// zombie PID reclamation with monotonic SessionGen, stale handle invalidation)
// and UdpListener overflow visibility & idle session reaping.
//
// DATA FLOW:
// 1. Input: Ephemeral temp SHM ring paths and loopback UDP sockets.
// 2. Logic: Drives concurrent SHM attaches, zombie PID injection, and UDP burst queues.
// 3. Output: Zero-skip deterministic ownership, permission, and counter assertions.
//
// KEY PARAMETERS:
// - t: Standard Go testing handle.
// =============================================================================

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// -----------------------------------------------------------------------------

func TestShm_DefaultPermissions0600AndExclusiveClientClaim(t *testing.T) {
	shmPath := filepath.Join(t.TempDir(), "exclusive_perm.shm")

	ln, err := ListenShm(shmPath, 2*time.Second)
	if err != nil {
		t.Fatalf("ListenShm failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	info, err := os.Stat(shmPath)
	if err != nil {
		t.Fatalf("stat shm file failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0600 {
		t.Fatalf("expected default SHM file permissions 0600, got %04o", perm)
	}

	acceptedCh := make(chan *ShmTransport, 1)
	go func() {
		conn, aErr := ln.Accept()
		if aErr == nil {
			acceptedCh <- conn.(*ShmTransport)
		}
	}()

	cli1, err := ConnectShm(shmPath, 2*time.Second)
	if err != nil {
		t.Fatalf("first ConnectShm failed: %v", err)
	}
	defer func() { _ = cli1.Close() }()

	srvSess := <-acceptedCh
	defer func() { _ = srvSess.Close() }()

	// Second concurrent client attach MUST be rejected with ErrShmBusy without corrupting rings
	if cli2, cErr := ConnectShm(shmPath, 2*time.Second); !errors.Is(cErr, ErrShmBusy) {
		if cli2 != nil {
			_ = cli2.Close()
		}
		t.Fatalf("expected second concurrent ConnectShm to fail with ErrShmBusy, got %v", cErr)
	}

	// Verify cli1 -> srvSess ring cursors were NOT corrupted by the rejected second client
	if _, err := cli1.Write([]byte("intact-shm-frame")); err != nil {
		t.Fatalf("cli1 Write failed after rejected concurrent attach: %v", err)
	}
	got, err := srvSess.ReadMessage()
	if err != nil || string(got) != "intact-shm-frame" {
		t.Fatalf("srvSess ReadMessage got %q err=%v, want intact-shm-frame", string(got), err)
	}
}

// -----------------------------------------------------------------------------

func TestShm_ZombiePIDReclaimAndStaleGenerationInvalidation(t *testing.T) {
	shmPath := filepath.Join(t.TempDir(), "zombie_reclaim.shm")

	ln, err := ListenShm(shmPath, 2*time.Second)
	if err != nil {
		t.Fatalf("ListenShm failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	acceptDone := make(chan *ShmTransport, 1)
	go func() {
		conn, aErr := ln.Accept()
		if aErr == nil {
			acceptDone <- conn.(*ShmTransport)
		}
	}()

	cli1Raw, err := ConnectShm(shmPath, 2*time.Second)
	if err != nil {
		t.Fatalf("cli1 ConnectShm failed: %v", err)
	}
	cli1 := cli1Raw.(*ShmTransport)
	defer func() { _ = cli1.Close() }()

	srvSess1 := <-acceptDone
	gen1 := cli1.expectedGen
	if gen1 == 0 {
		t.Fatal("expected ConnectShm to assign non-zero SessionGen")
	}

	// Simulate cli1 crash by replacing its PID with a guaranteed dead PID while leaving StatusConnected
	const deadPID uint64 = 99999998
	if isProcessAlive(deadPID) {
		t.Fatalf("synthetic deadPID %d unexpectedly alive", deadPID)
	}
	atomic.StoreUint64(cli1.MyPID, deadPID)

	// New client must safely reclaim zombie session and increment SessionGen
	cli2Raw, err := ConnectShm(shmPath, 2*time.Second)
	if err != nil {
		t.Fatalf("cli2 zombie reclamation ConnectShm failed: %v", err)
	}
	cli2 := cli2Raw.(*ShmTransport)
	defer func() { _ = cli2.Close() }()

	if cli2.expectedGen <= gen1 {
		t.Fatalf("expected monotonic SessionGen > %d after reclamation, got %d", gen1, cli2.expectedGen)
	}

	// Stale generation handle (cli1 and srvSess1) must detect generation mismatch and fail closed
	if _, err := cli1.Write([]byte("stale-write")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("expected stale cli1.Write to fail with io.ErrClosedPipe, got %v", err)
	}
	if _, err := srvSess1.ReadMessage(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected stale srvSess1.ReadMessage to fail with io.EOF, got %v", err)
	}
	_ = srvSess1.Close()
}

// -----------------------------------------------------------------------------

func TestShm_ServerFirstStartupRejectsMissingAndDeadServer(t *testing.T) {
	shmPath := filepath.Join(t.TempDir(), "server_first.shm")

	// 1. Connecting before ListenShm must fail fast without creating an orphan backing file
	if cli, err := ConnectShm(shmPath, time.Second); !errors.Is(err, ErrShmServerUnavailable) {
		if cli != nil {
			_ = cli.Close()
		}
		t.Fatalf("expected ErrShmServerUnavailable when SHM file missing, got %v", err)
	}
	if _, statErr := os.Stat(shmPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected ConnectShm not to create orphan SHM file, statErr=%v", statErr)
	}

	// 2. Active ListenShm allows ConnectShm cleanly; after server Close (StatusIdle), ConnectShm fails fast
	ln, err := ListenShm(shmPath, time.Second)
	if err != nil {
		t.Fatalf("ListenShm failed: %v", err)
	}
	cli, err := ConnectShm(shmPath, time.Second)
	if err != nil {
		_ = ln.Close()
		t.Fatalf("ConnectShm after ListenShm failed: %v", err)
	}
	_ = cli.Close()
	_ = ln.Close()

	if cli2, err := ConnectShm(shmPath, time.Second); !errors.Is(err, ErrShmServerUnavailable) {
		if cli2 != nil {
			_ = cli2.Close()
		}
		t.Fatalf("expected ErrShmServerUnavailable after server Close, got %v", err)
	}
}

// -----------------------------------------------------------------------------

func TestUdpListener_OverflowCounterAndIdleSessionReaping(t *testing.T) {
	lnRaw, err := ListenUDP("127.0.0.1:0", 250*time.Millisecond)
	if err != nil {
		t.Fatalf("ListenUDP failed: %v", err)
	}
	ln := lnRaw.(*UdpListener)
	defer func() { _ = ln.Close() }()

	// 1. Burst 90 packets from one peer before reading -> per-session queue (64) records drops
	peer1, err := net.Dial("udp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial udp peer1 failed: %v", err)
	}
	defer func() { _ = peer1.Close() }()

	for i := 0; i < 90; i++ {
		_, _ = peer1.Write([]byte("burst-packet"))
	}

	sessRaw, err := ln.Accept()
	if err != nil {
		t.Fatalf("Accept peer1 failed: %v", err)
	}
	sess := sessRaw.(*UdpSocket)

	// Allow demuxLoop brief time to process burst
	deadline := time.Now().Add(500 * time.Millisecond)
	for sess.DroppedPackets() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if sess.DroppedPackets() == 0 {
		t.Fatal("expected DroppedPackets() > 0 after saturating 64-slot UDP session queue")
	}

	// 2. Abandon session without closing; reaper must expire and close it automatically (~500ms)
	reapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(reapDeadline) {
		ln.sessionsMu.Lock()
		count := len(ln.sessions)
		ln.sessionsMu.Unlock()
		if count == 0 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("expected idle UDP session to be reaped automatically by UdpListener")
}
