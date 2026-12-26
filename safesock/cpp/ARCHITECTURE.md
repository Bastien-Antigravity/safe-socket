# Architecture: C++ SDK

The C++ SDK is a header-only C++14+ RAII wrapper (`SafeSocket.hpp`) over `libsafesocket` C ABI v1.

## Design Patterns

- **Deduplicated `detail::SocketHandleBase`**: Both `SafeSocket` and `SafeSocketConnection` inherit common handle lifecycle, `send` / `send_with_outcome` (`SafeSocket_SendEx`), `receive(max_length = 0)` / `receive_alloc()`, deadline controls, and non-copyable destructor cleanup.
- **RAII Dynamic Receive Buffers (`detail::BufferGuard`)**: Unbounded `receive(0)` / `receive_alloc()` calls `SafeSocket_ReceiveAlloc` and guarantees `SafeSocket_FreeBuffer` execution on scope exit or exception unwind, supporting frames up to 64 MB without 64 KB pre-allocation.
- **Typed Error Hierarchy**: Translates C ABI failures into `SafeSocketError` and `DeliveryUnknownError` (carrying `bytes_written()`).
