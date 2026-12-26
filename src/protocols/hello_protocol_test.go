package protocols

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests verifying Cap'n Proto HelloProtocol Initiate/WaitInitiation handshake
// metadata (ServiceAddress, cached MachineDetector hostname) and PacketEnvelope
// Encapsulate/DecapsulateSender hot-path behavior.
//
// DATA FLOW:
// 1. Input: In-memory net.Pipe framed connections and UDP payload byte slices.
// 2. Logic: Executes Initiate/WaitInitiation and Encapsulate/DecapsulateSender.
// 3. Output: Deterministic assertions for handshake fields and envelope parity.
//
// KEY PARAMETERS:
// - t: Standard Go testing handle.
// =============================================================================

import (
	"bytes"
	"net"
	"testing"
	"time"

	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/profiles"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
	"github.com/Bastien-Antigravity/safe-socket/src/utils"
)

// -----------------------------------------------------------------------------

func TestHelloProtocol_InitiateAndWaitInitiation(t *testing.T) {
	srvRaw, cliRaw := net.Pipe()
	defer func() { _ = srvRaw.Close() }()
	defer func() { _ = cliRaw.Close() }()

	srvConn := transports.NewFramedTCPSocket(srvRaw, 2*time.Second)
	cliConn := transports.NewFramedTCPSocket(cliRaw, 2*time.Second)

	proto := NewHelloProtocol()
	prof := profiles.NewTcpHelloClientProfile("notif-server", "127.0.0.1:3306", 200)
	cfg := models.SocketConfig{
		PublicIP:       "198.51.100.10",
		ServiceAddress: "127.0.0.2:1026",
	}

	initErr := make(chan error, 1)
	go func() {
		initErr <- proto.Initiate(cliConn, prof, cfg)
	}()

	hello, err := proto.WaitInitiation(srvConn)
	if err != nil {
		t.Fatalf("WaitInitiation failed: %v", err)
	}
	if err := <-initErr; err != nil {
		t.Fatalf("Initiate failed: %v", err)
	}

	name, _ := hello.FromName()
	host, _ := hello.FromHost()
	fromAddr, _ := hello.FromAddress()
	pubIP, _ := hello.FromPublicIP()

	if name != "notif-server" {
		t.Fatalf("FromName = %q, want notif-server", name)
	}
	if host != utils.GetMachineDetector().Hostname() {
		t.Fatalf("FromHost = %q, want cached MachineDetector hostname %q", host, utils.GetMachineDetector().Hostname())
	}
	if fromAddr != "127.0.0.2:1026" {
		t.Fatalf("FromAddress = %q, want 127.0.0.2:1026", fromAddr)
	}
	if pubIP != "198.51.100.10" {
		t.Fatalf("FromPublicIP = %q, want 198.51.100.10", pubIP)
	}
}

// -----------------------------------------------------------------------------

func TestHelloProtocol_PacketEnvelopeRoundTrip(t *testing.T) {
	hp := NewHelloProtocol().(*HelloProtocol)
	prof := profiles.NewUdpHelloProfile("udp-sender", "127.0.0.1:9000", 200)
	payload := []byte("stateless-envelope-payload")

	wrapped, err := hp.Encapsulate(payload, prof, models.SocketConfig{})
	if err != nil {
		t.Fatalf("Encapsulate failed: %v", err)
	}

	gotPayload, sender, err := hp.DecapsulateSender(wrapped)
	if err != nil {
		t.Fatalf("DecapsulateSender failed: %v", err)
	}
	if sender != "udp-sender" || !bytes.Equal(gotPayload, payload) {
		t.Fatalf("DecapsulateSender mismatch: sender=%q payload=%q", sender, gotPayload)
	}

	gotPayload2, hello, err := hp.Decapsulate(wrapped)
	if err != nil {
		t.Fatalf("Decapsulate failed: %v", err)
	}
	fromName, _ := hello.FromName()
	if fromName != "udp-sender" || !bytes.Equal(gotPayload2, payload) {
		t.Fatalf("Decapsulate mismatch: fromName=%q payload=%q", fromName, gotPayload2)
	}
}
