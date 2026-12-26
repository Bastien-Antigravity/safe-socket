package facade

// =============================================================================
// ESSENTIAL PROCESS:
// Adversarial concurrency and lifecycle tests verifying SocketClient Open/Close
// state machine transitions, dial context cancellation, SocketServer ShutdownTimeout
// & atomic registration, synchronous HeartbeatConnection teardown, and deterministic
// barrier-based FlushTelemetry semantics.
//
// DATA FLOW:
// 1. Input: High-concurrency goroutine races against loopback TCP listeners and mocks.
// 2. Logic: Drives simultaneous Open/Close cycles, blocked dials, slow hooks, and drains.
// 3. Output: Zero-skip deterministic race-detector assertions.
//
// KEY PARAMETERS:
// - t: Standard Go testing handle.
// =============================================================================

import (
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/profiles"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

// -----------------------------------------------------------------------------

func TestSocketClient_ConcurrentOpen_SingleWinner(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var acceptedCount atomic.Int32
	firstAccepted := make(chan struct{}, 1)
	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			if acceptedCount.Add(1) == 1 {
				firstAccepted <- struct{}{}
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				buf := make([]byte, 64)
				_, _ = conn.Read(buf)
			}(c)
		}
	}()

	profile := profiles.NewTcpClientProfile("concurrent-open", ln.Addr().String(), 1000)
	client := NewSocketClient(profile, models.SocketConfig{Deadline: 2 * time.Second})
	defer func() { _ = client.Close() }()

	const callers = 100
	var wg sync.WaitGroup
	var succeeded atomic.Int32
	start := make(chan struct{})

	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if oErr := client.Open(); oErr == nil {
				succeeded.Add(1)
			}
		}()
	}

	close(start)
	wg.Wait()

	if got := succeeded.Load(); got != 1 {
		t.Fatalf("expected exactly 1 concurrent Open() to succeed, got %d", got)
	}
	select {
	case <-firstAccepted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for listener to accept the winning TCP connection")
	}
	if err := client.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if acc := acceptedCount.Load(); acc != 1 {
		t.Fatalf("expected exactly 1 underlying TCP connection established, got %d", acc)
	}
}

// -----------------------------------------------------------------------------

func TestSocketClient_CloseDuringOpen_CancelsDialImmediately(t *testing.T) {
	// TEST-NET-2 non-routable IP causes SYN stall; Close() must cancel dialCtx well before 5s timeout.
	profile := profiles.NewTcpClientProfile("cancel-dial", "198.51.100.1:65432", 5000)
	client := NewSocketClient(profile, models.SocketConfig{Deadline: 5 * time.Second})

	openErrCh := make(chan error, 1)
	go func() {
		openErrCh <- client.Open()
	}()

	// Wait until state reaches stateOpening (or Open fails fast on hosts without route)
	time.Sleep(40 * time.Millisecond)

	startClose := time.Now()
	closeErr := client.Close()
	closeElapsed := time.Since(startClose)
	if closeErr != nil {
		t.Fatalf("Close during Open returned error: %v", closeErr)
	}
	if closeElapsed > 1*time.Second {
		t.Fatalf("Close() blocked for %v instead of canceling in-flight dial immediately", closeElapsed)
	}

	select {
	case openErr := <-openErrCh:
		if openErr == nil {
			t.Fatal("expected Open() to fail when canceled by Close()")
		}
	case <-time.After(1 * time.Second):
		t.Fatal("Open() did not return after Close() canceled dial")
	}

	// Ensure client returned cleanly to stateClosed and can still Close() idempotently
	if err := client.Close(); err != nil {
		t.Fatalf("second Close() failed: %v", err)
	}
}

// -----------------------------------------------------------------------------

func TestSocketClient_ReconnectAndSimultaneousClose(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen failed: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			c, aErr := ln.Accept()
			if aErr != nil {
				return
			}
			go func(conn net.Conn) {
				defer func() { _ = conn.Close() }()
				s := transports.NewFramedTCPSocket(conn, 2*time.Second)
				msg, rErr := s.ReadMessage()
				if rErr == nil {
					_, _ = s.Write(msg)
				}
			}(c)
		}
	}()

	// 1. Failed Open followed by valid Open on working listener
	deadProfile := profiles.NewTcpClientProfile("fail-then-open", "127.0.0.1:1", 200)
	failClient := NewSocketClient(deadProfile, models.SocketConfig{Deadline: 500 * time.Millisecond})
	if err := failClient.Open(); err == nil {
		_ = failClient.Close()
		t.Fatal("expected Open to unreachable port to fail")
	}
	failClient.Profile = profiles.NewTcpClientProfile("fail-then-open", ln.Addr().String(), 1000)
	if err := failClient.Open(); err != nil {
		t.Fatalf("expected Open after failed attempt to succeed: %v", err)
	}

	// 2. Simultaneous Close() calls from 50 goroutines
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = failClient.Close()
		}()
	}
	wg.Wait()

	// 3. Immediate Open() after Close() + verified echo round-trip
	if err := failClient.Open(); err != nil {
		t.Fatalf("immediate Open after Close failed: %v", err)
	}
	defer func() { _ = failClient.Close() }()

	if err := failClient.Send([]byte("reconnected-ok")); err != nil {
		t.Fatalf("Send after reconnect failed: %v", err)
	}
	reply, err := failClient.Receive()
	if err != nil || string(reply) != "reconnected-ok" {
		t.Fatalf("unexpected reply after reconnect: %q err=%v", string(reply), err)
	}
}

