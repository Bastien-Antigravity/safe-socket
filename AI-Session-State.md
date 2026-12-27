---
microservice: safe-socket
type: session-state
status: active
tags:
  - '#service/safe-socket'
  - '#type/session-state'
  - '#state/active'
  - '#zone/3-fleet'
---

# AI Session State: safe-socket

Mission-ID: MISSION-AUTONOMOUS-001
Trace-ID: TRACE-AUTONOMOUS-001
Status: Active / Ready

## Latest Audit & Hardening Session (2026-11-27)
- **Architectural Cleanup**: Removed committed binaries & duplicate C headers; unified `Create*` and `CreateHybrid` onto `ResolveHybridTimeouts`; honored infinite waits (`DisableTimeout: true` / `Deadline < 0` / `SetIdleTimeout(0)`); segregated `ClientSocket` / `ServerSocket` facades; removed redundant backoff loop from `SocketClient.Open` (delegated to `microservice-toolbox/conn_manager`).
- **Critical Transport & FFI Fixes**:
  - `SocketServer.Accept()`: Two-phase timeout isolation (`HandshakeTimeout` during `WaitInitiation`, immediate close on stall/corrupt packet, upgrade to `IdleTimeout` post-handshake).
  - `FramedTCPSocket`: Unwraps `*tls.Conn` in `underlyingTCPConn()`; single-write atomic framing (`[512]byte` stack buffer for `<=508B`, `net.Buffers` `writev` for large cleartext TCP, coalesced buffer for TLS, close on partial write failure); atomic `idleTimeoutNs` + preserved custom read/write deadlines.
  - `ShmTransport` / `ShmListener`: Reconnectable session lifecycle, isolated `NewShmProfileWithIdentity`, `writeMu`/`readMu` synchronization, adaptive spin backoff (`1µs -> 50µs`), lock-free status checks on accept/close.
  - `UdpListener` / `UdpSocket`: 65KB `demuxLoop` session routing for non-truncated datagrams and multi-packet `ReliableConnection` sessions.
  - `cgo_bridge` & Python SDK: Added Darwin-safe C `get_socket_error()` / `free_socket_error()` with `runtime.LockOSThread()`, atomic `NextHandle`, modular Python SDK with Bastien granular camelCase aliasing, and consolidated `scenario_test.py`.
- **Docs & Specs Synced**: Updated `FEAT-000`, `FEAT-003`, `FEAT-004`, `FEAT-007`, added `FEAT-009`, updated `ADR-001`, created `ADR-003`, updated `07-Hidden-Patterns-and-Gotchas.md` `#11`, and added `Benchmark*` (`-benchmem`) + `TestHandshakeSlowLorisTimeout` + `TestRoleSegregatedClientAndServer`.

## Wave 4: SoC Architecture Restructuring (2026-12-06)
- **Shared-Memory Ring Decomposition (`src/transports/`)**: Split `shm_connection.go` (563L) into `shm_ring.go` (SPSC layout constants, `ShmAddr`, wrapped ring read/write primitives, adaptive spin backoff, peer liveness & deadline helpers) and `shm_connection.go` (`ShmTransport` lifecycle & framed `Read`/`Write` methods) with zero public API changes and all 54 Go tests preserved.

---

## 2026-12-06 — Hybrid Distributed Security Phase 3 (`auto-hello` Dual-Mode mTLS & Identity Binding)
- Implemented `TransportAutoTLS` (`src/interfaces/profile.go`, `safe_socket.go`), `AutoHelloServerProfile` (`src/profiles/tls_profile.go`), cold-path TLS credential/identity resolution (`src/utils/tls_resolver.go`), and 1-byte `0x16` peeking `AutoTLSListener` (`src/transports/auto_tls_listener.go`).
- Updated `SocketServer.Accept()` and `SocketClient.attemptOpen()` to enforce X.509 CN / SPIFFE URI SAN cryptographic binding to `HelloMsg.FromName` and automatic same-machine `tcp-hello` vs. external-IP `tls-hello` switching.
- Added `auto_tls_test.go`, rebuilt `safesock/libsafesocket/libsafesocket.dylib`, and verified `GOWORK=off go test -race ./...` + `validate-compliance safe-socket --strict-imports --strict-lean` (`ALL CLEAR`, 0 removed tests).

## 2026-12-07 — Native `auto` Mode Unprovisioned Pre-Populated TLS Fix
- Exported `utils.FileExists` and updated `ListenAutoTLS` + `SocketClient.attemptOpen()` so pre-populated nonexistent `/etc/bastien/tls/*.crt` paths in `native.yaml` degrade cleanly to local `tcp-hello` in `tls_mode: "auto"`, while partial/corrupt files or `strict`/`remote_only` modes still fail fast.
- Added `TestAutoHelloServer_BootsCleanlyWhenPrepopulatedTLSPathsMissingInAutoMode` and rebuilt `libsafesocket.dylib`.

