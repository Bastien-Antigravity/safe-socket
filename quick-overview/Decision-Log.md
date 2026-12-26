---
microservice: safe-socket
type: decision-log
status: active
tags:
- '#service/safe-socket'
- '#ai/ignore'
- '#zone/3-fleet'
- '#type/decision-log'
- '#state/active'
---
# Decision Log

Historical record of significant architectural and technical decisions for `safe-socket`.

- **RC Hardening, Hot-Path Zero-Copy, Pure `SocketConfig` & 11-Level Drop-In Logger (2026-12-26)**:
    - **Code Simplification**: Consolidated 6 profile files into a single `src/profiles/base_profile.go` (`BaseProfile` + zero-cost aliases), deleted dead `AutoServerProfile`, simplified `CreateHybrid` to a 1-line alias of `Create`, peeled `*ReliableConnection` in `GetIdentity`/`GetPeerVerification`, and deduplicated Python (`_SafeSocketHandleBase`), Rust (`SocketHandle`), and C++ (`detail::SocketHandleBase`) SDK handles.
    - **Hot-Path Optimizations**: Eliminated double-buffering & preserved raw `*net.TCPConn` `writev(2)` on `AutoTLSListener` local plaintext via `NewFramedTCPSocketWithReader`; added `WrapConnectionWithHeartbeat` (zero wrapper alloc when disabled) + single-lock `ImplementsSerializedFrameWrite()`; replaced SHM `idleTimeout` with atomic `idleTimeoutNs` zero-syscall fast path; added reusable 64KB `readScratch` in UDP `ReadMessage()`; cached `MachineDetector.Hostname()` (30s TTL) & skipped DNS for raw IP literals; switched CGO `SafeSocket_Send`/`SafeSocket_SendEx` to zero-copy `unsafe.Slice`; cached `libloading 0.9` symbols in Rust; defaulted `receive(0)` to `SafeSocket_ReceiveAlloc` across Python/Rust/C++.
    - **Pure `SocketConfig` Dynamism & 11-Level Non-Owning Logger**: Removed all out-of-`AppConfig` `BASTIEN_TLS_*`, `STRICT_LOGGER`, `CONTAINER` env reads and `/etc/bastien/tls` fallbacks (enforced via `SAFE_SOCKET_ENV_LEAK` in `fleet.sh audit`); added `SocketConfig.IsDocker`, `SocketConfig.Logger`, dynamic TCP KeepAlive (`15s` Docker / `30s` local), `local_plaintext` -> `remote_only` normalization, and canonical 11-level non-owning `Logger` with zero hot-path logging and Zone-2 drop-in/anti-recursion tests (`ADR-004`, `FEAT-010`, `FEAT-011`).
    - **Repo Hygiene & Docs Parity**: Removed committed C++ binaries & unused `.dockerignore`, synced `standalone.yaml` + `watchdog-agent/src/config/heal.go`, updated `ci.yml`/`release.yml`/`Makefile`/registries, added root `ARCHITECTURE.md` & `TESTING.md`, and synced `quick-overview/` and `obsidian-brain` specs.
- **RC Hardening & C ABI v1 (2026-12-13)**:
    - **Deterministic Lifecycle & Lock-Free Hot Path**: Replaced check-then-connect in `SocketClient.Open()` with a `CLOSED → OPENING → OPEN → CLOSING → CLOSED` state machine, context-canceled TCP/TLS dials, and `atomic.Pointer` steady-state I/O; added `SocketConfig.ShutdownTimeout` + unified single-lock `SocketServer` registration/draining; made `HeartbeatConnection`, `ReliableConnection`, and `UdpListener` worker exit synchronous.
    - **Lossless/Fail-Closed Framing & True Zero-Alloc Small Writes**: Serialized `FramedTCPSocket.Read`/`ReadMessage` with `readMu`, unified `Peek(4)` header handling (retaining partial headers across timeout, returning `io.ErrUnexpectedEOF` on mid-header EOF, closing stream on incomplete body), added `ReadMessageBounded`, and moved the `<=508B` write buffer inline (`smallWriteBuf`) for verified `0 B/op`, `0 allocs/op`.
    - **Fail-Closed `auto-hello` & `PeerVerification`**: Added `ValidateTLSMode` (`ErrInvalidTLSMode`), rejected unprovisioned remote plaintext with `ErrTLSCredentialsRequired` on both client and server in `"auto"` mode, closed the empty-CN/SAN mTLS identity bypass via `ClientCertRequired`, and exposed `GetPeerVerification(conn)` + `RequireVerifiedIdentity`.
    - **Ordered RUDP, Bounded UDP Sessions, Exclusive `0600` SHM & Barrier Telemetry**: Added in-order sliding-window RUDP delivery (`rudpMaxWindow = 256`) and terminal `ErrDeliveryFailed`; added UDP overflow counters and idle session reaping; switched SHM default permissions to `0600` with atomic `StatusConnecting` claim (`ErrShmBusy`) and monotonic `OffsetSessionGen`; made telemetry worker start lazy with barrier-acknowledged `FlushTelemetry`; consolidated runtime timeouts into `ResolveRuntimeConfig` and hardened `libsafesocket` C ABI v1 (`SAFE_SOCKET_ABI_VERSION 1`).
