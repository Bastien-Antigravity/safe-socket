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
# Features & Behavior: Safe Socket

## 🚀 Core Features

-   **Modular Transports**:
    -   **Framed TCP**: Reliable, persistent connections with single-syscall message framing (inline `[512]byte` `0 allocs/op` for small frames `<= 508B` verified by `BenchmarkFramedTCP_SmallFrameZeroAlloc`, `net.Buffers` `writev` for large cleartext TCP frames including `AutoTLSListener` local plaintext via single-reader `NewFramedTCPSocketWithReader`, and coalesced single records for TLS). Serializes concurrent `Read`/`ReadMessage` via `readMu` independently of `writeMu`, preserves partial headers on timeout via `Peek`/`Discard`, supports header-bounded `ReadMessageBounded`, and fails closed on truncated bodies.
    -   **Heartbeat Support**: Client-driven unilateral 0-length heartbeat frames at the **2.5x safety ratio (`IdleTimeout / 2.5`)** with deterministic synchronous ticker shutdown on `Close()` / `SetIdleTimeout()`, zero wrapper allocation when `interval <= 0` (`WrapConnectionWithHeartbeat`), and single-lock writes when the inner transport implements `ImplementsSerializedFrameWrite() bool`. Servers default to `HeartbeatInterval = 0` so unidirectional producer clients never suffer heartbeat traffic storms or kernel buffer stalls.
    -   **UDP**: High-speed, connectionless datagram transport with reusable 64KB `readScratch` in `ReadMessage()`, 65KB demultiplexed session channels, idle session reaping, overflow drop counters, and in-order sliding-window `ReliableConnection` (RUDP) surfacing terminal `ErrDeliveryFailed` when retransmissions are exhausted.
    -   **Shared Memory (SHM)**: Ultra-low latency IPC for local processes using `0600`-permission memory-mapped ring buffers with exclusive atomic `StatusConnecting` client claim (`ErrShmBusy`), monotonic `SessionGen` stale-handle invalidation, dead-PID zombie reclamation, atomic zero-syscall `idleTimeoutNs == 0` fast path, and adaptive spin-wait backoff (`runtime.Gosched()` → `5µs` → `50µs` → `250µs` → `1ms`).
-   **Intelligent Protocols**:
    -   **Auto-Encryption (`auto-hello`) & Pure `SocketConfig`**: Fail-closed local-vs-remote TLS policy (`auto`, `remote_only`, `local_plaintext`, `strict`, `required`, `disabled`; unknown modes fail fast with `ErrInvalidTLSMode`). Same-machine peers may use unencrypted framed TCP in `auto`/`remote_only`, while non-local peers require TLS (`ErrTLSCredentialsRequired` if unprovisioned). All TLS paths and modes are injected strictly via `SocketConfig` (zero `BASTIEN_TLS_*` env reads or hardcoded `/etc/bastien/tls` fallbacks).
    -   **Hello Protocol & Peer Verification**: Two-phase identity handshake enforcing tight `HandshakeTimeout` (`200ms`/`500ms`) during `WaitInitiation` before upgrading accepted sessions to runtime `IdleTimeout`. Cryptographically binds `HelloMsg.FromName` to mTLS leaf CN / SPIFFE URI SAN (`PeerAuthServiceAuthenticated`) and exposes `safesocket.GetPeerVerification(conn)` + `RequireVerifiedIdentity` (which fails fast on raw `tls` / `ProtocolNone` as well as non-TLS transports).
    -   **Stateless Envelope (UDP)**: Zero-handshake claimed identity envelope (`PeerAuthClaimed` — unauthenticated) with lazy Cap'n Proto `HelloMsg` materialization in `GetIdentity()`.
-   **Drop-In 11-Level Non-Owning Logger**: `safesocket.Logger` (`src/models/logger.go`) defines the 11 active canonical Printf-style levels (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) with **no `Close()` method**, so `flexible-logger`, `universal-logger`, `microservice-toolbox/logger`, or custom implementations plug directly into `SocketConfig.Logger` without lifecycle coupling or hot-path logging overhead.
-   **Role-Segregated & Unified Facades**: Use explicit `CreateClient` (`ClientSocket`) and `CreateServer` (`ServerSocket`) entrypoints with deterministic `SocketClient` lifecycle transitions, `SocketConfig.ShutdownTimeout` draining, and lazy-started barrier-synchronized WireTap telemetry (`FlushTelemetry`, UTC timestamps, pure Tier-0 channels).
- **Unified Runtime Config (`ResolveRuntimeConfig` / `ResolveHybridTimeouts`)**: Single authoritative resolver for connect/handshake/idle/heartbeat/threshold/KeepAlive (`15s` Docker / `30s` local)/shutdown policies (`60s` client / `10m` server local TCP; `30s` client / `3m` server Docker TCP; `5s` UDP; `0` infinite SHM).

