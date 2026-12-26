# SafeSocket Rust SDK

A safe, idiomatic Rust wrapper for the `safe-socket` C ABI v1 (`libsafesocket`).

## Usage

```rust
use safesocket::{SafeSocket, SocketConfig};

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let lib_path = "../../libsafesocket/libsafesocket.so"; // or set LIBSAFESOCKET_PATH

    let sock = SafeSocket::new(
        "tcp-hello:my-rust-client",
        "127.0.0.1:8080",
        Some(SocketConfig::default()),
        "client",
        true,
        lib_path,
    )?;

    sock.send(b"Hello from Rust")?;
    let data = sock.receive_alloc()?; // or sock.receive(0) for dynamic ReceiveAlloc
    println!("Received {} bytes", data.len());

    Ok(())
}
```

## Testing

```bash
LIBSAFESOCKET_PATH="$PWD/../libsafesocket/libsafesocket.dylib" cargo test --locked
```
