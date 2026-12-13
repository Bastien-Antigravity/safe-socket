---
microservice: safe-socket
type: governance
status: active
tags:
- '#service/safe-socket'
- '#ai/ignore'
- '#zone/3-fleet'
- '#type/governance'
- '#state/active'
---
# Governance

This document outlines the Behavior-Driven Development (BDD) specifications for the `safe-socket` library.

- **FEAT-000: Connection Lifecycle**: Defines the state transitions of a connection from its creation and initialization to its eventual destruction and cleanup.
- **FEAT-001: Connection Management**: Logic for establishing, maintaining, and managing connections, including connection establishment protocols and lifecycle hooks.
- **FEAT-002: Length-Prefixed Framing**: Implements a framing protocol where each message is prefixed by its length to ensure message isolation and allow for safe buffer pooling.
- **FEAT-003: Adaptive Timeouts**: Manages dynamic deadlines and implements the 2.5x Heartbeat Safety Ratio to ensure connections stay alive or fail fast as needed.
- **FEAT-004: Identity Handshake & mTLS Binding**: Unilateral client-to-server Cap'n Proto `HelloMsg` handshake, cryptographically bound to the peer's verified X.509 CN / SPIFFE URI SAN (`PeerAuthServiceAuthenticated`) whenever mTLS client verification is active, with explicit `GetPeerVerification(conn)` inspection.
- **FEAT-005: Ultra-low Latency IPC**: Shared Memory (SHM) transport with `0600` default permissions, 128-byte cache-line-aligned metadata, exclusive `StatusConnecting` claim (`ErrShmBusy`), monotonic `SessionGen`, and dead-PID zombie reclamation.
- **FEAT-006: Graceful Shutdown**: Ensures `SocketServer.Close()` atomically rejects new registrations, drains active connections up to `ShutdownTimeout`, force-closes stragglers, and background workers (`HeartbeatConnection`, `ReliableConnection`, `UdpListener`) terminate synchronously.
- **FEAT-007: Automatic Recovery**: Defines the fail-fast dial/handshake boundary (`SocketClient.Open`) and delegates exponential backoff and `AppConfig` live-sync reconnection to `microservice-toolbox/conn_manager`.
- **FEAT-008: Memory Isolation**: Establishes resource boundaries and OOM protection by enforcing `MaxPayloadSize`, header-bounded `ReadMessageBounded`, bounded RUDP windows, and capped UDP sessions.
- **FEAT-009: Auto-Hello & WireTap Telemetry**: Governs fail-closed `auto`/`auto-hello` local-vs-remote TLS policy (`MachineDetector` + `ValidateTLSMode`) and lazy lock-free `TelemetryConnection` emission with barrier-synchronized `FlushTelemetry`.

---
[Back to Map of Content](./Ecosystem-Map-MOC.md)
