---
microservice: safe-socket
type: testing
status: active
language: go
tags:
- '#service/safe-socket'
- '#domain/networking'
- '#zone/3-fleet'
- '#type/testing'
- '#state/active'
---

# Testing Guide: safe-socket

`safe-socket` enforces the ecosystem **2-Zone Test Boundary**:
- **Zone 1 (Standalone Unit, Integration & Polyglot ABI Tests inside `safe-socket/`)**: 100% self-contained in single-repository GitHub Actions checkouts (`GOWORK=off`, zero sibling repo assumptions, all temp files under `t.TempDir()`).
- **Zone 2 (Cross-Repository Integration Scenarios in `sandbox-testing/02-Scenarios/go/`)**: Validates `safe-socket` integrated with `microservice-toolbox/conn_manager`, `wiretap`, `flexible-logger`, `universal-logger`, and `distributed-config`.

---

## 1. Zone-1 Go Core Verification (Standalone & Race Detector)

```bash
# Standalone build + race-checked unit & integration suite (matches CI)
make verify-standalone

# Or explicitly:
GOWORK=off go vet ./...
GOWORK=off go test -race -count=1 ./...
```

### Package Coverage Map
- Root (`auto_tls_test.go`, `benchmarks_test.go`): Dual-mode `auto-hello` plaintext + mTLS multiplexing, X.509 CN/SPIFFE binding, expired/empty-SAN rejection, `AutoTLSListener` direct `*net.TCPConn` `writev(2)` preservation, and end-to-end throughput/latency matrix benchmarks.
- `src/models/`: `ResolveHybridTimeouts`, `ResolveRuntimeConfig`, `ResolveIsDocker`, dynamic KeepAlive (`15s` Docker / `30s` local).
- `src/interfaces/`: 11-level variadic `Logger`, zero-alloc `EnsureSafeLogger(nil)` singleton, non-owning logger lifecycle isolation.
- `src/profiles/` & `src/protocols/`: Consolidated `BaseProfile` aliases, `HelloProtocol` handshake + cached `MachineDetector.Hostname()`, UDP `PacketEnvelope` zero-alloc `DecapsulateSender`.
- `src/factory/`: Pure `SocketConfig` env isolation, `local_plaintext` normalization, `IsDocker` override, `RequireVerifiedIdentity` cold-path guards, role-segregated `ClientSocket`/`ServerSocket`.
- `src/facade/`: `SocketClient` 4-state Open/Close + dial cancellation, `SocketServer` `ShutdownTimeout` draining, `HeartbeatConnection` synchronous teardown & dynamic restart, `ReliableConnection` sliding-window ordering & `ErrDeliveryFailed`, `TelemetryConnection` UTC & barrier `FlushTelemetry`.
- `src/transports/`: `FramedTCPSocket` serialization, lossless `Peek(4)` recovery, fail-closed partial bodies, 3-state `NOT_SENT`/`DELIVERY_UNKNOWN` write errors, `ReadMessageBounded`, OOM `ErrFrameTooLarge`, SHM `0600` exclusive `SessionGen` ownership & zombie PID reclamation, UDP demuxing & reaping, forever-mode parity.
- `src/cgo_bridge/`: Strictly positive handle wrap safety, `CreateWithTLS`, `SendEx` 3-state classification, bounded `Receive` & `ReceiveAlloc` (`>64KB`), `NaN`/`Inf` timeout rejection.
- `cmd/test/`: End-to-end TCP/TLS/UDP/RUDP/SHM factory exchanges, deadlines, heartbeat audit, 0-byte probe resilience, Slow-Loris isolation, and 100-client concurrency stress tests.

---

## 2. Benchmarks (`-benchmem`)

```bash
# Microbenchmarks: small-frame 0 B/op 0 allocs/op, large-frame writev, AutoTLS plaintext, SHM infinite-wait
go test -run=^$ -bench=. -benchmem ./src/transports

# End-to-end TCP / mTLS / SHM / RUDP / concurrency matrix with p50/p95/p99 latency metrics
go test -run=^$ -bench=BenchmarkMatrix_ -benchmem .
```

---

## 3. Polyglot C ABI v1 & Interoperability Matrix

```bash
# Rebuild libsafesocket and verify header symbols + C++ & Rust compilation
make verify-abi

# Python SDK unit & ReceiveAlloc (>64KB) tests
pytest -v safesock/python/tests/scenario_test.py

# Rust SDK unit, cached-symbol & receive_alloc (>64KB) tests
LIBSAFESOCKET_PATH="$PWD/safesock/libsafesocket/libsafesocket.dylib" \
  cargo test --manifest-path safesock/rust/Cargo.toml --locked

# Full Go Server <-> Python / Rust / C++ Client interoperability matrix
python3 tests/polyglot/matrix_test.py
```

---

## 4. Zone-2 Cross-Repository Scenarios & Fleet Audit

From the workspace root:

```bash
# Drop-in logger replacement (flexible-logger, universal-logger, toolbox, distconf + anti-recursion)
# and RC hardening / auto-hello cross-repo scenarios:
(cd sandbox-testing/02-Scenarios/go && go test -race -count=1 -v -run 'TestSafeSocket|TestAutoHello')

# Unified 6-gate mechanical audit (compliance, dead-code, debloat, architecture, toolbox, secrets + tests)
./fleet.sh audit --repo safe-socket --full-debloat --unreachable --with-tests
```
