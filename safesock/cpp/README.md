# SafeSocket C++ SDK

A header-only C++14+ RAII wrapper (`SafeSocket.hpp`) for the `safe-socket` C ABI v1 (`libsafesocket`).

## Usage

```cpp
#include "SafeSocket.hpp"

int main() {
    try {
        auto sock = safesock::create("tcp-hello:cpp-client", "127.0.0.1:8080", "", "client", true);

        sock->send({ 'H', 'e', 'l', 'l', 'o' });
        auto data = sock->receive();       // default max_length=0 uses SafeSocket_ReceiveAlloc
        auto bounded = sock->receive(4096); // max_length > 0 uses bounded SafeSocket_Receive
    } catch (const safesock::DeliveryUnknownError& e) {
        std::cerr << "Partial write (" << e.bytes_written() << "B): " << e.what() << std::endl;
    } catch (const safesock::SafeSocketError& e) {
        std::cerr << "Error: " << e.what() << std::endl;
    }
    return 0;
}
```

## Integration

Include `SafeSocket.hpp` (which includes self-contained `../libsafesocket/libsafesocket.h`) and link against `libsafesocket`. `SocketConfig` supports explicit TLS credentials (`cert_file`, `key_file`, `ca_file`, `tls_mode`, `verify_client`) via `SafeSocket_CreateWithTLS`.
