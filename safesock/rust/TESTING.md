# Testing: Rust SDK

## Prerequisites

1. Build the Go library:
   ```bash
   cd ../..
   make build-lib
   ```
2. Install Rust toolchain.

## Running Tests & Examples

From the `safesock/rust` directory:

```bash
cargo test
cargo run --example basic_usage
```

## Coverage

- **Unit & ABI Validation (`cargo test`)**: Runs `tests::test_abi_echo_negative_length_and_empty_send` in `src/lib.rs`, covering loopback `tcp-hello` echo, negative `max_length` rejection, `f64::NAN` timeout rejection, and 0-byte sends.
- **Interop Matrix**: `examples/matrix_client.rs` validates 1 MB payloads and metadata against the Go `matrix_server`.
- **Error Propagation & RAII**: Verifies Go thread-local errors map to `Result::Err` and handles close cleanly on `Drop`.
