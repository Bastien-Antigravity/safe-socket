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
# General Miscellaneous Information

This document contains miscellaneous information about the `safe-socket` project, including installation, supported profiles, polyglot SDKs, and default behaviors.

## Installation

```bash
go get github.com/Bastien-Antigravity/safe-socket
```

## Supported Profiles

| Profile | Transport | Protocol | Address Format | Description |
| :--- | :--- | :--- | :--- | :--- |
| `"tcp"` | Framed TCP | None | `IP:Port` | 4-byte length-prefixed TCP stream (no Hello handshake). |
| `"tcp-hello"` | Framed TCP | Hello | `IP:Port` | Framed TCP + Cap'n Proto `HelloMsg` handshake. |
| `"udp"` | UDP | None | `IP:Port` | Connectionless UDP datagrams (up to 64 KB; optional RUDP via `SocketConfig.Reliable`). |
| `"udp-hello"` | UDP | Hello | `IP:Port` | Stateless `PacketEnvelope` (unauthenticated claimed `SenderID` + payload). |
| `"shm"` | SHM | None | File Path | 4-byte length-prefixed memory-mapped ring buffer (`0600` default permissions, no Hello handshake). |
| `"shm-hello"` | SHM | Hello | File Path | Framed SHM ring buffer + Cap'n Proto `HelloMsg` handshake. |
| `"tls"` | Framed TLS | None | `IP:Port` | 4-byte length-prefixed TLS stream (no Hello handshake). |
| `"tls-hello"` | Framed TLS | Hello | `IP:Port` | Framed TLS + Cap'n Proto `HelloMsg` handshake (with mTLS CN/SPIFFE binding when client cert is verified). |
| `"auto"` | Auto (TCP / TLS) | Hello | `IP:Port` | Alias for `"auto-hello"`: local `tcp-hello` vs. remote mTLS `tls-hello` (`AutoTLSListener` on server). |
| `"auto-hello"` | Auto (TCP / TLS) | Hello | `IP:Port` | Dual-mode `AutoTLSListener` on server; local plaintext / remote mandatory TLS on client via `MachineDetector`. |

## Pure `SocketConfig` TLS, Logger & Runtime Configuration

`safe-socket` is a pure Tier-0 library: it reads **zero** `BASTIEN_TLS_*`, `STRICT_LOGGER`, or `CONTAINER` environment variables and uses **zero** hardcoded `/etc/bastien/tls` fallbacks (enforced mechanically by `SAFE_SOCKET_ENV_LEAK` in `./fleet.sh audit`). Callers (such as `microservice-toolbox/conn_manager`) inject all paths and policies explicitly via `models.SocketConfig` (or `SafeSocket_CreateWithTLS` across the C ABI):

- **`TLSMode`**: Policy governing plaintext vs. TLS (`"auto"`, `"remote_only"`, `"local_plaintext"` normalized to `"remote_only"`, `"strict"`, `"required"`, `"disabled"`; empty defaults to `"auto"`; unknown values fail fast with `ErrInvalidTLSMode`).
- **`CertFile`**: Path to the PEM certificate (`.crt`, `.pem`).
- **`KeyFile`**: Path to the PEM private key (`.key`).
- **`CAFile`**: Path to the CA bundle used to verify peers (enables mTLS `RequireAndVerifyClientCert` on servers unless `VerifyClient` is explicitly `false`).
- **`VerifyClient`**: Optional `*bool` controlling mTLS client certificate enforcement (setting `true` without `CAFile` fails fast).
- **`RequireVerifiedIdentity`**: When `true`, rejects connections that do not achieve `PeerAuthServiceAuthenticated` (fails fast on non-TLS transports, `TLSMode: "disabled"`, or raw `tls` / `ProtocolNone`).
- **`ServerName`**: Expected hostname for client SNI / certificate validation.
- **`InsecureSkipVerify`**: If `true`, skips server certificate chain and hostname validation (testing only).
- **`Logger`**: Optional 11-level non-owning `safesocket.Logger` (defaults to zero-alloc `NoOpLogger` singleton when `nil`).
- **`IsDocker`**: Optional `*bool` overriding Docker environment detection (falls back strictly to `DOCKER_ENV == "true"` when `nil`).

## Polyglot SDK (CGO Bridge)

The core Go engine is exposed via a validated CGO C ABI (`libsafesocket`, `SAFE_SOCKET_ABI_VERSION = 1`), providing native wrappers in:

