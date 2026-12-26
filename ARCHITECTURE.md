---
microservice: safe-socket
type: architecture
status: active
language: go
tags:
- '#service/safe-socket'
- '#domain/networking'
- '#zone/3-fleet'
- '#type/architecture'
- '#state/active'
---

# Architecture: safe-socket

`safe-socket` is the Tier-0 framed transport library for the Bastien-Antigravity polyglot ecosystem (Go reference core + CGO C ABI v1 bindings for Python, Rust, C++14+, and VBA). It has **zero** internal Bastien library dependencies so every higher-tier library (`distributed-config`, `flexible-logger`, `universal-logger`, `microservice-toolbox`) and microservice (`config-server`, `notif-server`, `log-server`) can depend on it without cycles.

---

## 1. Layered Topology

```text
+------------------------------------------------------------------------------+
|  Root Facade (safe_socket.go)                                                |
|  CreateClient / CreateServer / Create* / GetIdentity / GetPeerVerification   |
|  SetTelemetryEnabled / SetTelemetryHook / FlushTelemetry / Logger aliases    |
+--------------------------------------+---------------------------------------+
                                       |
         +-----------------------------+-----------------------------+
         v                                                           v
+-------------------------------+                     +------------------------------+
| Factory (src/factory/)        |                     | Polyglot C ABI v1            |
| - strings.Cut profile parsing |                     | cmd/libsafesocket/main.go    |
| - Cold-path TLSMode &         |                     | src/cgo_bridge/              |
|   RequireVerifiedIdentity     |                     | - Positive atomic handles    |
| - Unified BaseProfile         |                     | - Zero-copy Send / SendEx    |
|   (src/profiles/)             |                     | - Bounded Receive &          |
+---------------+---------------+                     |   ReceiveAlloc / FreeBuffer  |
                |                                     | - safesock/{py,rs,cpp,vba}   |
                v                                     +--------------+---------------+
+--------------------------------------------------------------------+---------------+
| Facade Layer (src/facade/)                                                         |
| - SocketClient (CLOSED -> OPENING -> OPEN -> CLOSING -> CLOSED, atomic.Pointer)    |
| - SocketServer (atomic conn registration, two-phase handshake, ShutdownTimeout)    |
| - Decorators: HandshakeConnection | EnvelopedConnection | ReliableConnection       |
|               HeartbeatConnection (skipped when interval<=0) | TelemetryConnection |
+--------------------------------------+---------------------------------------------+
                                       |
                                       v
+------------------------------------------------------------------------------------+
| Protocols (src/protocols/) & Schemas (src/schemas/messages.capnp)                  |
| - HelloProtocol: Cap'n Proto HelloMsg (cached Hostname, ServiceAddress)            |
| - Stateless UDP PacketEnvelope (DecapsulateSender zero-alloc hot path)             |
+--------------------------------------+---------------------------------------------+
                                       |
                                       v
+------------------------------------------------------------------------------------+
| Transport Layer (src/transports/)                                                  |
| - FramedTCPSocket / FramedTCPListener: 4B BE framing, inline 512B stack buffer,    |
|   writev(2) scatter-gather, readMu Peek(4) + fail-closed body reads                |
| - AutoTLSListener: single-port 0x16 peek -> direct *net.TCPConn + single           |
|   bufio.Reader handoff on local plaintext (preserving writev(2)) vs mTLS remote    |
| - UdpListener / UdpSocket: 64KB demuxer, idle session reaper, reusable scratch     |
| - ShmTransport / ShmListener: 0600 2x32MB SPSC mmap rings, atomic idleTimeoutNs    |
+------------------------------------------------------------------------------------+
```

```mermaid
flowchart LR
    Caller["Go / Python / Rust / C++ / VBA"] --> Factory["src/factory (Cold-Path Validation)"]
    Factory --> Facade["SocketClient / SocketServer"]
    Facade --> AutoTLS["AutoTLSListener (0x16 Peek)"]
    Facade --> TCP["FramedTCPSocket (4B BE + writev)"]
    Facade --> UDP["UdpListener + Optional RUDP"]
    Facade --> SHM["ShmTransport (2x32MB SPSC Ring)"]
    AutoTLS -- "Local Plaintext" --> TCP
    AutoTLS -- "0x16 Remote mTLS" --> TLS["*tls.Conn + X.509/SPIFFE Binding"]
    TLS --> TCP
```

---

## 2. Core Architectural Invariants

1. **Pure `SocketConfig` Dynamism (Zero Out-of-Scope Environment Side-Channels)**:
   - `safe-socket` does **not** probe `BASTIEN_TLS_*`, `STRICT_LOGGER`, `CONTAINER`, or hardcoded host paths (`/etc/bastien/tls`).
   - All TLS credentials (`CertFile`, `KeyFile`, `CAFile`, `TLSMode`, `VerifyClient`, `RequireVerifiedIdentity`), loggers (`Logger`), timeouts (`Deadline`, `DisableTimeout`, `HandshakeTimeout`, `HeartbeatInterval`, `ShutdownTimeout`), and optional container mode (`IsDocker`) flow explicitly through `models.SocketConfig` (or `SafeSocket_CreateWithTLS` across the C ABI).
   - `models.IsDockerRuntime()` checks `DOCKER_ENV == "true"` only when `SocketConfig.IsDocker` is nil.
   - Mechanically enforced by `./fleet.sh audit` (`SAFE_SOCKET_ENV_LEAK`).

