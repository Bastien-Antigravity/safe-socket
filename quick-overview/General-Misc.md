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

## TLS Configuration

When using `tls`, `tls-hello`, `auto`, or `auto-hello` profiles, configure TLS via `models.SocketConfig` (or allow cold-path auto-discovery via `BASTIEN_TLS_CA`, `BASTIEN_TLS_CERT`, `BASTIEN_TLS_KEY`, `BASTIEN_TLS_DIR`, or `/etc/bastien/tls`):

- **`TLSMode`**: Policy governing plaintext vs. TLS (`"auto"`, `"remote_only"`, `"strict"`, `"required"`, `"disabled"`; empty defaults to `BASTIEN_TLS_MODE` or `"auto"`; unknown values fail fast with `ErrInvalidTLSMode`).
- **`CertFile`**: Path to the PEM certificate (`.crt`, `.pem`).
- **`KeyFile`**: Path to the PEM private key (`.key`).
- **`CAFile`**: Path to the CA bundle used to verify peers (enables mTLS `RequireAndVerifyClientCert` on servers unless `VerifyClient` is explicitly `false`).
- **`VerifyClient`**: Optional `*bool` controlling mTLS client certificate enforcement (setting `true` without `CAFile` fails fast).
- **`RequireVerifiedIdentity`**: When `true`, rejects connections that do not achieve `PeerAuthServiceAuthenticated` (fails fast on non-TLS transports or `TLSMode: "disabled"`).
- **`ServerName`**: Expected hostname for client SNI / certificate validation.
- **`InsecureSkipVerify`**: If `true`, skips server certificate chain and hostname validation (testing only).

## Polyglot SDK (CGO Bridge)

The core Go engine is exposed via a validated CGO C ABI (`libsafesocket`, `SAFE_SOCKET_ABI_VERSION = 1`), providing native wrappers in:

- **[Python](../safesock/python)**: `ctypes` wrapper.
- **[Rust](../safesock/rust)**: RAII `libloading` wrapper.
- **[C++](../safesock/cpp)**: Header-only C++14+ RAII wrapper.
- **[VBA](../safesock/vba)**: 64-bit `PtrSafe` module for MS Office.

## Unified Hybrid Timeout Matrix (`ResolveHybridTimeouts` / `ResolveRuntimeConfig`)

`Create`, `CreateClient`, `CreateServer`, and `CreateHybrid` share the canonical `ResolveHybridTimeouts` / `ResolveRuntimeConfig` policy unless overridden via explicit `SocketConfig`:

| Condition / Role | Handshake Timeout | Data Deadline (Idle) | Heartbeat Interval |
| :--- | :--- | :--- | :--- |
| **Local TCP/TLS (Client)** | 200ms | 60s | 24s (`60s / 2.5`) |
| **Local TCP/TLS (Server)** | 200ms | 10m | 0 (Passive) |
| **Docker TCP/TLS (Client)** | 500ms | 30s | 12s (`30s / 2.5`) |
| **Docker TCP/TLS (Server)** | 500ms | 3m | 0 (Passive) |
| **UDP (Client / Server)** | 200ms–500ms | 5s | Disabled |
| **SHM (Client / Server)** | 100ms | 0 (`DisableTimeout: true`) | Disabled |

## Project Structure

- `safe_socket.go`: Root public Go facade, error sentinels, `GetIdentity`, `GetPeerVerification`, and telemetry exports.
- `auto_tls_test.go` & `benchmarks_test.go`: Dual-mode mTLS verification matrix and end-to-end transport/concurrency benchmarks.
- `cmd/libsafesocket/`: CGO C ABI v1 shared library entry point (`libsafesocket`).
- `cmd/test/`: Integration, deadline, probe-resilience, heartbeat-audit, and concurrency stress tests.
- `safesock/`: Foreign-language SDK wrappers (`python/`, `rust/`, `cpp/`, `vba/`) and generated `libsafesocket/` artifacts.
- `src/`: Core Go packages:
    - `cgo_bridge/`: Handle registry, input validation, and thread-local C error bridge.
    - `facade/`: `SocketClient`, `SocketServer`, `HeartbeatConnection`, `ReliableConnection`, `HandshakeConnection`, `EnvelopedConnection`, and `TelemetryConnection`.
    - `factory/`: Profile parsing and cold-path validation.
    - `interfaces/`: `Socket`, `ClientSocket`, `ServerSocket`, `TransportConnection`, `BoundedMessageReader`, `Logger`.
    - `models/`: `SocketConfig`, `ResolvedSocketConfig`, `ResolveHybridTimeouts`, `ResolveRuntimeConfig`, `PeerVerification`.
    - `profiles/`: Concrete profile definitions for TCP, TLS, AutoTLS, UDP, and SHM.
    - `protocols/`: Cap'n Proto `HelloProtocol` handshake and UDP `PacketEnvelope` codec.
    - `schemas/`: Cap'n Proto `messages.capnp` and generated Go bindings.
    - `transports/`: Framed TCP, TLS, `AutoTLSListener`, UDP demuxer, and SHM ring buffer (`shm_ring.go` / `shm_connection.go`).
    - `utils/`: `MachineDetector` and cold-path X.509 / SPIFFE TLS helpers (`tls_resolver.go`).
