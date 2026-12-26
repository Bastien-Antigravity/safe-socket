---
tags:
- '#ai/ignore'
- '#zone/3-fleet'
- '#service/safe-socket'
- '#type/overview'
- '#state/active'
microservice: safe-socket
type: overview
status: active
---
# Architecture Overview

`safe-socket` is built with a layered architecture to separate high-level operations, protocol logic, and low-level transport mechanisms. This modularity allows for easy extension, such as adding new transports or protocols without changing the public API.

## High-Level Workflow

The following diagram illustrates the lifecycle of a socket creation and configuration:

```mermaid
flowchart LR
    Start([factory.Create*]) -- "profile:identity" --> Parse{Resolve Profile & Config}
    
    Parse --> Transport{Transport?}
    
    Transport -- "Framed TCP" --> DialTCP[TCP Dial / Listen]
    Transport -- "AutoTLS" --> DialAuto["AutoTLS (0x16 peek)"]
    Transport -- "TLS" --> DialTLS[TLS Dial / Listen]
    Transport -- "UDP" --> DialUDP[UDP + Optional RUDP]
    Transport -- "SHM" --> DialSHM["SHM (0600 Ring)"]
    
    DialTCP --> Proto{Protocol?}
    DialAuto --> Proto
    DialTLS --> Proto
    DialUDP --> Proto
    DialSHM --> Proto
    
    Proto -- "Hello" --> Handshake["HelloMsg (+ mTLS CN/SPIFFE Check)"]
    Proto -- "None" --> Heartbeat{ResolveRuntimeConfig}
    
    Handshake --> Heartbeat
    
    Heartbeat -- "Above Threshold" --> EnableHB[Heartbeat + Telemetry]
    Heartbeat -- "Below / Disabled" --> DisableHB[Direct + Telemetry]
    
    EnableHB --> Result([Ready Socket])
    DisableHB --> Result
    
    %% Styles
    style Start fill:#d32f2f,stroke:#b71c1c,stroke-width:2px,color:#fff
    style Result fill:#2e7d32,stroke:#1b5e20,stroke-width:2px,color:#fff
```

## Architectural Layers

### 1. Factory Layer (`src/factory`)
The primary entry point for the library.
- **Responsibility**: Validates inputs, `TLSMode` (`auto`, `remote_only`, `local_plaintext`, `strict`, `required`, `disabled`), and `RequireVerifiedIdentity` (rejecting raw `tls` / `ProtocolNone` as well as non-TLS transports) on the cold path; parses `profile:identity` specs via `strings.Cut` + case-insensitive `parseSocketType`; resolves hybrid defaults via `models.ResolveRuntimeConfig` / `ResolveHybridTimeouts` / `ResolveIsDocker`; and instantiates the client or server facade.
- **Key Functions**: Role-segregated `CreateClient`, `CreateClientWithConfig`, `CreateServer`, `CreateServerWithConfig`, plus unified `Create`, `CreateWithConfig`, and root `CreateHybrid` (single-line compatibility alias of `Create`).

### 2. Facade Layer (`src/facade`)
Implements the role-segregated `interfaces.ClientSocket` and `interfaces.ServerSocket` APIs (and unified `interfaces.Socket` for backward compatibility).
- **SocketClient / SocketServer**:
  - `SocketClient` enforces an atomic `CLOSED → OPENING → OPEN → CLOSING → CLOSED` lifecycle with context-canceled TCP/TLS dials, dynamic TCP KeepAlive (`15s` Docker / `30s` local), non-owning 11-level `Logger` injection (`SocketConfig.Logger`), and lock-free steady-state I/O (`atomic.Pointer`). Reconnection backoff belongs in `microservice-toolbox/go/pkg/conn_manager`.
  - `SocketServer` performs atomic connection registration under a single mutex synchronized with `ShutdownTimeout`-bounded connection draining on `Close()`, logging cold-path bind/shutdown/handshake-rejection checkpoints (`INFO`, `LOGON`, `LOGOUT`, `WARNING`, `DEBUG`) with zero hot-path `Read`/`Write` logging.
- **Connection Wrappers**:
    - `HandshakeConnection`: Stores the received Cap'n Proto `HelloMsg` alongside its explicit `models.PeerVerification` trust level (`PeerAuthClaimed` vs. `PeerAuthServiceAuthenticated`).
    - `EnvelopedConnection`: Handles per-packet Cap'n Proto `PacketEnvelope` encapsulation for stateless UDP (`udp-hello`) with lazy cached `HelloMsg` materialization on `GetLastIdentity()`.
    - `ReliableConnection`: Implements sliding-window in-order Reliable UDP (RUDP) over the 17-byte header, bounded in-flight retransmissions, duplicate suppression, synchronous `retryLoop` shutdown, and terminal `ErrDeliveryFailed`. `GetIdentity` and `GetPeerVerification` peel `*ReliableConnection` transparently.
    - `HeartbeatConnection`: Attached only via `WrapConnectionWithHeartbeat` when `interval > 0` (zero wrapper allocation when disabled). Dispatches unilateral 0-length heartbeat frames at the `2.5x` safety ratio (`IdleTimeout / 2.5`) with synchronous ticker shutdown on `Close()` and `SetIdleTimeout()`, and skips redundant outer `writeMu` locking when the inner transport implements `ImplementsSerializedFrameWrite() bool`.
    - `TelemetryConnection`: Lock-free atomic WireTap decorator with lazy background worker startup, UTC timestamps, pure Tier-0 channels (`safesocket:lifecycle`, `safesocket:heartbeat`, `safesocket:frame`), and barrier-acknowledged `FlushTelemetry(timeout)`.

