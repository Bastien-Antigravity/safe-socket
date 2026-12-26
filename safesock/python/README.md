# SafeSocket Python SDK

A type-safe, high-performance Python wrapper for the `safe-socket` ecosystem following Bastien granular functional import standards.

## Installation

Ensure `libsafesocket` is built and accessible (`safesock/libsafesocket/`, `~/.bastien/lib`, or `LIBSAFESOCKET_PATH`):

```bash
export LIBSAFESOCKET_PATH=/path/to/safesock/libsafesocket/libsafesocket.so
```

## Usage

```python
import safesocket  # or: from safesocket import safesocket

# 1. Create with standard profile (default receive() uses exact-size SafeSocket_ReceiveAlloc)
with safesocket.create("tcp-hello:my-client", "127.0.0.1:8080", auto_connect=True) as sock:
    sock.send(b"Hello ecosystem")
    response = sock.receive()  # max_length=0 -> dynamic ReceiveAlloc (up to 64MB)
    print(f"Received: {response}")

# 2. Advanced configuration with explicit TLS paths and timeouts
config = safesocket.SocketConfig(
    handshake_timeout_ms=500,
    deadline_ms=1000,
    heartbeat_interval_ms=400,
    cert_file="/path/to/client.crt",
    key_file="/path/to/client.key",
    ca_file="/path/to/ca.crt",
    tls_mode="auto",
)

with safesocket.create_with_config("auto-hello:my-client", "127.0.0.1:8080", config) as sock:
    sock.open()
    sock.set_idle_timeout(10.5)
    bounded = sock.receive(4096)  # max_length > 0 -> header-bounded SafeSocket_Receive
```

## Testing

```bash
pytest -v tests/scenario_test.py
```
