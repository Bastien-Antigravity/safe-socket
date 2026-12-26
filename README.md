---
microservice: safe-socket
type: repository
status: active
language: go
tags:
- '#service/safe-socket'
- '#domain/networking'
- '#zone/3-fleet'
- '#type/repository'
- '#state/active'
---

# Safe Socket

**Safe Socket** is the Tier-0 framed transport library for the Bastien-Antigravity ecosystem. It provides length-prefixed **TCP**, **TLS / Dual-Mode AutoTLS (`auto-hello`)**, **UDP / Reliable UDP**, and **Shared Memory (SHM)** transports in Go alongside a C ABI v1 shared library (`libsafesocket`) for **Python**, **Rust**, **C++14+**, and **VBA**.

For architecture deep-dives and testing playbooks, see [ARCHITECTURE.md](ARCHITECTURE.md), [TESTING.md](TESTING.md), [AGENTS.md](AGENTS.md), and [quick-overview/Features-Behavior.md](quick-overview/Features-Behavior.md).

## Installation

```bash
go get github.com/Bastien-Antigravity/safe-socket
```

## Usage

### Role-Segregated Creation (Recommended)

Use `safesocket.CreateClient` / `safesocket.CreateClientWithConfig` and `safesocket.CreateServer` / `safesocket.CreateServerWithConfig` (or legacy unified `safesocket.Create` / `safesocket.CreateWithConfig`):

```go
package main

import (
	"fmt"
	"os"
	"time"

	safesocket "github.com/Bastien-Antigravity/safe-socket"
)

func main() {
	client, err := safesocket.CreateClient("tcp-hello:my-service", "127.0.0.1:9000", "", true)
	if err != nil {
		fmt.Fprintf(os.Stderr, "connect failed: %v\n", err)
		os.Exit(1)
	}
	defer func() { _ = client.Close() }()

	if err := client.Send([]byte("Hello Server!")); err != nil {
		fmt.Fprintf(os.Stderr, "send failed: %v\n", err)
		os.Exit(1)
	}

	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	msg, err := client.Receive()
	if err != nil {
		fmt.Fprintf(os.Stderr, "receive failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Received: %s\n", string(msg))

	// Switch to infinite wait at runtime (0 disables activity-refreshed idle deadlines)
	_ = client.SetIdleTimeout(0)
}
```

### Advanced Configuration (`SocketConfig` Pure Injection)

All TLS paths, policies, deployment overrides (`IsDocker`), and optional loggers (`Logger`) flow explicitly via `safesocket.SocketConfig` (zero hidden `BASTIEN_TLS_*` or `/etc/bastien/tls` environment side-channels):

```go
isDocker := false
config := safesocket.SocketConfig{
	PublicIP:        "127.0.0.1",
	Deadline:        5 * time.Minute,
	ShutdownTimeout: 5 * time.Second,
	TLSMode:         "auto",
	CAFile:          caPath,
	CertFile:        certPath,
	KeyFile:         keyPath,
	IsDocker:        &isDocker,
	Logger:          myEcosystemLogger, // Drop-in: flexible-logger, universal-logger, toolbox, distconf
}

// Set DisableTimeout: true (or Deadline: -1) for infinite wait.
// Leave Deadline: 0 for transport- and mode-aware hybrid defaults.
server, err := safesocket.CreateServerWithConfig("auto-hello:my-server", "127.0.0.1:9000", config, true)
if err != nil {
	return err
}
defer func() { _ = server.Close() }()
```

### Supported Profiles

| Profile | Transport | Protocol | Address Format | Behavior |
| :--- | :--- | :--- | :--- | :--- |
| `"auto-hello"`, `"auto"` | **AutoTLS / TCP / TLS** | Hello | `IP:Port` | **Dual-Mode Auto-Encryption**: Server binds `AutoTLSListener` (1-byte `0x16` peek: direct `*net.TCPConn` `writev(2)` for local plaintext + mTLS for remote peers on one port). Client dials TCP locally and TLS remotely via `MachineDetector`. |
| `"tcp"` | Framed TCP | None | `IP:Port` | Length-prefixed TCP stream (4-byte Big-Endian header + payload). |
| `"tcp-hello"` | Framed TCP | Hello | `IP:Port` | Framed TCP + Cap'n Proto `HelloMsg` handshake. |
| `"tls"` | Framed TLS | None | `IP:Port` | Length-prefixed TLS stream. |
| `"tls-hello"` | Framed TLS | Hello | `IP:Port` | Framed TLS + Cap'n Proto `HelloMsg` handshake with optional mTLS CN/SPIFFE binding. |
| `"udp"` | UDP | None | `IP:Port` | Raw UDP datagrams (up to 64 KB, demultiplexed per remote peer; set `SocketConfig.Reliable: true` for ordered RUDP). |
| `"udp-hello"` | UDP | Hello | `IP:Port` | **Stateless Envelope**: Wraps every datagram with unauthenticated claimed `SenderID` + payload. |
| `"shm"` | SHM | None | File Path | Framed `0600` memory-mapped 2x32 MB SPSC ring buffer IPC. |
| `"shm-hello"` | SHM | Hello | File Path | SHM + Cap'n Proto `HelloMsg` handshake (`shm-hello:<identity>`). |

### Fail-Closed `auto-hello` TLS Policy

