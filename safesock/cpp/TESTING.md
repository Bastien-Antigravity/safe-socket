# Testing: C++ SDK

## Prerequisites

1. Build the shared library:
   ```bash
   cd ../..
   make build-lib
   ```
2. A C++14+ compatible compiler (`g++` / `clang++`; `examples/Makefile` compiles with `-std=c++20` and embeds `@rpath` on macOS / `$ORIGIN` on Linux).

## Running Examples

From the `safesock/cpp/examples` directory:

```bash
make
# macOS (or Linux via LD_LIBRARY_PATH)
DYLD_LIBRARY_PATH=../../libsafesocket ./basic_usage
```

You can also validate C++ compilation against the generated header directly from `safe-socket/` via `make verify-abi`.

## Coverage

- **Symbol Resolution**: Verifies that the compiler can find and link all `SafeSocket_` exports.
- **Exception Handling**: Ensures that bridge-level errors are correctly caught and reported via `try-catch` blocks.
- **Handle Lifecycle**: Validates that destructors correctly close Go-side sockets.