## 2026-12-07 — Dead-Code Pruning (`staticcheck U1000`)
- Removed unused unexported `wrapConnectionWithTelemetry` alias in `src/facade/telemetry_wrapper.go` and aligned `AGENTS.md` to `WrapConnectionWithTelemetry`.

## 2026-12-09 (CI Hotfix) — Self-Contained `libsafesocket.h`
- Inlined `helpers.h` error prototypes (`#ifndef HELPERS_H` with `extern "C"` C++ guards) directly into `cmd/libsafesocket/main.go` and regenerated `safesock/libsafesocket/libsafesocket.h` so external C/C++ consumers never fail on relative `#include "../../src/cgo_bridge/helpers.h"`.

## 2026-12-13 — RC Hardening, Fail-Closed `auto-hello`, Ordered RUDP, Exclusive SHM & C ABI v1
- **Lifecycle & Framing**: Replaced `SocketClient` open/close check with a deterministic `CLOSED -> OPENING -> OPEN -> CLOSING -> CLOSED` state machine, `context.Context` dial cancellation (`ConnectContext`/`ConnectTLSContext`), config snapshotting under `mu`, and lock-free `atomic.Pointer` steady-state I/O; added `SocketConfig.ShutdownTimeout` + single-lock `SocketServer` registration/draining; made `HeartbeatConnection`, `ReliableConnection`, and `UdpListener` worker shutdown synchronous; added `FramedTCPSocket.readMu`, unified `Peek(4)` header handling (retaining partial headers across timeout, failing closed with `io.ErrUnexpectedEOF` on mid-header EOF, and closing streams on incomplete bodies), `ReadMessageBounded`, and inline `smallWriteBuf` (`0 B/op`, `0 allocs/op` for `<=508B` verified by `BenchmarkFramedTCP_SmallFrameZeroAlloc`).
- **Security**: Added `utils.ValidateTLSMode` (`ErrInvalidTLSMode`), fail-fast `verifyClient=true` without `caFile`, and strict local-only plaintext fallback in `"auto"` mode (`ErrTLSCredentialsRequired` for unprovisioned non-local peers on both client and server); closed the empty-CN/SAN mTLS bypass via `ClientCertRequired`; exposed additive `GetPeerVerification(conn)` (`PeerAuthClaimed` vs `PeerAuthServiceAuthenticated`) and `SocketConfig.RequireVerifiedIdentity`.
- **Reliability, SHM & Telemetry**: Upgraded `ReliableConnection` to bounded sliding-window in-order delivery (`rudpMaxWindow = 256`), single scratch read buffer, and terminal `ErrDeliveryFailed`; added UDP overflow counters (`DroppedPackets`, `DroppedSessions`), non-blocking `acceptChan`, and idle session reaping (respecting forever-mode `SetIdleTimeout(0)`); hardened SHM with default `0600` permissions (`SocketConfig.ShmPerm`), atomic `StatusConnecting` exclusive client claim (`ErrShmBusy`), monotonic `OffsetSessionGen` (`656`), and zombie PID reclamation; removed `init()` telemetry goroutine in favor of lazy start and barrier-acknowledged `FlushTelemetry`.
- **Config & C ABI v1**: Consolidated runtime timeout/heartbeat/shutdown rules into `models.ResolveRuntimeConfig`; added zero-alloc `HelloProtocol.DecapsulateSender` with lazy cached `HelloMsg` in `EnvelopedConnection.GetLastIdentity()`; added `SAFE_SOCKET_ABI_VERSION 1`, `SafeSocket_GetABIVersion`, `SafeSocket_ReceiveAlloc`/`SafeSocket_FreeBuffer`, full pointer/length/`NaN`/`Inf` checks, bounded CGO reads, negative `max_length` guards in Rust/C++/Python, `make verify-abi`, and `benchmarks_test.go`.


---

## 2026-12-16 (UTC) — Polyglot TLS C-ABI Exports & Telemetry Binding Parity (Mission: `TOOLBOX-AUDIT-2026-12-16`)
- **CGO & C ABI (`src/cgo_bridge/socket.go`, `cmd/libsafesocket/main.go`)**: Exported `SafeSocket_CreateWithTLS` and `SafeSocket_SetTelemetryEnabled`; rebuilt self-contained `safesock/libsafesocket/libsafesocket.h` and `libsafesocket.dylib`.
- **Polyglot Bindings (`safesock/{python,rust,cpp}`)**: Extended `SocketConfig` across Python, Rust, and C++ with `cert_file`, `key_file`, `ca_file`, `tls_mode`, and `verify_client`, preferring `SafeSocket_CreateWithTLS` with safe fallback to `SafeSocket_CreateExtended`.
- **Verification**: Go (`go test -count=1 -race ./...`), Rust (`cargo test` 1/1), Python (`pytest` 3/3), and `./fleet.sh audit --repo safe-socket` (`0` errors, `0` advisories).

---