- **[Python](../safesock/python)**: `ctypes` wrapper (`import safesocket` / `from safesocket import safesocket`, default `receive(max_length=0)` via `SafeSocket_ReceiveAlloc`).
- **[Rust](../safesock/rust)**: RAII `libloading 0.9` wrapper with cached symbol pointers and `receive_alloc()`.
- **[C++](../safesock/cpp)**: Header-only C++14+ RAII wrapper (`detail::SocketHandleBase` + `detail::BufferGuard`).
- **[VBA](../safesock/vba)**: 64-bit `PtrSafe` module for MS Office.

## Unified Hybrid Timeout & KeepAlive Matrix (`ResolveHybridTimeouts` / `ResolveRuntimeConfig`)

`Create`, `CreateClient`, `CreateServer`, and `CreateHybrid` share the canonical `ResolveHybridTimeouts` / `ResolveRuntimeConfig` policy unless overridden via explicit `SocketConfig`:

| Condition / Role | Handshake Timeout | Data Deadline (Idle) | Heartbeat Interval | TCP KeepAlive |
| :--- | :--- | :--- | :--- | :--- |
| **Local TCP/TLS (Client)** | 200ms | 60s | 24s (`60s / 2.5`) | 30s |
| **Local TCP/TLS (Server)** | 200ms | 10m | 0 (Passive) | 30s |
| **Docker TCP/TLS (Client)** | 500ms | 30s | 12s (`30s / 2.5`) | 15s |
| **Docker TCP/TLS (Server)** | 500ms | 3m | 0 (Passive) | 15s |
| **UDP (Client / Server)** | 200ms–500ms | 5s | Disabled | N/A |
| **SHM (Client / Server)** | 100ms | 0 (`DisableTimeout: true`) | Disabled | N/A |

## Project Structure

- `safe_socket.go`: Root public Go facade, error sentinels, `Logger` / `NoOpLogger` / `EnsureSafeLogger`, `GetIdentity`, `GetPeerVerification`, and telemetry exports.
- `ARCHITECTURE.md` & `TESTING.md`: Root architectural deep-dive and testing guide.
- `standalone.yaml`: Symlink to `../docker-deployment/modes/local/config/native.yaml` (registered in `watchdog-agent/src/config/heal.go`, never depended on by Zone-1 unit tests).
- `auto_tls_test.go` & `benchmarks_test.go`: Dual-mode mTLS verification matrix and end-to-end transport/concurrency benchmarks.
- `cmd/libsafesocket/`: CGO C ABI v1 shared library entry point (`libsafesocket`, zero-copy `unsafe.Slice` sends).
- `cmd/test/`: Integration, deadline, probe-resilience, heartbeat-audit, and concurrency stress tests.
- `safesock/`: Foreign-language SDK wrappers (`python/`, `rust/`, `cpp/`, `vba/`) and generated `libsafesocket/` artifacts.
- `src/`: Core Go packages:
    - `cgo_bridge/`: Handle registry (`atomic.Uint32` positive 31-bit handles), input validation, and thread-local C error bridge.
    - `facade/`: `SocketClient`, `SocketServer`, `HeartbeatConnection`, `ReliableConnection`, `HandshakeConnection`, `EnvelopedConnection`, and `TelemetryConnection`.
    - `factory/`: Profile parsing and cold-path validation.
    - `interfaces/`: `Socket`, `ClientSocket`, `ServerSocket`, `TransportConnection`, `BoundedMessageReader`, `Logger` (type alias to `models.Logger`).
    - `models/`: `SocketConfig`, `ResolvedSocketConfig`, `Logger`, `ResolveHybridTimeouts`, `ResolveRuntimeConfig`, `ResolveIsDocker`, `PeerVerification`.
    - `profiles/`: Consolidated `base_profile.go` (`BaseProfile` + zero-cost aliases for TCP, TLS, AutoTLS, UDP, and SHM).
    - `protocols/`: Cap'n Proto `HelloProtocol` handshake and UDP `PacketEnvelope` codec.
    - `schemas/`: Cap'n Proto `messages.capnp` and generated Go bindings.
    - `transports/`: Framed TCP, TLS, `AutoTLSListener`, UDP demuxer, and SHM ring buffer (`shm_ring.go` / `shm_connection.go`).
    - `utils/`: `MachineDetector` (30s-TTL cached `Hostname()`, zero-DNS IP literal fast path) and pure cold-path X.509 / SPIFFE TLS helpers (`tls_resolver.go`).
