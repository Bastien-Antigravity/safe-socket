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

## 🚨 High Priority (Governance Gaps)

- [X] **OOM Protection**: Implement `MaxPayloadSize` check in `ReadMessage` to prevent memory exhaustion from oversized frames (FEAT-004).
- [X] **Synchronous Shutdown**: Implement a wait-state in `Close()` to ensure all background goroutines and buffers are flushed before returning (FEAT-003).
- [X] **Fail-Fast Client Dial Boundary**: Removed autonomous backoff loop from `SocketClient.Open`; resilience and `AppConfig` live-sync delegated to `microservice-toolbox/conn_manager` (FEAT-007).
- [X] **Two-Phase Handshake Isolation & Hot-Path Optimization**: Isolated pre-handshake `HandshakeTimeout` from runtime `IdleTimeout` in `SocketServer.Accept()`, added zero-alloc stack framing + `writev` scatter-gather I/O + reproducible `-benchmem` benchmarks (ADR-003).
- [X] **Heartbeat Audit**: Audit internal protocol timings to ensure strict compliance with the **2.5x Heartbeat Safety Ratio** (Ref: 08-Networking-Protocols).

## 🏗️ Architecture & Refactoring

- [X] Refactor heartbeat logic to be profile-independent (Implemented via Facade Wrapper).
- [X] Implement `TransportConnection` interface for all socket types.
- [X] RC Hardening: Atomic `SocketClient` Open/Close state machine with dial cancellation, `SocketServer.ShutdownTimeout` + atomic registration, `FramedTCPSocket` read serialization & fail-closed body framing, fail-closed `auto-hello` remote TLS policy & `PeerVerification`, ordered RUDP delivery + `ErrDeliveryFailed`, UDP session reaping, SHM `0600` + exclusive `SessionGen` claim, lazy barrier `FlushTelemetry`, unified `ResolveRuntimeConfig`, and validated C ABI v1 (`SAFE_SOCKET_ABI_VERSION`).
- [ ] `[PLANNED]` Authenticated UDP V2 envelope (HMAC/DTLS) if a future production service requires cryptographically authenticated UDP transport.

## 🧪 Testing & CI/CD

- [X] Add stress tests for high-concurrency connection/disconnection.
- [X] Add end-to-end transport & concurrency benchmark matrix (`benchmarks_test.go`) and Zone-2 `sandbox-testing` RC hardening scenarios.

## ✅ Completed

- [X] Initial BDD Spec migration.
