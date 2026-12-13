# SafeSocket Polyglot SDK

This directory contains the language wrappers over the `libsafesocket` CGO shared library (`SAFE_SOCKET_ABI_VERSION = 1`). The wrappers expose client/server lifecycle, framed `send`/`receive` (header-bounded reads plus optional allocated receive in the C ABI), and deadline/idle-timeout control across Python, Rust, C++, and VBA. Go-only `SocketConfig` fields (`Reliable` RUDP, programmatic TLS cert overrides, `RequireVerifiedIdentity`, `GetIdentity`/`GetPeerVerification`, and WireTap telemetry hooks) remain native to the Go package (while `libsafesocket` still auto-discovers TLS files from `BASTIEN_TLS_*` / `/etc/bastien/tls`).

## Directory Structure

- **[cpp/](./cpp)**: Header-only C++14+ RAII wrapper in `SafeSocket.hpp` (examples built with `-std=c++20`).
- **[python/](./python)**: `ctypes` Python wrapper following ecosystem coding standards.
- **[rust/](./rust)**: RAII Rust wrapper using `libloading` for dynamic symbol lookup.
- **[vba/](./vba)**: 64-bit `PtrSafe` VBA module for Microsoft Office.
- **[libsafesocket/](./libsafesocket)**: Generated shared library and canonical C header (`libsafesocket.h`).

## Canonical C ABI v1 Exports (`cmd/libsafesocket`)

| C Symbol | Purpose |
| :--- | :--- |
| `SafeSocket_GetABIVersion()` | Returns `SAFE_SOCKET_ABI_VERSION` (`1`). |
| `SafeSocket_Create(...)` | Creates a socket handle with default hybrid timeouts. |
| `SafeSocket_CreateExtended(...)` | Creates a socket handle with explicit `handshakeTimeoutMs`, `deadlineMs`, and `heartbeatIntervalMs`. |
| `SafeSocket_Open(handle)` / `SafeSocket_Listen(handle)` / `SafeSocket_Accept(handle)` | Client dial, server listen, and peer accept returning a connection handle. |
| `SafeSocket_Send(handle, data, length)` | Validated framed send (supports 0-length payloads; rejects negative/oversized lengths and nil non-empty pointers). |
| `SafeSocket_Receive(handle, buffer, maxLength)` | Header-bounded framed receive (`ReadMessageBounded`) into caller buffer without consuming oversized frames. |
| `SafeSocket_ReceiveAlloc(handle, outBuffer)` / `SafeSocket_FreeBuffer(ptr)` | Allocates an exact-size C receive buffer for variable-length frames and frees it via `SafeSocket_FreeBuffer`. |
| `SafeSocket_SetDeadline(handle, seconds)` / `SafeSocket_SetIdleTimeout(handle, seconds)` | Configures absolute or activity-refreshed deadlines (rejects `NaN`, `Inf`, and out-of-range durations). |
| `SafeSocket_Close(handle)` | Closes the socket/connection and removes the handle from `cgo_bridge.Registry`. |
| `SafeSocket_GetSocketError()` / `SafeSocket_FreeString(ptr)` | Retrieves/frees the calling thread's `_Thread_local` error message. |

High-level wrappers (`python/`, `rust/`, `cpp/`) map these symbols to `SafeSocket` and `SafeSocketConnection` (`create` / `create_with_config` in Python and C++; `SafeSocket::new(..., Option<SocketConfig>, ...)` in Rust).

## Build & Verify Instructions

Before using any of these SDKs, build and verify the shared library from the `safe-socket` root:

```bash
cd ..
make build-lib
make verify-abi
```

This generates `safesock/libsafesocket/libsafesocket.{so,dylib,dll}` and `libsafesocket.h`, verifies `SAFE_SOCKET_ABI_VERSION 1` and exported symbols, and compiles the C++ and Rust targets.

## Testing

Each language has its own test suite or example targets. Refer to `TESTING.md` in each subfolder, or run the cross-language suite from `safe-socket/` root:

```bash
python3 tests/polyglot/matrix_test.py
```
