# AGENTS.md: safe-socket

## Service Mission & Architecture Role
`safe-socket` is the Tier-0 high-reliability framed transport library for the Bastien-Antigravity fleet. It solves half-open sockets, message fragmentation, and local-vs-remote transport selection via 4-byte length-prefixed packet framing, activity-refreshed hybrid deadlines, and unilateral 0-length heartbeat frames at the `2.5x` safety ratio (`IdleTimeout / 2.5`). Exponential-backoff reconnection is orchestrated by `microservice-toolbox/go/pkg/conn_manager` above `SocketClient.Open()`.

- **Ecosystem Role**: Tier-0 transport layer (Framed TCP, TLS, Dual-Mode AutoTLS, UDP/RUDP, Shared Memory) with zero internal Bastien library dependencies.
- **Consumers**: `log-server`, `notif-server`, `config-server`, `universal-logger`, `flexible-logger`, `distributed-config`, `microservice-toolbox`.
- **Interfaces**: Role-segregated `ClientSocket` (`CreateClient` / `CreateClientWithConfig`) and `ServerSocket` (`CreateServer` / `CreateServerWithConfig`), plus unified `Socket` (`Create` / `CreateWithConfig`) for backward compatibility.
- **Protocol & Runtime Contracts**:
  - **Framing & Hot Path**: Big-Endian 4-byte length prefix (`MaxPayloadSize = 64MB`), inline `smallWriteBuf [512]byte` (`0 B/op`, `0 allocs/op` for `<=508B`), `writev(2)` scatter-gather on `*net.TCPConn` (preserved on local plaintext `AutoTLSListener` accepts via single-reader `NewFramedTCPSocketWithReader`), serialized `readMu`/`writeMu`, lossless `Peek(4)`, fail-closed incomplete body closure, and 3-state write outcomes (`OK` / `NOT_SENT` / `DELIVERY_UNKNOWN`).
  - **Heartbeats & Dynamic KeepAlive**: Client-driven unilateral 0-length frames every `IdleTimeout / 2.5`; `WrapConnectionWithHeartbeat` skips allocating `HeartbeatConnection` when `interval <= 0` (servers, SHM, UDP, `DisableTimeout`), and skips redundant `writeMu` when inner transports implement `ImplementsSerializedFrameWrite() bool`. TCP KeepAlive is `30s` local and `15s` in Docker (`DOCKER_ENV=true` or `SocketConfig.IsDocker`).
  - **Pure `SocketConfig` Dynamism (No Hidden Env Side-Channels)**: TLS paths (`CertFile`, `KeyFile`, `CAFile`, `TLSMode`, `VerifyClient`, `RequireVerifiedIdentity`), `Logger`, and optional `IsDocker` are injected strictly via `SocketConfig` / `SafeSocket_CreateWithTLS`. Never read `BASTIEN_TLS_*`, `STRICT_LOGGER`, `CONTAINER`, or `/etc/bastien/tls` inside `safe-socket` (enforced by `./fleet.sh audit` `SAFE_SOCKET_ENV_LEAK`).
  - **11-Level Drop-In Non-Owning `Logger`**: `safesocket.Logger` defines the 11 canonical `flexible-logger` variadic Printf-style methods (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) and intentionally omits `Close()`. Cold-path lifecycle/security checkpoints only; zero logs on steady-state `Read`/`Write`.
  - **Reliability & SHM**: `ReliableConnection` enforces bounded sliding-window ordering (`rudpMaxWindow = 256`, `15` retries x `150ms`) and terminal `ErrDeliveryFailed`; SHM defaults to `0600` permissions, exclusive atomic `StatusConnecting` claim (`ErrShmBusy`), monotonic `SessionGen`, and atomic zero-syscall `idleTimeoutNs == 0` fast path.
  - **C ABI v1 (`SAFE_SOCKET_ABI_VERSION 1`)**: `cmd/libsafesocket` validates pointers/lengths/timeouts, uses strictly positive `atomic.Uint32` handles, zero-copy synchronous `SafeSocket_Send`/`SafeSocket_SendEx`, header-bounded `SafeSocket_Receive`, exact-size `SafeSocket_ReceiveAlloc`/`SafeSocket_FreeBuffer`, `SafeSocket_CreateWithTLS`, and `SafeSocket_SetTelemetryEnabled`.

## Key Build & Test Commands
```bash
# Standalone build + race-checked Go tests (GOWORK=off)
make verify-standalone

# Rebuild libsafesocket C ABI v1 & verify header + C++/Rust targets
make build-lib
make verify-abi

# Polyglot tests & interoperability matrix
pytest -v safesock/python/tests/scenario_test.py
LIBSAFESOCKET_PATH="$PWD/safesock/libsafesocket/libsafesocket.dylib" cargo test --manifest-path safesock/rust/Cargo.toml --locked
python3 tests/polyglot/matrix_test.py
```

## AI Development & Integration Guidelines
1. **Never Alter Wire Protocol Without Fleet-Wide Coordination**: The 4-byte prefix and heartbeat framing are shared by Go (`safe-socket`) and Rust (`log-server`), while `safesock/{python,rust,cpp,vba}` consume Go's `libsafesocket` C ABI v1.
2. **Goroutine Leak Prevention**: All background workers (`HeartbeatConnection`, `ReliableConnection`, `UdpListener`) must terminate synchronously on `Close()`.
3. **Header Ritual & Dividers**: All non-test source files start with the Triple-Block header (`ESSENTIAL PROCESS`, `DATA FLOW`, `KEY PARAMETERS`) and separate sections with 77-dash (Go/C++) or 95-dash (Python/Rust) dividers.
4. **TCP Probe Resilience**: In `SocketServer.Accept()`, 0-byte TCP health checks (`io.EOF` / `io.ErrUnexpectedEOF` during handshake) log at `DEBUG`, close cleanly, and continue the accept loop. Active protocol violations log at `WARNING` and return an error immediately.
5. **Drop-In `EnsureSafeLogger` Standard**: Constructors (`NewSocketServer`, `NewSocketClient`) and `SetLogger` wrap injected loggers with `interfaces.EnsureSafeLogger(l)` (returning a zero-alloc singleton `NoOpLogger` when nil) and must never call `Close()` on the logger or emit logs inside hot-path `Read`/`Write` loops.
6. **Lock-Free Atomic Telemetry (`src/facade/telemetry_wrapper.go`)**:
   - Strictly lock-free (`atomic.Bool` + `atomic.Pointer`), zero wrapper allocation when disabled, lazy background worker, barrier `FlushTelemetry`, 100% UTC timestamps (`time.Now().UTC()`), and pure Tier-0 channels (`safesocket:lifecycle`, `safesocket:heartbeat`, `safesocket:frame`) with zero application-payload inspection.
