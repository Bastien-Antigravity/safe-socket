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
- Removed unused unexported `wrapConnectionWithTelemetry` alias in `src/facade/telemetry_wrapper.go` and aligned `AGENTS.md` to `WrapConnectionWithTelemetry` / `WrapSocketWithTelemetry`.

## 2026-12-09 (CI Hotfix) — Self-Contained `libsafesocket.h`
- Inlined `helpers.h` error prototypes (`#ifndef HELPERS_H` with `extern "C"` C++ guards) directly into `cmd/libsafesocket/main.go` and regenerated `safesock/libsafesocket/libsafesocket.h` so external C/C++ consumers never fail on relative `#include "../../src/cgo_bridge/helpers.h"`.