- **Dual-Mode `auto-hello` mTLS & SoC SHM Split (2026-12-06)**:
    - Added `TransportAutoTLS` (`AutoTLSListener` 1-byte `0x16` TLS ClientHello wire peeking), cold-path X.509 / SPIFFE identity extraction (`src/utils/tls_resolver.go`), and split SHM ring primitives into `src/transports/shm_ring.go` + `shm_connection.go`.
- **v1.9.1 (2026-11-27)**: Two-Phase Handshake Isolation, Unified Hybrid Timeouts, Role Segregation & Hot-Path Hardening (`ADR-003`).
    - **Two-Phase Handshake Isolation**: `SocketServer.Accept()` now enforces tight `HandshakeTimeout` (`200ms`/`500ms`) during `proto.WaitInitiation(conn)` before upgrading accepted connections to the runtime `IdleTimeout` (`10m`/`3m`), blocking Slow-Loris stalls.
    - **Single-Attempt Fail-Fast `SocketClient.Open()`**: Removed the conflicting exponential-backoff retry loop and `MaxRetries`/`RetryInterval` fields from `SocketClient`/`SocketConfig`; fleet reconnection backoff is delegated solely to `microservice-toolbox/conn_manager`.
    - **Role-Segregated Interfaces**: Added `ClientSocket` / `ServerSocket` (`CreateClient`, `CreateClientWithConfig`, `CreateServer`, `CreateServerWithConfig`).
    - **Unified Hybrid Defaults & Client-Driven Heartbeats**: Unified `Create` and `CreateHybrid` around `ResolveHybridTimeouts`, honored infinite waits (`DisableTimeout: true` / `Deadline < 0` / `SetIdleTimeout(0)`), preserved custom `SetReadDeadline`/`SetWriteDeadline`, and disabled server-outbound heartbeats when `HeartbeatInterval <= 0`.
    - **Hot-Path & Transport Fixes**: Stack-allocated `[512]byte` (`0 B/op` for `<= 508B` writes) and `net.Buffers` `writev` framing + close-on-partial-write in `FramedTCPSocket`, `underlyingTCPConn()` TLS socket optimization unwrapping, multi-session SHM reconnects with `ShmProfile` identity separation + adaptive spin backoff + write/read mutexes, 65KB UDP `demuxLoop` session routing, Darwin CGO `get_socket_error()` / `free_socket_error()` getter with `runtime.LockOSThread()`, and Bastien-standard Python SDK modularization.
- **v0.0.1 (2026-05-17)**: Hardened repository stability and thread-safety.
    - **Thread-Safety**: Implemented mutex protection in `HeartbeatConnection` to prevent race conditions during concurrent I/O.
    - **Robust Recovery**: Added jittered exponential backoff to `SocketClient.Open` for autonomous reconnection.
    - **Configuration Compliance**: Removed direct environment variable overrides (`SAFE_SOCKET_*`) to align with the ecosystem's centralized configuration standards (Rule 3/7).
- **v1.9.0 (2026-05-15)**: Standardized "Infinite Wait" (0) logic across all transports (TCP, UDP, SHM). This allows users to disable idle timeouts for persistent connections that should remain open indefinitely unless explicitly closed.
- **CI Stabilization (2026-05-15)**: Migrated to `golangci-lint` v1.64.2 and standardized CI workflows to ensure consistent code quality and faster feedback loops across the polyglot SDK.
- **SDK Polyglot Refactoring (2026-05-14)**: Relocated CGO bridge to `src/cgo_bridge` and updated Python, Rust, C++, and VBA bindings to maintain functional parity with the core Go implementation and simplify cross-language development.
- **Zombie Detection (2026-05-13)**: Implemented silent-peer detection to identify and clean up "zombie" connections that are no longer responsive but haven't been formally closed. Verified via dedicated stress and scenario unit tests.

---
[Back to Map of Content](./Ecosystem-Map-MOC.md)
