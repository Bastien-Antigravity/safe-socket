package cgo_bridge

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests for the CGO bridge handle registry, lifecycle operations, 3-state
// SendEx write classification, bounded/allocated Receive, and timeout validation.
//
// DATA FLOW:
// 1. Input: Ephemeral loopback sockets, mock write connections, and edge timeouts.
// 2. Logic: Exercises Register/Get/Unregister, Create*, Send/SendEx, Receive/ReceiveAlloc.
// 3. Output: Deterministic Zone-1 assertions for C ABI v1 contract correctness.
//
// KEY PARAMETERS:
// - t: Standard Go testing handle.
// =============================================================================

import (
	"bytes"
	"errors"
	"math"
	"net"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

// -----------------------------------------------------------------------------

func TestHandleRegistry_StrictlyPositiveAndWrapSafe(t *testing.T) {
	orig := NextHandle.Swap(0x7ffffffe)
	defer NextHandle.Store(orig)

	h1 := Register("v1")
	h2 := Register("v2")
	h3 := Register("v3")
	defer func() {
		Unregister(h1)
		Unregister(h2)
		Unregister(h3)
	}()

	if h1 <= 0 || h2 <= 0 || h3 <= 0 {
		t.Fatalf("expected strictly positive handles across 31-bit wrap, got (%d, %d, %d)", h1, h2, h3)
	}
	if v, ok := Get(h2); !ok || v != "v2" {
		t.Fatalf("Get(%d) = (%v, %v), want (v2, true)", h2, v, ok)
	}
	Unregister(h2)
	if _, ok := Get(h2); ok {
		t.Fatalf("expected handle %d to be removed after Unregister", h2)
	}
}

// -----------------------------------------------------------------------------

type stubPartialConn struct {
	interfaces.TransportConnection
	writeErr error
	written  int
}

func (s *stubPartialConn) Write([]byte) (int, error) { return s.written, s.writeErr }
func (s *stubPartialConn) Close() error              { return nil }

func TestBridge_CreateSendExReceiveAllocAndValidation(t *testing.T) {
	// 1. Validation edge cases
	if err := validateTimeoutSeconds(math.NaN()); err == nil {
		t.Fatal("expected NaN timeout to fail")
	}
	if err := validateTimeoutSeconds(math.Inf(1)); err == nil {
		t.Fatal("expected +Inf timeout to fail")
	}
	if err := validateTimeoutSeconds(-2); err == nil {
		t.Fatal("expected timeout < -1 to fail")
	}
	if _, err := CreateWithConfig("tcp", "127.0.0.1:0", "", -1, 0, 0, "client", false); err == nil {
		t.Fatal("expected negative handshakeTimeoutMs to fail")
	}
	if _, err := CreateWithTLS("auto-hello", "127.0.0.1:0", "", "", "", "", "badmode", -1, 0, 0, 0, "server", false); err == nil {
		t.Fatal("expected invalid TLSMode to fail fast")
	}

	// 2. SendEx 3-state classification (NOT_SENT vs DELIVERY_UNKNOWN)
	notSentHandle := Register(&stubPartialConn{written: 0, writeErr: errors.New("reset before send")})
	defer Unregister(notSentHandle)
	if w, st, err := SendEx(notSentHandle, []byte("abc")); err == nil || st != WriteStatusNotSent || w != 0 {
		t.Fatalf("expected WriteStatusNotSent (0 written), got written=%d status=%d err=%v", w, st, err)
	}

	unknownHandle := Register(&stubPartialConn{
		written:  0,
		writeErr: &transports.WriteDeliveryUnknownError{WireBytesWritten: 5, Err: errors.New("broken pipe")},
	})
	defer Unregister(unknownHandle)
	if w, st, err := SendEx(unknownHandle, []byte("abcdef")); err == nil || st != WriteStatusDeliveryUnknown || w != 5 {
		t.Fatalf("expected WriteStatusDeliveryUnknown (5 written), got written=%d status=%d err=%v", w, st, err)
	}

	// 3. End-to-end CreateWithTLS -> Listen -> Accept -> SendEx -> Receive (bounded + ReceiveAlloc >64KB)
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen probe failed: %v", err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()

	srvHandle, err := CreateWithTLS("auto-hello:bridge-srv", addr, "", "", "", "", "auto", -1, 500, 2000, 0, "server", true)
	if err != nil {
		t.Fatalf("CreateWithTLS server failed: %v", err)
	}
	defer func() { _ = Close(srvHandle) }()

	largePayload := bytes.Repeat([]byte("B"), 96*1024)
	srvErrCh := make(chan error, 1)
	go func() {
		connHandle, aErr := Accept(srvHandle)
		if aErr != nil {
			srvErrCh <- aErr
			return
		}
		defer func() { _ = Close(connHandle) }()

		// Bounded short read must fail without losing the 96KB frame
		if _, shortErr := Receive(connHandle, 32); shortErr == nil {
			srvErrCh <- errors.New("expected bounded Receive(32) to reject 96KB frame")
			return
		}
		got, rErr := ReceiveAlloc(connHandle)
		if rErr != nil {
			srvErrCh <- rErr
			return
		}
		if !bytes.Equal(got, largePayload) {
			srvErrCh <- errors.New("ReceiveAlloc payload mismatch")
			return
		}
		if _, st, wErr := SendEx(connHandle, []byte("BRIDGE_ACK")); wErr != nil || st != WriteStatusOK {
			srvErrCh <- errors.New("server SendEx failed")
			return
		}
		srvErrCh <- nil
	}()

	cliHandle, err := Create("auto-hello:bridge-cli", addr, "", "client", true)
	if err != nil {
		t.Fatalf("Create client failed: %v", err)
	}
	defer func() { _ = Close(cliHandle) }()

	if err := SetIdleTimeout(cliHandle, 2.0); err != nil {
		t.Fatalf("SetIdleTimeout failed: %v", err)
	}
	if err := SetDeadline(cliHandle, 2.0); err != nil {
		t.Fatalf("SetDeadline failed: %v", err)
	}
	if err := SetDeadline(cliHandle, 0); err != nil {
		t.Fatalf("SetDeadline(0) clear failed: %v", err)
	}

	written, status, err := SendEx(cliHandle, largePayload)
	if err != nil || status != WriteStatusOK || int(written) != len(largePayload) {
		t.Fatalf("client SendEx failed: written=%d status=%d err=%v", written, status, err)
	}
	reply, err := Receive(cliHandle, 128)
	if err != nil || string(reply) != "BRIDGE_ACK" {
		t.Fatalf("client Receive failed: got=%q err=%v", string(reply), err)
	}
	select {
	case sErr := <-srvErrCh:
		if sErr != nil {
			t.Fatalf("server goroutine error: %v", sErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server bridge goroutine")
	}
}
