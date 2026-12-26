# SafeSocket Polyglot SDK

This directory contains the language wrappers over the `libsafesocket` CGO shared library (`SAFE_SOCKET_ABI_VERSION = 1`). The wrappers expose client/server creation (including explicit TLS configuration via `SafeSocket_CreateWithTLS`), framed `send` / 3-state `send_with_outcome` (`SafeSocket_SendEx`), exact-size dynamic `receive()` (`SafeSocket_ReceiveAlloc` / `SafeSocket_FreeBuffer`) plus header-bounded `receive(max_length)`, and deadline/idle-timeout control across Python, Rust, C++, and VBA. Go-only `SocketConfig` fields (`Reliable` RUDP, `RequireVerifiedIdentity`, `GetIdentity`/`GetPeerVerification`, `Logger`, `IsDocker`, and WireTap callback hooks) remain native to the Go package.

## Directory Structure

- **[cpp/](./cpp)**: Header-only C++14+ RAII wrapper in `SafeSocket.hpp` backed by `detail::SocketHandleBase` (examples built with `-std=c++20`).
- **[python/](./python)**: `ctypes` Python package (`import safesocket` or `from safesocket import safesocket`) with cold-path capability flags and shared `_SafeSocketHandleBase`.
- **[rust/](./rust)**: RAII Rust wrapper using `libloading 0.9` with once-loaded cached FFI symbol pointers and shared `SocketHandle`.
- **[vba/](./vba)**: 64-bit `PtrSafe` VBA module for Microsoft Office.
- **[libsafesocket/](./libsafesocket)**: Generated shared library and self-contained canonical C header (`libsafesocket.h`).

## Canonical C ABI v1 Exports (`cmd/libsafesocket`)

| C Symbol | Purpose |
| :--- | :--- |
| `SafeSocket_GetABIVersion()` | Returns `SAFE_SOCKET_ABI_VERSION` (`1`). |
| `SafeSocket_Create(...)` | Creates a socket handle with default hybrid timeouts. |
| `SafeSocket_CreateExtended(...)` | Creates a socket handle with explicit `handshakeTimeoutMs`, `deadlineMs`, and `heartbeatIntervalMs`. |
| `SafeSocket_CreateWithTLS(...)` | Creates a socket handle with explicit `certFile`, `keyFile`, `caFile`, `tlsMode`, `verifyClient`, and timeout fields. |
| `SafeSocket_SetTelemetryEnabled(enabled)` | Atomically toggles WireTap connection tracking on/off. |
| `SafeSocket_Open(handle)` / `SafeSocket_Listen(handle)` / `SafeSocket_Accept(handle)` | Client dial, server listen, and peer accept returning a strictly positive connection handle. |
| `SafeSocket_Send(handle, data, length)` | Validated zero-copy synchronous framed send (supports 0-length payloads; rejects negative/oversized lengths and nil non-empty pointers). |
| `SafeSocket_SendEx(handle, data, length, outWritten, outStatus)` | Zero-copy synchronous framed send reporting 3-state outcome (`WriteStatusOK=0`, `WriteStatusNotSent=1`, `WriteStatusDeliveryUnknown=2`). |
| `SafeSocket_Receive(handle, buffer, maxLength)` | Header-bounded framed receive (`ReadMessageBounded`) into caller buffer without consuming oversized frames. |
| `SafeSocket_ReceiveAlloc(handle, outBuffer)` / `SafeSocket_FreeBuffer(ptr)` | Allocates an exact-size C receive buffer (up to 64 MB) and frees it via `SafeSocket_FreeBuffer` (default for unbounded `receive(0)` in Python, Rust, and C++). |
| `SafeSocket_SetDeadline(handle, seconds)` / `SafeSocket_SetIdleTimeout(handle, seconds)` | Configures absolute or activity-refreshed deadlines (rejects `NaN`, `Inf`, and out-of-range durations). |
| `SafeSocket_Close(handle)` | Closes the socket/connection and removes the handle from `cgo_bridge.Registry`. |
| `SafeSocket_GetSocketError()` / `SafeSocket_FreeString(ptr)` | Retrieves/frees the calling thread's `_Thread_local` error message. |

## Build & Verify Instructions

```bash
cd ..
make build-lib
make verify-abi
```

## Testing

```bash
python3 tests/polyglot/matrix_test.py
```