## 2026-12-26 (UTC) — Release-Candidate Hardening, Hot-Path Zero-Copy, Pure `SocketConfig` & 11-Level Drop-In Logger
- **Simplification & Consolidation**: Consolidated `src/profiles/` into `base_profile.go` (removed 5 redundant profile files + dead `AutoServerProfile`); simplified `CreateHybrid` to alias `Create`; peeled `*ReliableConnection` in `GetIdentity`/`GetPeerVerification`; deduplicated Python (`_SafeSocketHandleBase`), Rust (`SocketHandle`), and C++ (`detail::SocketHandleBase` + `detail::BufferGuard`) handles.
- **Hot-Path & FFI Performance**: Single-reader `NewFramedTCPSocketWithReader` preserving direct `*net.TCPConn` `writev(2)` on `AutoTLSListener` local plaintext + `*peekedNetConn` unwrapping under `*tls.Conn`; `WrapConnectionWithHeartbeat` zero-wrap when disabled + `ImplementsSerializedFrameWrite()` single-lock writes; SHM atomic `idleTimeoutNs` zero-syscall infinite-wait fast path; UDP reusable 64KB `readScratch`; 30s-TTL `MachineDetector.Hostname()` + zero-DNS IP literal check; CGO zero-copy `unsafe.Slice` sends + positive 31-bit atomic handles; Rust `libloading 0.9` one-time cached `LoadedLibrary` symbols; default `receive(0)` -> `SafeSocket_ReceiveAlloc` across Python/Rust/C++.
- **Pure `SocketConfig`, 11-Level Drop-In Logger & Telemetry**: Defined canonical 11-level non-owning `Logger` in `src/models/logger.go` (aliased in `src/interfaces` and root `safe_socket.go`) wired into `SocketConfig.Logger` with cold-path `INFO`/`LOGON`/`LOGOUT`/`WARNING`/`DEBUG` checkpoints and zero hot-path logging; stripped all `BASTIEN_TLS_*`, `STRICT_LOGGER`, `CONTAINER` env vars and `/etc/bastien/tls` fallbacks (`SAFE_SOCKET_ENV_LEAK` rule added in `08-Squad-Agent`); added `SocketConfig.IsDocker`, dynamic KeepAlive (`15s` Docker / `30s` local), `local_plaintext` normalization, and UTC pure Tier-0 telemetry channels (`safesocket:lifecycle`, `safesocket:heartbeat`, `safesocket:frame`).
- **Tests, Hygiene & Documentation**: Fixed 7 existing tests, added unit tests (`cgo_bridge`, `profiles`, `protocols`, `logger`, `AutoTLSListener` direct `writev`, pure `SocketConfig`, SHM/AutoTLS `-benchmem` benchmarks) and Zone-2 drop-in/anti-recursion logger scenario tests (`sandbox-testing/02-Scenarios/go/safe_socket_logger_dropin_test.go`); removed committed binaries & `.dockerignore`, added `standalone.yaml` + `ARCHITECTURE.md` + `TESTING.md`, upgraded `ci.yml`/`release.yml`/`Makefile`/registries, synced `quick-overview/` & `obsidian-brain` FEAT/ADR docs, and authored `FEAT-010`, `FEAT-011`, and `ADR-004`.

---

## 2026-12-27 (UTC) — Targeted Reliability Audit Corrections (Timeouts, UDP Race, RUDP Rollback, SHM Server-First & Handle Guard)
- **Timeout & Heartbeat Consistency (`src/models/hybrid_timeout.go`, `src/transports/{framed_tcp_connection,udp_connection}.go`)**: Removed `heartbeatInterval < idleTimeout` guard in `ResolveRuntimeConfig` so `HeartbeatInterval >= IdleTimeout` clamps to `IdleTimeout / 2.5`; normalized `SetIdleTimeout(d <= 0)` in `FramedTCPSocket` and `UdpSocket` to clear existing kernel `net.Conn` deadlines.
- **UDP Lock-Free Concurrency Safety (`src/transports/udp_connection.go`)**: Made `Conn` and `TransientRemoteAddr` immutable on transient sessions (gating on `closed atomic.Bool` / `sessionClosed`) and routed unconnected listener peer tracking through `dynamicRemoteAddr atomic.Pointer[net.UDPAddr]` strictly when `Conn.RemoteAddr() == nil`, eliminating `-race` hazards with zero mutex on `Write()`.
- **RUDP Deterministic Initial Write (`src/facade/reliable_connection.go`)**: Pre-validated max datagram payload (`65535 - 17`), serialized `Write()` via dedicated `writeMu` (independent of ACK `c.mu`), rolled back `unacked[seq]` + `nextSeq` on definite initial write failure (zero ghost retransmissions / sequence holes), and transitioned fail-closed terminal on `IsDeliveryUnknown(err)`.
- **SHM Server-First & C ABI Handle Guard (`src/transports/{shm_ring,shm_client}.go`, `src/cgo_bridge/initialize.go`)**: Enforced server-first SHM startup (`ErrShmServerUnavailable`, no `O_CREATE`, verifies `ServerStatus != StatusIdle` + live server PID) and switched `cgo_bridge.Register` to collision-safe `Registry.LoadOrStore`.
