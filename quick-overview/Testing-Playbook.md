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
# Testing Playbook

`safe-socket` is a high-reliability library. To ensure it handles race conditions, network edge cases, and high-frequency communication correctly, follow these testing procedures.

## Running Tests

### Standard Unit Tests
Run all unit tests across the workspace:
```bash
go test -v ./...
```

### Race Detection (Mandatory)
Because the library utilizes background heartbeat goroutines and dynamic deadlines, **Race Detection** must be enabled for all validation to catch concurrency issues:
```bash
go test -race -v ./...
```

### Polyglot Interoperability Matrix
To ensure that all SDKs (Python, Rust, C++) are in sync with the Go core, we use an automated matrix test. This starts a Go server and validates communication with clients in multiple languages:
```bash
python3 tests/polyglot/matrix_test.py
```
*Note: Ensure `cargo` (Rust) and `g++` (C++) are installed to include them in the matrix validation.*

### Standalone CI Portability & C ABI Verification
```bash
# Verify standalone build and tests without workspace go.work overrides
make verify-standalone

# Rebuild libsafesocket and verify C ABI v1 header + C++/Rust compilation
make verify-abi
```

### Coverage Reports
To generate and view a coverage report:
```bash
go test -coverprofile=coverage.out ./...
go tool cover -html=coverage.out
```

## Critical Safety Scenarios

We have implemented specialized tests covering concurrency, framing integrity, security boundaries, and crash recovery:

### 1. Inactivity Death, Lifecycle Races & Graceful Shutdown
Verifies idle deadline expiry, atomic `SocketClient.Open()`/`Close()` transitions (including dial cancellation), `SocketServer.ShutdownTimeout`, and synchronous worker teardown.
- **Key Tests**: `TestServerConfigDeadline`, `TestClientDynamicDeadline`, `TestIdleTimeoutRefresh` (`cmd/test/deadline_test.go`), `TestSynchronousShutdown`, `TestShutdownWithUncooperativeClient` (`src/facade/shutdown_test.go`), and `TestSocketClient_*` / `TestSocketServer_*` / `TestHeartbeatConnection_DeterministicShutdown` / `TestTelemetryFlushBarrier_DeterministicCompletion` (`src/facade/lifecycle_race_test.go`).

### 2. Adaptive Heartbeat Thresholds
Verifies that heartbeats honor the `2.5x` safety ratio and are disabled below transport thresholds (`300ms` Network, `150ms` Local, `50ms` SHM).
- **Key Tests**: `TestHeartbeatAudit` (`cmd/test/heartbeat_audit_test.go`) and `TestDynamicHeartbeatRestart` (`src/facade/heartbeat_restart_test.go`).

### 3. Framed TCP Serialization, Partial Frames & Slow-Loris Isolation
Verifies serialized concurrent `Read`/`ReadMessage`, lossless partial-header timeout recovery, fail-closed closure on truncated headers/bodies, header-bounded `ReadMessageBounded`, and Slow-Loris handshake rejection.
- **Key Tests**: `TestFramedTCP_*` (`src/transports/framed_tcp_connection_test.go`), `TestOOMProtection*` (`src/transports/oom_test.go`), `TestTCPProbeResilience`, `TestTCPInvalidProtocolFailsStrictly`, `TestHandshakeSlowLorisTimeout` (`cmd/test/probe_resilience_test.go`), and `TestRoleSegregatedClientAndServer` (`src/factory/socket_factory_test.go`).

### 4. Dual-Mode `auto-hello` TLS, mTLS Identity Binding, Direct `writev` & Pure `SocketConfig`
Verifies local plaintext + remote mTLS multiplexing on one port, direct `*net.TCPConn` preservation on the local plaintext path (`TestAutoTLSListener_LocalPlaintextPreservesDirectTCPConnForWritev`), rejection of unprovisioned remote plaintext (`ErrTLSCredentialsRequired`), unknown `TLSMode` (`ErrInvalidTLSMode`), `local_plaintext` normalization, `SocketConfig.IsDocker` override, expired/not-yet-valid certs, wrong `ServerName`, empty-CN/SAN cert bypass prevention, `GetPeerVerification`, `RequireVerifiedIdentity` rejection on raw `tls`, and `*tls.Conn` socket option unwrapping.
- **Key Tests**: `auto_tls_test.go`, `src/factory/socket_factory_test.go` (`TestFactory_PureConfigTLSModeAndIsDockerOverride`), `TestTLS_Hello` (`cmd/test/factory_test.go`), and `TestFramedTCP_TLSUnwrapAndCloseOnPartialWrite` (`src/transports/framed_tcp_connection_test.go`).

