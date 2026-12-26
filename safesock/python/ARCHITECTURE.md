# Architecture: Python SDK

The Python SDK acts as a lean, memory-safe FFI layer over the Go-based `libsafesocket` shared library (`SAFE_SOCKET_ABI_VERSION = 1`).

## Design Patterns

- **Package Re-Export (`__init__.py`)**: Exposes `SafeSocket`, `SafeSocketConnection`, `SocketConfig`, errors, and `create`/`create_with_config` at top level while preserving `from safesocket import safesocket` compatibility.
- **Deduplicated Handle Base (`_SafeSocketHandleBase`)**: Both `SafeSocket` and `SafeSocketConnection` inherit common FFI I/O, 3-state `send_with_outcome`, deadline/idle-timeout control, and RAII `__exit__`/`__del__` cleanup from `_SafeSocketHandleBase` in `connection.py`.
- **Cold-Path Symbol Binding (`bridge.py`)**: Resolves `libsafesocket` (checking `LIBSAFESOCKET_PATH`, local SDK dirs, and `~/.bastien/lib`) and computes boolean capability flags (`HAS_CREATE_WITH_TLS`, `HAS_SEND_EX`, `HAS_RECEIVE_ALLOC`, `HAS_SET_TELEMETRY`) once at import time — zero hot-path `hasattr` checks.
- **Exact-Size Dynamic Receive (`SafeSocket_ReceiveAlloc`)**: `receive(max_length=0)` (default) calls `SafeSocket_ReceiveAlloc` + `ctypes.string_at` with `try/finally: SafeSocket_FreeBuffer`, supporting frames up to 64 MB without pre-allocating 64 KB buffers; `receive(max_length > 0)` enforces header-bounded reads via `SafeSocket_Receive`.
