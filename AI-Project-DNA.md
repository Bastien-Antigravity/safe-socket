---
microservice: safe-socket
type: dna
status: active
tags:
- '#service/safe-socket'
- '#zone/3-fleet'
- '#type/dna'
- '#state/active'
---

# 🧬 Project DNA: safe-socket

## Metadata
- Version: 0.0.1
- Classification: Library

## 🎯 High-Level Intent (BDD)
- **Goal**: Provide a secure, high-performance socket library with built-in encryption and reliability features.
- **Key Pattern**: **Secure Proxy / Encapsulated Socket**.

## 🛠 Technical Constraints
- **Architecture Standard**: Adheres to the ecosystem-wide standards in [Architecture-Overview.md](quick-overview/Architecture-Overview.md).

## 👥 Roles & Responsibilities
- **Architect**: 
    - Enforce fail-closed transport security (`auto-hello` local-only plaintext degradation, mTLS CN/SPIFFE identity binding, and `0600` SHM ownership boundaries).
- **Developer**:
    - Preserve the 4-byte Big-Endian framing wire contract, lock-free hot-path I/O, deterministic goroutine lifecycle, and `libsafesocket` C ABI v1 compatibility documented in [Architecture-Overview.md](quick-overview/Architecture-Overview.md).