### 🚀 Polyglot SDK (C ABI v1)

The core Go engine is exposed via a validated CGO bridge (`libsafesocket`, `SAFE_SOCKET_ABI_VERSION = 1`) featuring zero-copy `unsafe.Slice` sends (`SafeSocket_Send`, `SafeSocket_SendEx` three-state write reporting: `WriteStatusOK = 0`, `WriteStatusNotSent = 1`, `WriteStatusDeliveryUnknown = 2`), explicit TLS config injection (`SafeSocket_CreateWithTLS`), WireTap toggle (`SafeSocket_SetTelemetryEnabled`), and dynamic frame allocation (`SafeSocket_ReceiveAlloc` / `SafeSocket_FreeBuffer` used by default in Python, Rust, and C++ when `max_length == 0`). Go-only `SocketConfig` features (`Reliable` RUDP, `RequireVerifiedIdentity`, `GetIdentity`/`GetPeerVerification`, `SocketConfig.Logger`, and custom Go WireTap hook callbacks) are consumed natively in Go.

*   **[Python SDK](../safesock/python)**: `ctypes` wrapper supporting top-level `import safesocket` and `from safesocket import safesocket`, cold-path `HAS_*` symbol flags, and Bastien granular camelCase imports.
*   **[Rust SDK](../safesock/rust)**: RAII `libloading 0.9` wrapper (`Drop` handle cleanup) with one-time cached symbol resolution (`LoadedLibrary`) and zero per-call `dlsym`.
*   **[C++ SDK](../safesock/cpp)**: Header-only C++14+ RAII wrapper with shared `detail::SocketHandleBase` and `detail::BufferGuard`.
*   **[VBA SDK](../safesock/vba)**: 64-bit `PtrSafe` module for Microsoft Office.

Refer to the **[Polyglot SDK Documentation](../safesock/README.md)** for C ABI exports and build details.

## 🛡️ Feature Specs & Governance (BDD)
The behavior of this microservice is governed by strict specifications in the **[[business-bdd-brain|Business-Specs Brain]]**:
- **Connection Lifecycle**: [[FEAT-000-Connection-Lifecycle|FEAT-000: State Transitions]]
- **Establishment**: [[FEAT-001-Connection-Establishment|FEAT-001: Connection Management]]
- **Framing Protocol**: [[FEAT-002-Framing-Protocol|FEAT-002: Length-Prefixed Framing]]
- **Deadline Management**: [[FEAT-003-Deadline-Management|FEAT-003: Adaptive Timeouts]]
- **Identity Handshake**: [[FEAT-004-Identity-Handshake|FEAT-004: Identity Handshake & mTLS Binding]]
- **Shared Memory**: [[FEAT-005-Shared-Memory-Transport|FEAT-005: Ultra-low Latency IPC]]
- **Graceful Shutdown**: [[FEAT-006-Graceful-Shutdown|FEAT-006: Safe Termination]]
- **Reconnection Strategy**: [[FEAT-007-Reconnection-Strategy|FEAT-007: Fail-Fast & Fleet Recovery]]
- **Resource Boundaries**: [[FEAT-008-Resource-Boundaries|FEAT-008: Memory Isolation]]
- **Auto-Hello & Telemetry**: [[FEAT-009-Auto-Hello-And-WireTap-Telemetry|FEAT-009: Auto-Hello & WireTap Telemetry]]
- **Polyglot C ABI & Three-State Write Semantics**: [[FEAT-010-Polyglot-C-ABI-And-Three-State-Write-Semantics|FEAT-010: Polyglot C ABI v1 & Write Semantics]]
- **Drop-In Logger Decoupling**: [[FEAT-011-Drop-In-Logger-Decoupling-And-Observability|FEAT-011: Drop-In Logger & Observability]]
