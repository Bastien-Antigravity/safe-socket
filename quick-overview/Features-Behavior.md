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
    -   **Framed TCP**: Reliable, persistent connections with single-syscall message framing (stack `[512]byte` `0 allocs/op` for small frames `<= 508B` verified by `BenchmarkFramedTCP_SmallFrameZeroAlloc`, `net.Buffers` `writev` for large cleartext TCP frames, and coalesced single records for TLS). Serializes concurrent `Read`/`ReadMessage` via `readMu` independently of `writeMu`, preserves partial headers on timeout via `Peek`/`Discard`, supports header-bounded `ReadMessageBounded`, and fails closed on truncated bodies.
    -   **Heartbeat Support**: Client-driven unilateral 0-length heartbeat frames at the **2.5x safety ratio (`IdleTimeout / 2.5`)** with deterministic synchronous ticker shutdown on `Close()` / `SetIdleTimeout()`. Servers default to `HeartbeatInterval = 0` so unidirectional producer clients never suffer heartbeat traffic storms or kernel buffer stalls.
    -   **UDP**: High-speed, connectionless datagram transport with 65KB demultiplexed session channels, idle session reaping, overflow drop counters, and in-order sliding-window `ReliableConnection` (RUDP) surfacing terminal `ErrDeliveryFailed` when retransmissions are exhausted.
    -   **Shared Memory (SHM)**: Ultra-low latency IPC for local processes using `0600`-permission memory-mapped ring buffers with exclusive atomic `StatusConnecting` client claim (`ErrShmBusy`), monotonic `SessionGen` stale-handle invalidation, dead-PID zombie reclamation, and adaptive spin-wait backoff (`runtime.Gosched()` → `5µs` → `50µs` → `250µs` → `1ms`).
-   **Intelligent Protocols**:
    -   **Auto-Encryption (`auto-hello`)**: Fail-closed local-vs-remote TLS policy (`auto`, `remote_only`, `strict`, `required`, `disabled`; unknown modes fail fast with `ErrInvalidTLSMode`). Same-machine peers may use unencrypted framed TCP in `auto`/`remote_only`, while non-local peers require TLS (`ErrTLSCredentialsRequired` if unprovisioned).
    -   **Hello Protocol & Peer Verification**: Two-phase identity handshake enforcing tight `HandshakeTimeout` (`200ms`/`500ms`) during `WaitInitiation` before upgrading accepted sessions to runtime `IdleTimeout`. Cryptographically binds `HelloMsg.FromName` to mTLS leaf CN / SPIFFE URI SAN (`PeerAuthServiceAuthenticated`) and exposes `safesocket.GetPeerVerification(conn)` + `RequireVerifiedIdentity`.
    -   **Stateless Envelope (UDP)**: Zero-handshake claimed identity envelope (`PeerAuthClaimed` — unauthenticated) with lazy Cap'n Proto `HelloMsg` materialization in `GetIdentity()`.
-   **Role-Segregated & Unified Facades**: Use explicit `CreateClient` (`ClientSocket`) and `CreateServer` (`ServerSocket`) entrypoints with deterministic `SocketClient` lifecycle transitions, `SocketConfig.ShutdownTimeout` draining, and lazy-started barrier-synchronized WireTap telemetry (`FlushTelemetry`).
- **Unified Runtime Config (`ResolveRuntimeConfig` / `ResolveHybridTimeouts`)**: Single authoritative resolver for connect/handshake/idle/heartbeat/threshold/shutdown policies (`60s` client / `10m` server local TCP; `30s` client / `3m` server Docker TCP; `5s` UDP; `0` infinite SHM).

### 🚀 Polyglot SDK (C ABI v1)

The core Go engine is exposed via a validated CGO bridge (`libsafesocket`, `SAFE_SOCKET_ABI_VERSION = 1`), providing idiomatic wrappers in `safesock/` for client/server lifecycle, framed `send`/`receive` (header-bounded reads + optional `SafeSocket_ReceiveAlloc`/`SafeSocket_FreeBuffer`), and deadline/idle-timeout control. Go-only `SocketConfig` features (`Reliable` RUDP, programmatic TLS cert struct overrides, `RequireVerifiedIdentity`, `GetIdentity`/`GetPeerVerification`, and WireTap telemetry hooks) are consumed natively in Go (while `libsafesocket` still auto-discovers TLS files via `BASTIEN_TLS_*` / `/etc/bastien/tls`).

*   **[Python SDK](../safesock/python)**: `ctypes` wrapper following ecosystem coding standards.
*   **[Rust SDK](../safesock/rust)**: RAII `libloading` wrapper (`Drop` handle cleanup).
*   **[C++ SDK](../safesock/cpp)**: Header-only C++14+ RAII wrapper.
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