// -----------------------------------------------------------------------------

func TestSocketServer_ShutdownTimeoutPolicyAndConcurrentClose(t *testing.T) {
	// Immediate force-close via negative ShutdownTimeout even when Deadline is long (10s)
	profile := &mockProfile{}
	server := NewSocketServer(profile, models.SocketConfig{
		Deadline:        10 * time.Second,
		ShutdownTimeout: -1,
	})
	if err := server.Listen(); err != nil {
		t.Fatalf("Listen failed: %v", err)
	}
	addr, err := server.GetAddr()
	if err != nil {
		t.Fatalf("GetAddr failed: %v", err)
	}

	accepted := make(chan struct{}, 1)
	go func() {
		_, aErr := server.Accept()
		if aErr == nil {
			accepted <- struct{}{}
		}
	}()

	rawCli, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("dial failed: %v", err)
	}
	defer func() { _ = rawCli.Close() }()
	<-accepted

	start := time.Now()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = server.Close()
		}()
	}
	wg.Wait()

	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("expected immediate ShutdownTimeout<0 force-close in <500ms, took %v", elapsed)
	}
}

// -----------------------------------------------------------------------------

type countingWriteConn struct {
	interfaces.TransportConnection
	writes atomic.Int32
	closed atomic.Bool
}

func (c *countingWriteConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, errors.New("closed")
	}
	c.writes.Add(1)
	return len(p), nil
}

func (c *countingWriteConn) Close() error {
	c.closed.Store(true)
	return nil
}

func TestHeartbeatConnection_DeterministicShutdown(t *testing.T) {
	mock := &countingWriteConn{TransportConnection: &mockTransportConn{}}
	hb := NewHeartbeatConnection(mock, 15*time.Millisecond)
	time.Sleep(55 * time.Millisecond)

	if err := hb.Close(); err != nil {
		t.Fatalf("HeartbeatConnection.Close failed: %v", err)
	}
	writesAfterClose := mock.writes.Load()
	if writesAfterClose == 0 {
		t.Fatal("expected at least one heartbeat write before Close")
	}

	time.Sleep(60 * time.Millisecond)
	if later := mock.writes.Load(); later != writesAfterClose {
		t.Fatalf("heartbeat goroutine continued writing after Close(): before=%d after=%d", writesAfterClose, later)
	}
}

// -----------------------------------------------------------------------------

func TestTelemetryFlushBarrier_DeterministicCompletion(t *testing.T) {
	var callbackCompleted atomic.Bool

	SetTelemetryHook(func(ev TelemetryEvent) {
		time.Sleep(60 * time.Millisecond)
		callbackCompleted.Store(true)
	})
	SetTelemetryEnabled(true)
	defer func() {
		SetTelemetryEnabled(false)
		SetTelemetryHook(nil)
	}()

	mock := &mockTransportConn{}
	tc := NewTelemetryConnection(mock, "client", "tcp", "tcp-hello", "peer", "", "")
	if _, err := tc.Write([]byte("barrier-test")); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	// Tight timeout must return false while callback is still running
	if flushed := FlushTelemetry(10 * time.Millisecond); flushed {
		t.Fatal("expected FlushTelemetry(10ms) to return false while 60ms callback is active")
	}

	// Sufficient timeout must return true only AFTER callback execution finished
	if flushed := FlushTelemetry(1 * time.Second); !flushed {
		t.Fatal("expected FlushTelemetry(1s) to acknowledge barrier")
	}
	if !callbackCompleted.Load() {
		t.Fatal("FlushTelemetry returned true before callback completed")
	}
	if ProcessedTelemetryEvents() == 0 {
		t.Fatal("expected ProcessedTelemetryEvents > 0 after barrier flush")
	}
}
