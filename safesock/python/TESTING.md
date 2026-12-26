# Testing: Python SDK

## Prerequisites

1. Build the shared library:
   ```bash
   cd ../..
   make build-lib
   ```
2. Ensure `pytest` is installed.

## Running Tests

From the `safesock/python` directory (using either standard-library `unittest` or `pytest`):

```bash
python3 tests/scenario_test.py
# or
pytest tests/scenario_test.py
```

## Coverage

- **Echo & Lifecycle**: Verifies creation, opening, bidirectional `tcp-hello` echo, and context manager cleanup.
- **Custom Config**: Tests the Extended API with tight handshake and I/O deadlines.
- **C ABI Boundary Validation**: Verifies negative `max_length` rejection, `NaN` timeout rejection, 0-byte sends, and header-preserving bounded `receive` errors (`test_c_abi_boundary_validation`).
- **Resilience**: Confirms that Go-level timeouts and errors are propagated as `SafeSocketError` in Python.
