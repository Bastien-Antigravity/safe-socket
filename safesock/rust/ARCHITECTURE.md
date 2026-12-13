# Architecture: Rust SDK

The Rust SDK provides a memory-safe wrapper around the `libsafesocket` C interface.

## Design Patterns

- **RAII Lifecycle**: Both `SafeSocket` and `SafeSocketConnection` implement `Drop`, calling `SafeSocket_Close` when the handle goes out of scope.
- **Dynamic Loading & Override**: Uses `libloading` to resolve symbols dynamically at runtime, prioritizing the `LIBSAFESOCKET_PATH` environment variable when set over the caller-supplied `lib_path`.
- **Safe FFI Boundaries**: Byte slices (`&[u8]`) pass `std::ptr::null()` when empty, negative `max_length` values fail fast before `vec!` allocation (preventing `i32 -> usize` wrap panics), and Go-side `validateCBuffer` validates pointers, lengths, and `NaN`/`Inf` timeouts.

## Memory Management

- **Cached Leaked Library Handle**: `get_or_load_library` caches one leaked `&'static Library` per resolved path inside an `OnceLock<Mutex<HashMap<String, &'static Library>>>` so repeated socket creations never leak duplicate descriptors while avoiding unsafe `dlclose` of the Go runtime.
