# Architecture: Python SDK

The Python SDK acts as a robust FFI layer over the Go-based `libsafesocket` shared library.

## Design Patterns

- **Handle-based Lifecycle**: The `SafeSocket` and `SafeSocketConnection` classes manage an `int32` handle registered in the Go bridge. They ensure `SafeSocket_Close` is called via the `__exit__` context manager or the `close()` method.
- **ctypes Mapping**: Standard `ctypes` mappings are used for all C exports, with aliased functional imports (e.g., `ctypesCDLL`, `ctypesPOINTER`) to distinguish standard actions from local variables.
- **Memory Safety**: Buffers cross the FFI boundary via `ctypes` byte arrays (`c_ubyte * N`), Go-side `validateCBuffer` + `C.GoBytes`/`C.memmove`, and header-bounded `ReadMessageBounded` validation before allocation. Negative `max_length` values are rejected in both Python and Go before buffer allocation.

## Data Flow

1. Python calls `SafeSocket_CreateExtended` (or `SafeSocket_Create`).
2. The CGO Bridge (`src/cgo_bridge`) initializes the Go socket and registers it in a `sync.Map` keyed by an atomic `int32` handle.
3. Subsequent calls pass the handle back to Go, which validates pointers/lengths/timeouts and dispatches I/O.
4. Errors are stored in C `_Thread_local char* last_socket_error` (with each CGO export pinned via `runtime.LockOSThread()`) and retrieved by Python via `SafeSocket_GetSocketError()`.