### 3. Protocol & Profile Layer (`src/protocols`, `src/profiles`)
Defines data structures, handshakes, and transport/protocol bindings above the transport layer.
- **Consolidated `BaseProfile` (`src/profiles/base_profile.go`)**: All concrete profiles (`TCPProfile`, `TLSProfile`, `AutoHelloServerProfile`, `UdpProfile`, `ShmProfile`) are zero-cost type aliases over a single `BaseProfile` struct.
- **Hello Protocol**: Sends a unilateral client-to-server Cap'n Proto `HelloMsg` (`FromName`, `FromHost` via 30s-TTL cached `MachineDetector.Hostname()`, `FromAddress`, `ToAddress`, `FromPublicIP`). When mTLS client verification is active, `SocketServer.Accept()` cryptographically binds `HelloMsg.FromName` against the leaf certificate's CommonName / SPIFFE URI SAN.
- **Stateless Envelope**: Wraps UDP packets in `PacketEnvelope` (`SenderID` + `Payload`); conveys an unauthenticated claimed identity (`PeerAuthClaimed`).

### 4. Transport Layer (`src/transports`)
Handles raw I/O operations.
- **Framed TCP (`FramedTCPSocket` / `FramedTCPListener`)**: 4-byte Big-Endian length-prefixed framing with independent `readMu` and `writeMu`, lossless `Peek(4)` partial-header handling, fail-closed incomplete-body closure, header-bounded `ReadMessageBounded`, inline `smallWriteBuf` (`0 B/op`, `0 allocs/op` for `<=508B`), `writev` scatter-gather for large cleartext TCP frames, and `NewFramedTCPSocketWithReader(conn, reader, timeout)` for zero-double-buffering handoff.
- **AutoTLS (`AutoTLSListener`, `TransportAutoTLS`)**: Dual-mode TCP listener using 1-byte `0x16` TLS ClientHello wire peeking to serve same-machine plaintext `tcp-hello` and remote mTLS `tls-hello` on a single port, failing closed (`ErrTLSCredentialsRequired`) on non-local plaintext traffic. On the local plaintext path, hands `(rawConn, br)` directly to `NewFramedTCPSocketWithReader` so raw `*net.TCPConn` is preserved for zero-copy `writev(2)`. On the TLS path, unwraps `*peekedNetConn` under `*tls.Conn` in `underlyingTCPConn()` for socket tuning.
- **TLS (`ConnectTLSContextWithKeepAlive` / `ListenTLSWithKeepAlive`)**: Encrypted framed TCP supporting server-authenticated TLS and mutual TLS (`tls.RequireAndVerifyClientCert`) with pure `SocketConfig` credential injection (zero `BASTIEN_TLS_*` env reads) and `underlyingTCPConn()` socket tuning.
- **UDP (`UdpSocket` / `UdpListener`)**: Connectionless datagrams (up to 64 KB) with reusable `readMu`-guarded 64 KB `readScratch` in `ReadMessage()`, per-peer demultiplexing, overflow counters (`DroppedPackets`, `DroppedSessions`), non-blocking accept queuing, and idle session reaping.
- **Shared Memory (`ShmTransport` / `ShmListener`)**: `0600`-permission memory-mapped SPSC ring buffers (`1024B` 128-byte cache-line-aligned header + 2 × 32 MB rings) with exclusive atomic `StatusConnecting` claim (`ErrShmBusy`), monotonic `SessionGen`, dead-PID zombie reclamation, and atomic `idleTimeoutNs` with a zero-syscall fast path when `idleTimeoutNs <= 0` (infinite wait).

## Core Concepts

### Deadline, Heartbeat & Shutdown Management
- **Single Runtime Resolver**: `models.ResolveRuntimeConfig` consolidates connect/handshake/idle timeouts, `2.5x` heartbeat intervals, minimum thresholds (`300ms` network, `150ms` local, `50ms` SHM), and `ShutdownTimeout` (`5s` default).
- **Activity-Refresh Model**: Successful reads and writes refresh coalesced idle deadlines; setting `DisableTimeout: true`, `Deadline < 0`, or `SetIdleTimeout(0)` enters infinite wait.

### Identity Propagation & Verification
- **Compound Profiles**: Uses `profile:identity` syntax (e.g., `auto-hello:config-server`) to inject service names into the handshake.
- **Unified Inspection**: Retrieve handshake metadata via `safesocket.GetIdentity(conn)` and cryptographic verification state (`PeerAuthClaimed` vs. `PeerAuthServiceAuthenticated`) via `safesocket.GetPeerVerification(conn)`.

### Performance & KeepAlive Defaults
The library separates fail-fast handshake timeouts from transport-aware hybrid idle timeouts and TCP KeepAlive intervals (`ResolveHybridTimeouts` / `ResolveRuntimeConfig`):
- **Handshake Timeouts**: Network `500ms`, Local `200ms`, SHM `100ms`.
- **Hybrid Idle Timeouts**: Local TCP (`60s` client / `10m` server), Docker TCP (`30s` client / `3m` server), UDP (`5s`), SHM (`0` infinite wait).
- **Dynamic TCP KeepAlive**: `30s` local (`LocalTCPKeepAlivePeriod`) vs. `15s` Docker (`DockerTCPKeepAlivePeriod`), resolved via `SocketConfig.IsDocker` or `DOCKER_ENV == "true"`.