2. **Single-Reader `AutoTLSListener` & Zero-Copy `writev(2)` Preservation (`ADR-004`)**:
   - `AutoTLSListener.Accept()` peeks 1 byte via a single `*bufio.Reader`:
     - **`0x16` (TLS ClientHello)**: Wraps `rawConn` + `br` in `peekedNetConn` for `tls.Server(...)`, extracts verified X.509 Subject CN and `spiffe://.../sa/<service>/...` URI SANs, and unwraps `*peekedNetConn` under `*tls.Conn` in `FramedTCPSocket.underlyingTCPConn()` for `TCP_NODELAY`, dynamic KeepAlive (`15s` Docker / `30s` local), and 4 MB OS socket buffers.
     - **Plaintext (`!= 0x16`, local peers only unless `TLSMode == "disabled"`)**: Passes the raw `*net.TCPConn` and the existing `*bufio.Reader` directly to `NewFramedTCPSocketWithReader(rawConn, br, timeout)` — zero stacked readers, zero `peekedNetConn` wrapper, preserving `FramedTCPSocket.Write` Fast Path 2 (`net.Buffers` `writev(2)` zero-copy scatter-gather) for payloads `> 508B`.

3. **3-State Framed Write Semantics & Hot-Path Purity**:
   - Payloads `<= 508B` (including 0-byte unilateral heartbeats) write into an inline `smallWriteBuf [512]byte` (`0 B/op`, `0 allocs/op`).
   - Any write failure after `> 0` wire bytes closes the underlying transport immediately and returns `*WriteDeliveryUnknownError` (`errors.Is(err, ErrDeliveryUnknown)` / `IsDeliveryUnknown(err)` / C ABI `WriteStatusDeliveryUnknown = 2`), preventing unsafe replays. Failures with `0` wire bytes written report `NOT_SENT` (`WriteStatusNotSent = 1`).
   - `WrapConnectionWithHeartbeat` skips allocating `HeartbeatConnection` completely when `interval <= 0` (servers, SHM, UDP, `DisableTimeout`), and active `HeartbeatConnection` skips its outer `writeMu` when the inner transport implements `ImplementsSerializedFrameWrite() bool` (`FramedTCPSocket`, `ShmTransport`).
   - `ShmTransport` stores `idleTimeoutNs` atomically and returns immediately from `refreshReadDeadline`/`refreshWriteDeadline` when `idleTimeoutNs <= 0` (zero `time.Now()` syscall and zero cross-core activity cache-line writes in SHM's default infinite-wait mode).
   - `TelemetryConnection` emits 100% UTC timestamps (`time.Now().UTC()`) over pure Tier-0 channels (`safesocket:lifecycle`, `safesocket:heartbeat`, `safesocket:frame`) with zero overhead when disabled.

4. **Drop-In 11-Level Non-Owning `Logger` Contract (`FEAT-011`)**:
   - `safesocket.Logger` (defined in `src/models/logger.go`, aliased in `src/interfaces/logger.go` and root `safe_socket.go`) defines the 11 canonical variadic Printf-style methods matching `flexible-logger`, `universal-logger`, `distributed-config`, and `microservice-toolbox/go/pkg/logger` (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) and intentionally omits `Close()`.
   - Cold-path checkpoints (`Listen`, `LOGON`, `LOGOUT`, `WARNING` on rejected handshakes/mTLS mismatches/forced drain, `DEBUG` on 0-byte probes/local fallback) emit bounded logs, while steady-state `Read`/`Write`/`Receive`/heartbeat ticks emit **zero** logs — preventing recursive feedback loops even when a `flexible-logger` network sink writes over `safe-socket`.

5. **Polyglot C ABI v1 (`SAFE_SOCKET_ABI_VERSION = 1`, `FEAT-010`)**:
   - `cmd/libsafesocket` exports validated C symbols with `runtime.LockOSThread()`, `_Thread_local` error buffers, strictly positive `atomic.Uint32`-masked handles, zero-copy `unsafe.Slice` synchronous `Send`/`SendEx`, bounded `SafeSocket_Receive`, and exact-size `SafeSocket_ReceiveAlloc`/`SafeSocket_FreeBuffer`.
   - Python (`safesock/python`), Rust (`safesock/rust`, `libloading 0.9` with cached symbol table), and C++ (`safesock/cpp`, `detail::SocketHandleBase`) default unbounded receives (`max_length == 0`) to `SafeSocket_ReceiveAlloc` with RAII buffer cleanup.

---

*Related Governance*: [[ADR-001-Safe-Socket-Protocol]], [[ADR-003-Safe-Socket-Handshake-Isolation-And-Hybrid-Timeouts]], [[ADR-004-Safe-Socket-Dual-Mode-AutoTLS-Pure-Config-And-Zero-Copy-FFI]], [[FEAT-010-Polyglot-C-ABI-And-Three-State-Write-Semantics]], [[FEAT-011-Drop-In-Logger-Decoupling-And-Observability]].
