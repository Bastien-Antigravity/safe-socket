# Architecture: Rust SDK

The Rust SDK provides a zero-overhead, memory-safe wrapper around the `libsafesocket` C ABI v1 (`libloading 0.9`).

## Design Patterns

- **Once-Loaded Cached Symbol Table (`LoadedLibrary`)**: `get_or_load_library` loads each library path once into a `OnceLock<Mutex<HashMap<String, &'static LoadedLibrary>>>` and caches all resolved C ABI function pointers (`SafeSocket_CreateWithTLS`, `SafeSocket_SendEx`, `SafeSocket_ReceiveAlloc`, `SafeSocket_FreeBuffer`, etc.) — zero per-call `dlsym` overhead on hot-path `send`/`receive`.
- **Deduplicated RAII `SocketHandle`**: Both `SafeSocket` and `SafeSocketConnection` compose `SocketHandle`, ensuring idempotent `SafeSocket_Close` on `Drop`, 3-state `send_with_outcome` (`WriteStatus::{Ok, NotSent, DeliveryUnknown}`), and panic-safe `AllocBufferGuard` cleanup on `receive_alloc()` / `receive(0)`.
- **Safe FFI Boundaries**: Empty slices pass `std::ptr::null()`, negative `max_length` fails fast before allocation, and Go-side `validateCBuffer` enforces pointer, payload-size, and timeout bounds.
