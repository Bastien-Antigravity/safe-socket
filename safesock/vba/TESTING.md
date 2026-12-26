# Testing: VBA SDK

## Prerequisites

1. Build the shared library from the `safe-socket/` root (`make build-lib` detects Windows/MINGW/MSYS/Cygwin and produces `safesock/libsafesocket/libsafesocket.dll`, or `.dylib` on macOS):
   ```bash
   make build-lib
   ```

## Running Tests

1. Open Microsoft Excel.
2. Press `Alt + F11` to open the VBA Editor.
3. `File > Import File...` and select `SafeSocket.bas`.
4. Run the `DemoSafeSocket` macro.
5. Check the `Immediate Window` (`Ctrl + G`) for output logs.

## Coverage

- **DLL Loading**: Confirms `libsafesocket` can be located by the Office process.
- **Marshalling**: Verifies that Byte arrays and Strings are correctly passed to Go.
- **Handle Lifecycle**: Ensures that sockets can be opened and closed without crashing the host application.