| `TLSMode` | Same-Machine / Local Peer | Remote Peer |
| :--- | :--- | :--- |
| `"auto"` (default) | Plaintext permitted (`tcp-hello`), or mTLS if presented | TLS mandatory (fails closed with `ErrTLSCredentialsRequired` if unprovisioned) |
| `"remote_only"` / `"local_plaintext"` | Plaintext permitted | TLS mandatory (server fails fast at listen if certs missing) |
| `"strict"` / `"required"` | TLS mandatory | TLS mandatory |
| `"disabled"` | Plaintext permitted | Plaintext permitted |

Unknown `TLSMode` values fail fast with `ErrInvalidTLSMode`. When mTLS client verification is active, `HelloMsg.FromName` is cryptographically bound to the verified leaf X.509 CN / SPIFFE URI SAN; inspect trust level via `safesocket.GetPeerVerification(conn)` or enforce it with `SocketConfig.RequireVerifiedIdentity: true`.

### Dynamic Service Discovery Address Advertising

```go
config := safesocket.SocketConfig{
	ServiceAddress: "127.0.0.2:1026",
}
client, err := safesocket.CreateClientWithConfig("auto-hello:notif-server", "127.0.0.2:3306", config, true)
```

### Unified Hybrid Timeouts & Dynamic TCP KeepAlive

When `SocketConfig.Deadline == 0` and `DisableTimeout == false`, `models.ResolveRuntimeConfig` applies:

| Condition | Handshake Timeout | Client Idle Timeout | Client Heartbeat (`Idle / 2.5`) | Server Idle Timeout | OS TCP KeepAlive |
| :--- | :--- | :--- | :--- | :--- | :--- |
| **Local TCP/TLS** | 200ms | 60s | 24s | 10m (passive) | 30s |
| **Docker TCP/TLS (`DOCKER_ENV=true` or `IsDocker`)** | 500ms remote / 200ms local | 30s | 12s | 3m (passive) | 15s |
| **UDP** | 500ms / 200ms | 5s | Disabled | 5s | N/A |
| **Shared Memory (SHM)** | 100ms | Infinite (`DisableTimeout: true`) | Disabled | Infinite (`DisableTimeout: true`) | N/A |

Automatic heartbeats are suppressed below transport thresholds (`300ms` network, `150ms` local, `50ms` SHM), and when `HeartbeatInterval <= 0`, `WrapConnectionWithHeartbeat` skips allocating a `HeartbeatConnection` decorator entirely.

### Drop-In 11-Level Non-Owning Logger

`safesocket.Logger` matches the 11 canonical `flexible-logger` variadic methods (`Debug`, `Stream`, `Info`, `Logon`, `Logout`, `Trade`, `Schedule`, `Report`, `Warning`, `Error`, `Critical`) and intentionally omits `Close()`. Pass any `flexible-logger`, `universal-logger`, `distributed-config`, or `microservice-toolbox/logger` instance directly via `SocketConfig.Logger` or `SetLogger(...)` with zero adapters; steady-state `Read`/`Write` hot paths emit zero logs so logger network sinks can safely run over `safe-socket`.

### Lock-Free Real-Time Telemetry Wrapper (WireTap)

```go
safesocket.SetTelemetryEnabled(true)
safesocket.SetTelemetryHook(func(ev safesocket.TelemetryEvent) {
	// Pure Tier-0 channels: "safesocket:lifecycle", "safesocket:heartbeat", "safesocket:frame"
	// Timestamps are always UTC (time.UTC).
})
safesocket.FlushTelemetry(500 * time.Millisecond)
```

## Polyglot SDK Bindings (`SAFE_SOCKET_ABI_VERSION = 1`)

`libsafesocket` exposes `SafeSocket_Create`, `SafeSocket_CreateExtended`, `SafeSocket_CreateWithTLS`, `SafeSocket_SetTelemetryEnabled`, zero-copy synchronous `SafeSocket_Send` / 3-state `SafeSocket_SendEx` (`OK=0`, `NOT_SENT=1`, `DELIVERY_UNKNOWN=2`), header-bounded `SafeSocket_Receive`, and exact-size `SafeSocket_ReceiveAlloc` / `SafeSocket_FreeBuffer`.

### Python SDK ([safesock/python](safesock/python))

```python
import safesocket

with safesocket.create(profile_name="tcp-hello", address="127.0.0.1:9000", auto_connect=True) as client:
    client.send(b"Hello from Python!")
    response = client.receive()  # default max_length=0 uses SafeSocket_ReceiveAlloc (up to 64MB)
```

### Rust SDK ([safesock/rust](safesock/rust))

```rust
use safesocket::SafeSocket;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let client = SafeSocket::new("tcp-hello", "127.0.0.1:9000", None, "client", true, "libsafesocket.so")?;
    client.send(b"Hello from Rust")?;
    let response = client.receive_alloc()?;
    println!("Received {} bytes", response.len());
    Ok(())
}
```

### C++ SDK ([safesock/cpp](safesock/cpp))

```cpp
#include "SafeSocket.hpp"

int main() {
    auto client = safesock::create("tcp-hello", "127.0.0.1:9000", "", "client", true);
    client->send({'H', 'e', 'l', 'l', 'o'});
    auto response = client->receive(); // default max_length=0 uses SafeSocket_ReceiveAlloc
}
```

### Rebuilding & Verifying the CGO Bridge

```bash
make build-lib
make verify-abi
make verify-standalone
```
