package profiles

// =============================================================================
// ESSENTIAL PROCESS:
// Provides the unified BaseProfile implementation of interfaces.SocketProfile
// alongside zero-cost compatibility type aliases and constructors for TCP, TLS,
// AutoTLS, UDP, and Shared Memory (SHM) transports.
//
// DATA FLOW:
// 1. Input: Service identity name, endpoint address/path, transport type, protocol, and timeout.
// 2. Logic: Stores profile attributes on BaseProfile and implements all SocketProfile getters.
// 3. Output: Configured SocketProfile instances consumed by socket factories and facades.
//
// KEY PARAMETERS:
// - Name: Service identity string advertised during handshakes.
// - Address: Target host:port or SHM backing file path.
// - Transport: Underlying TransportType (FramedTCP, TLS, AutoTLS, UDP, SharedMemory).
// - Protocol: Startup protocol (none or hello).
// - ConnectTimeout: Connection/handshake timeout in milliseconds.
// =============================================================================

import "github.com/Bastien-Antigravity/safe-socket/src/interfaces"

// -----------------------------------------------------------------------------

// BaseProfile implements interfaces.SocketProfile for all transport profiles.
type BaseProfile struct {
	Name           string
	Address        string
	Transport      interfaces.TransportType
	Protocol       interfaces.ProtocolType
	ConnectTimeout int
}

// NewProfile constructs a BaseProfile for any transport and startup protocol combination.
func NewProfile(name, address string, transport interfaces.TransportType, protocol interfaces.ProtocolType, timeout int) *BaseProfile {
	return &BaseProfile{
		Name:           name,
		Address:        address,
		Transport:      transport,
		Protocol:       protocol,
		ConnectTimeout: timeout,
	}
}

// GetName returns the unique identity name for this profile.
func (p *BaseProfile) GetName() string {
	return p.Name
}

// GetAddress returns the network address (IP:Port or SHM file path), falling back
// to Name when constructed without an explicit Address (legacy SHM single-arg form).
func (p *BaseProfile) GetAddress() string {
	if p.Address != "" {
		return p.Address
	}
	return p.Name
}

// GetTransport returns the type of transport to use.
func (p *BaseProfile) GetTransport() interfaces.TransportType {
	return p.Transport
}

// GetProtocol returns the startup protocol to execute.
func (p *BaseProfile) GetProtocol() interfaces.ProtocolType {
	return p.Protocol
}

// GetConnectTimeout returns the timeout for establishing the connection in milliseconds.
func (p *BaseProfile) GetConnectTimeout() int {
	return p.ConnectTimeout
}

// -----------------------------------------------------------------------------
// Zero-Cost Compatibility Type Aliases
// -----------------------------------------------------------------------------

type (
	TcpClientProfile       = BaseProfile
	TcpHelloClientProfile  = BaseProfile
	TcpServerProfile       = BaseProfile
	TcpHelloServerProfile  = BaseProfile
	TlsClientProfile       = BaseProfile
	TlsHelloClientProfile  = BaseProfile
	TlsServerProfile       = BaseProfile
	TlsHelloServerProfile  = BaseProfile
	AutoHelloServerProfile = BaseProfile
	UdpProfile             = BaseProfile
	ShmProfile             = BaseProfile
)

// -----------------------------------------------------------------------------
// TCP Constructors
// -----------------------------------------------------------------------------

func NewTcpClientProfile(name, address string, timeout int) *TcpClientProfile {
	return NewProfile(name, address, interfaces.TransportFramedTCP, interfaces.ProtocolNone, timeout)
}

func NewTcpHelloClientProfile(name, address string, timeout int) *TcpHelloClientProfile {
	return NewProfile(name, address, interfaces.TransportFramedTCP, interfaces.ProtocolHello, timeout)
}

func NewTcpServerProfile(name, address string, timeout int) *TcpServerProfile {
	return NewProfile(name, address, interfaces.TransportFramedTCP, interfaces.ProtocolNone, timeout)
}

func NewTcpHelloServerProfile(name, address string, timeout int) *TcpHelloServerProfile {
	return NewProfile(name, address, interfaces.TransportFramedTCP, interfaces.ProtocolHello, timeout)
}

// -----------------------------------------------------------------------------
// TLS & Dual-Mode Auto-TLS Constructors
// -----------------------------------------------------------------------------

func NewTlsClientProfile(name, address string, timeout int) *TlsClientProfile {
	return NewProfile(name, address, interfaces.TransportTLS, interfaces.ProtocolNone, timeout)
}

func NewTlsHelloClientProfile(name, address string, timeout int) *TlsHelloClientProfile {
	return NewProfile(name, address, interfaces.TransportTLS, interfaces.ProtocolHello, timeout)
}

func NewTlsServerProfile(name, address string, timeout int) *TlsServerProfile {
	return NewProfile(name, address, interfaces.TransportTLS, interfaces.ProtocolNone, timeout)
}

func NewTlsHelloServerProfile(name, address string, timeout int) *TlsHelloServerProfile {
	return NewProfile(name, address, interfaces.TransportTLS, interfaces.ProtocolHello, timeout)
}

func NewAutoHelloServerProfile(name, address string, timeout int) *AutoHelloServerProfile {
	return NewProfile(name, address, interfaces.TransportAutoTLS, interfaces.ProtocolHello, timeout)
}

// -----------------------------------------------------------------------------
// UDP & SHM Constructors
// -----------------------------------------------------------------------------

func NewUdpProfile(name, address string, timeout int) *UdpProfile {
	return NewProfile(name, address, interfaces.TransportUDP, interfaces.ProtocolNone, timeout)
}

func NewUdpHelloProfile(name, address string, timeout int) *UdpProfile {
	return NewProfile(name, address, interfaces.TransportUDP, interfaces.ProtocolHello, timeout)
}

func NewShmProfile(path string, timeout int) *ShmProfile {
	return NewShmProfileWithIdentity(path, path, timeout)
}

func NewShmHelloProfile(path string, timeout int) *ShmProfile {
	return NewShmHelloProfileWithIdentity(path, path, timeout)
}

func NewShmProfileWithIdentity(name, path string, timeout int) *ShmProfile {
	return NewProfile(name, path, interfaces.TransportShm, interfaces.ProtocolNone, timeout)
}

func NewShmHelloProfileWithIdentity(name, path string, timeout int) *ShmProfile {
	return NewProfile(name, path, interfaces.TransportShm, interfaces.ProtocolHello, timeout)
}
