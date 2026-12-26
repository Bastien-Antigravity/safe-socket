package profiles

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests verifying the consolidated BaseProfile struct, zero-cost profile
// type aliases, and all TCP/TLS/AutoTLS/UDP/SHM profile constructors.
//
// DATA FLOW:
// 1. Input: Profile constructor arguments across every supported transport and protocol.
// 2. Logic: Invokes New* constructors and asserts SocketProfile interface getters.
// 3. Output: Zone-1 unit test assertions ensuring alias parity and SHM address fallback.
//
// KEY PARAMETERS:
// - t: Standard Go testing handle.
// =============================================================================

import (
	"testing"

	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
)

// -----------------------------------------------------------------------------

func TestConsolidatedProfilesAndAliases(t *testing.T) {
	cases := []struct {
		label     string
		profile   interfaces.SocketProfile
		name      string
		addr      string
		transport interfaces.TransportType
		protocol  interfaces.ProtocolType
		timeout   int
	}{
		{"TcpClient", NewTcpClientProfile("c1", "127.0.0.1:1001", 200), "c1", "127.0.0.1:1001", interfaces.TransportFramedTCP, interfaces.ProtocolNone, 200},
		{"TcpHelloClient", NewTcpHelloClientProfile("c2", "127.0.0.1:1002", 200), "c2", "127.0.0.1:1002", interfaces.TransportFramedTCP, interfaces.ProtocolHello, 200},
		{"TcpServer", NewTcpServerProfile("s1", "127.0.0.1:1003", 500), "s1", "127.0.0.1:1003", interfaces.TransportFramedTCP, interfaces.ProtocolNone, 500},
		{"TcpHelloServer", NewTcpHelloServerProfile("s2", "127.0.0.1:1004", 500), "s2", "127.0.0.1:1004", interfaces.TransportFramedTCP, interfaces.ProtocolHello, 500},
		{"TlsClient", NewTlsClientProfile("tc", "10.0.0.2:1005", 500), "tc", "10.0.0.2:1005", interfaces.TransportTLS, interfaces.ProtocolNone, 500},
		{"TlsHelloClient", NewTlsHelloClientProfile("thc", "10.0.0.2:1006", 500), "thc", "10.0.0.2:1006", interfaces.TransportTLS, interfaces.ProtocolHello, 500},
		{"TlsServer", NewTlsServerProfile("ts", "0.0.0.0:1007", 500), "ts", "0.0.0.0:1007", interfaces.TransportTLS, interfaces.ProtocolNone, 500},
		{"TlsHelloServer", NewTlsHelloServerProfile("ths", "0.0.0.0:1008", 500), "ths", "0.0.0.0:1008", interfaces.TransportTLS, interfaces.ProtocolHello, 500},
		{"AutoHelloServer", NewAutoHelloServerProfile("ahs", "0.0.0.0:1009", 500), "ahs", "0.0.0.0:1009", interfaces.TransportAutoTLS, interfaces.ProtocolHello, 500},
		{"Udp", NewUdpProfile("u1", "127.0.0.1:2001", 300), "u1", "127.0.0.1:2001", interfaces.TransportUDP, interfaces.ProtocolNone, 300},
		{"UdpHello", NewUdpHelloProfile("u2", "127.0.0.1:2002", 300), "u2", "127.0.0.1:2002", interfaces.TransportUDP, interfaces.ProtocolHello, 300},
		{"Shm", NewShmProfile("/tmp/a.shm", 100), "/tmp/a.shm", "/tmp/a.shm", interfaces.TransportShm, interfaces.ProtocolNone, 100},
		{"ShmHello", NewShmHelloProfile("/tmp/b.shm", 100), "/tmp/b.shm", "/tmp/b.shm", interfaces.TransportShm, interfaces.ProtocolHello, 100},
		{"ShmIdentity", NewShmProfileWithIdentity("svc-shm", "/tmp/c.shm", 100), "svc-shm", "/tmp/c.shm", interfaces.TransportShm, interfaces.ProtocolNone, 100},
		{"ShmHelloIdentity", NewShmHelloProfileWithIdentity("svc-shm-h", "/tmp/d.shm", 100), "svc-shm-h", "/tmp/d.shm", interfaces.TransportShm, interfaces.ProtocolHello, 100},
	}

	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			if tc.profile.GetName() != tc.name ||
				tc.profile.GetAddress() != tc.addr ||
				tc.profile.GetTransport() != tc.transport ||
				tc.profile.GetProtocol() != tc.protocol ||
				tc.profile.GetConnectTimeout() != tc.timeout {
				t.Fatalf("unexpected profile getters: got (%q,%q,%q,%q,%d)",
					tc.profile.GetName(), tc.profile.GetAddress(), tc.profile.GetTransport(), tc.profile.GetProtocol(), tc.profile.GetConnectTimeout())
			}
		})
	}

	// Verify legacy SHM fallback when Address is omitted on direct struct construction
	direct := &ShmProfile{Name: "/tmp/fallback.shm"}
	if direct.GetAddress() != "/tmp/fallback.shm" {
		t.Fatalf("expected GetAddress fallback to Name, got %q", direct.GetAddress())
	}
}