### 5. Reliable UDP Ordering, UDP Session Reaping, SHM Exclusive Ownership & Core Unit Coverage
Verifies sliding-window RUDP ordering, duplicate suppression, terminal `ErrDeliveryFailed`, UDP overflow counters & idle session reaping, SHM `0600` permissions, exclusive atomic client claim (`ErrShmBusy`), monotonic `SessionGen`, dead-PID zombie reclamation, plus dedicated package unit suites for `cgo_bridge`, `profiles`, `protocols`, and 11-level `interfaces.Logger`.
- **Key Tests**: `src/facade/reliable_connection_test.go`, `src/transports/shm_ownership_test.go`, `src/transports/shm_phase3_test.go`, `src/cgo_bridge/bridge_test.go`, `src/profiles/profile_test.go`, `src/protocols/hello_protocol_test.go`, `src/interfaces/logger_test.go`, and `TestSHM_FullExchange` / `TestSHM_HelloIdentityAndReconnect` (`cmd/test/factory_test.go`).

### 6. Infinite Wait (Forever), Zombie Detection & Benchmarks (`-benchmem`)
Confirms `SetIdleTimeout(0)` / `DisableTimeout: true` clears deadlines (with zero-syscall SHM `idleTimeoutNs == 0` fast path), silent peers time out cleanly, and hot-path throughput/allocations stay regression-tested (`0 B/op`, `0 allocs/op` on `BenchmarkFramedTCP_SmallFrameZeroAlloc`).
- **Key Tests & Benchmarks**: `TestForeverTimeoutParity` (`src/transports/forever_test.go`), `TestZombieDetection` (`src/transports/zombie_test.go`), `src/transports/benchmark_test.go` (`BenchmarkFramedTCP_SmallFrameZeroAlloc`, `BenchmarkSHM_InfiniteWaitThroughput`, `BenchmarkAutoTLS_LocalPlaintextLargeFrame`), and `benchmarks_test.go` (`BenchmarkMatrix_TCP`, `BenchmarkMatrix_MTLS`, `BenchmarkMatrix_SHM`, `BenchmarkMatrix_RUDP`, `BenchmarkMatrix_TCP_Concurrency`).
```bash
go test -run=^$ -bench=. -benchmem . ./src/transports
```

### 7. Zone-2 Drop-In Logger & Ecosystem Scenarios (`sandbox-testing`)
Verifies compile-time and runtime drop-in compatibility of `flexible-logger`, `universal-logger`, `microservice-toolbox/logger`, and `distributed-config/utils.Logger` into `safesocket.SocketConfig.Logger`, non-owning close isolation, and anti-recursion when `flexible-logger` ships packed Cap'n Proto `LoggerMsg` frames over a `safe-socket` network sink.
- **Key Tests**: `sandbox-testing/02-Scenarios/go/safe_socket_logger_dropin_test.go` (`TestSafeSocketLoggerDropIn_MultiLoggerAndLifecycleIsolation`, `TestSafeSocketLoggerDropIn_NetworkSinkOverSafeSocketAntiRecursion`) and `sandbox-testing/02-Scenarios/go/safe_socket_identity_test.go`.

## Integration & Stress Suites (`cmd/test/`)

The `cmd/test/` directory contains integration and load tests:
- **`deadline_test.go`**: Server/client idle deadlines and dynamic refreshes.
- **`factory_test.go`**: End-to-end TCP, TCP-Hello, TLS-Hello, UDP, UDP-Hello, Reliable UDP, and SHM exchanges.
- **`heartbeat_audit_test.go`**: `2.5x` safety ratio verification across TCP, UDP, and SHM.
- **`identity_test.go`**: `GetIdentity` wrapper traversal tests.
- **`probe_resilience_test.go`**: 0-byte TCP health probes, invalid protocol traffic, and Slow-Loris timeouts.
- **`scenario_test.go`**: Custom handshake, deadline, and heartbeat combinations.
- **`stress_test.go`**: 100-client concurrency and 200-cycle rapid reconnect stress tests.
