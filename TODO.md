---
microservice: safe-socket
type: tasks
status: active
tags:
- '#service/safe-socket'
- '#zone/3-fleet'
- '#type/tasks'
- '#state/active'
---
# TODO: safe-socket

## High Priority (Governance & Hardening)

- [X] **OOM Protection**: Enforce `MaxPayloadSize` (64 MB) pre-allocation check in `FramedTCPSocket` (`ErrFrameTooLarge`) and bounded `ReadMessageBounded`.
- [X] **Synchronous Shutdown**: Deterministic worker exit across `HeartbeatConnection`, `ReliableConnection`, `UdpListener`, and `ShutdownTimeout`-bounded `SocketServer.Close()`.
- [X] **Fail-Fast Client Dial Boundary**: Single-attempt `SocketClient.Open()` with 4-state lifecycle and context dial cancellation; retries delegated to `microservice-toolbox/conn_manager`.
- [X] **Two-Phase Handshake Isolation & Hot-Path Optimization**: `HandshakeTimeout` -> `IdleTimeout` isolation (`ADR-003`), single-reader `AutoTLSListener` direct `*net.TCPConn` `writev(2)` preservation (`ADR-004`), zero-alloc `<=508B` framing, zero-wrap disabled `HeartbeatConnection` + single-lock writes, atomic zero-syscall SHM `idleTimeoutNs == 0`, reusable UDP scratch buffer, and cached `MachineDetector.Hostname()` / IP-literal fast path.
- [X] **Pure `SocketConfig` Dynamism & 11-Level Drop-In Logger**: Removed out-of-scope `BASTIEN_TLS_*` / `STRICT_LOGGER` / `CONTAINER` / `/etc/bastien/tls` side-channels (mechanically guarded by `SAFE_SOCKET_ENV_LEAK`), added dynamic `15s`/`30s` TCP KeepAlive, upgraded `interfaces.Logger` to 11 canonical variadic levels without `Close()`, and added Zone-1 + Zone-2 anti-recursion drop-in logger scenario tests.

## Architecture & Refactoring

- [X] Consolidate `src/profiles/` onto `BaseProfile` with zero-cost compatibility aliases and delete dead `AutoServerProfile`.
- [X] Remove Tier-2/3 `SYNC_CONFIG`/`LOG_BATCH` payload sniffing from Tier-0 `telemetry_wrapper.go` and enforce 100% UTC telemetry timestamps.
- [X] Upgrade CGO C ABI v1 with strictly positive `atomic.Uint32` handles, zero-copy `unsafe.Slice` synchronous `Send`/`SendEx`, Python `__init__.py` + cold-path capability flags + shared handle base + `ReceiveAlloc`, Rust `libloading 0.9` + cached FFI symbol table + `SocketHandle`, and C++ `detail::SocketHandleBase` + `ReceiveAlloc`.
- [ ] `[PLANNED]` Authenticated UDP V2 envelope (HMAC/DTLS) if a future production service requires cryptographically authenticated UDP transport.

## Testing, CI/CD & Documentation

- [X] Add unit test coverage for `src/cgo_bridge`, `src/profiles`, and `src/protocols`; fix `framed_tcp_connection_test.go`, `forever_test.go`, `socket_factory_test.go`, and `matrix_test.py`.
- [X] Add root `ARCHITECTURE.md`, `TESTING.md`, `standalone.yaml` symlink, modernized `release.yml`, and author `FEAT-010`, `FEAT-011`, and `ADR-004`.
