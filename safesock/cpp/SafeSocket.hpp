// =============================================================================
// ESSENTIAL PROCESS:
// C++ header-only client/server wrapper for the safe-socket library, providing
// RAII connection management, deduplicated handle I/O, exact-size ReceiveAlloc,
// and 3-state write outcome semantics over the libsafesocket C ABI v1.
//
// DATA FLOW:
// 1. Input: Network addresses, payloads (bytes/strings), and SocketConfig options.
// 2. Logic: Calls libsafesocket C ABI via shared detail::SocketHandleBase.
// 3. Output: Dispatches and receives length-prefixed frames with RAII cleanup.
//
// KEY PARAMETERS:
// - profile_name: Socket profile and optional identity (e.g. "tcp-hello:svc").
// - address: Target host:port socket address or SHM file path.
// =============================================================================

#ifndef SAFESOCKET_HPP
#define SAFESOCKET_HPP

#include <cstdint>
#include <iostream>
#include <memory>
#include <stdexcept>
#include <string>
#include <vector>

// Include the generated C header
#include "../libsafesocket/libsafesocket.h"

namespace safesock {

// -----------------------------------------------------------------------------

enum class WriteStatus : int {
    Ok = 0,
    NotSent = 1,
    DeliveryUnknown = 2,
};

struct WriteOutcome {
    WriteStatus status = WriteStatus::NotSent;
    int bytes_written = 0;
    std::string error;
};

class SafeSocketError : public std::runtime_error {
public:
    explicit SafeSocketError(const std::string& message) : std::runtime_error(message) {}
};

class DeliveryUnknownError : public SafeSocketError {
public:
    DeliveryUnknownError(const std::string& message, int bytes_written)
        : SafeSocketError(message), bytes_written_(bytes_written) {}

    int bytes_written() const noexcept { return bytes_written_; }

private:
    int bytes_written_;
};

struct SocketConfig {
    std::string public_ip;
    int deadline_ms = 0;
    int heartbeat_interval_ms = 0;
    int handshake_timeout_ms = 0;
    std::string cert_file;
    std::string key_file;
    std::string ca_file;
    std::string tls_mode;
    int verify_client = -1;
};

// -----------------------------------------------------------------------------

namespace detail {

struct BufferGuard {
    unsigned char* ptr = nullptr;
    ~BufferGuard() {
        if (ptr != nullptr) {
            SafeSocket_FreeBuffer(ptr);
        }
    }
};

class SocketHandleBase {
public:
    explicit SocketHandleBase(int32_t handle) : handle_(handle), closed_(false) {}

    virtual ~SocketHandleBase() {
        try {
            close();
        } catch (...) {}
    }

    SocketHandleBase(const SocketHandleBase&) = delete;
    SocketHandleBase& operator=(const SocketHandleBase&) = delete;

    void send(const std::vector<uint8_t>& data) {
        WriteOutcome outcome = send_with_outcome(data);
        if (outcome.status == WriteStatus::Ok) {
            return;
        }
        if (outcome.status == WriteStatus::DeliveryUnknown) {
            throw DeliveryUnknownError(outcome.error, outcome.bytes_written);
        }
        throw SafeSocketError(outcome.error);
    }

    WriteOutcome send_with_outcome(const std::vector<uint8_t>& data) {
        unsigned char* ptr = data.empty() ? nullptr : const_cast<unsigned char*>(data.data());
        int out_written = 0;
        int out_status = static_cast<int>(WriteStatus::NotSent);
        if (SafeSocket_SendEx(handle_, ptr, static_cast<int>(data.size()), &out_written, &out_status) == 0) {
            return WriteOutcome{WriteStatus::Ok, out_written, ""};
        }
        WriteStatus st = (out_status == static_cast<int>(WriteStatus::DeliveryUnknown))
                             ? WriteStatus::DeliveryUnknown
                             : WriteStatus::NotSent;
        return WriteOutcome{st, out_written, getLastError()};
    }

    std::vector<uint8_t> receive_alloc() {
        unsigned char* raw_buf = nullptr;
        int n = SafeSocket_ReceiveAlloc(handle_, &raw_buf);
        if (n == -1) {
            throw SafeSocketError(getLastError());
        }
        BufferGuard guard{raw_buf};
        if (n == 0 || raw_buf == nullptr) {
            return {};
        }
        return std::vector<uint8_t>(raw_buf, raw_buf + static_cast<size_t>(n));
    }

    std::vector<uint8_t> receive(int max_length = 0) {
        if (max_length < 0) {
            throw SafeSocketError("invalid negative max_length");
        }
        if (max_length == 0) {
            return receive_alloc();
        }
        std::vector<uint8_t> buffer(static_cast<size_t>(max_length));
        unsigned char* ptr = buffer.empty() ? nullptr : buffer.data();
        int n = SafeSocket_Receive(handle_, ptr, max_length);
        if (n == -1) {
            throw SafeSocketError(getLastError());
        }
        buffer.resize(static_cast<size_t>(n));
        return buffer;
    }

    void close() {
        if (!closed_) {
            if (SafeSocket_Close(handle_) == -1) {
                closed_ = true;
                throw SafeSocketError(getLastError());
            }
            closed_ = true;
        }
    }

    void set_deadline(double seconds) {
        if (SafeSocket_SetDeadline(handle_, seconds) == -1) {
            throw SafeSocketError(getLastError());
        }
    }

    void set_idle_timeout(double seconds) {
        if (SafeSocket_SetIdleTimeout(handle_, seconds) == -1) {
            throw SafeSocketError(getLastError());
        }
    }

protected:
    std::string getLastError() const {
        char* err = SafeSocket_GetSocketError();
        return err ? std::string(err) : "Unknown error";
    }

    int32_t handle_;
    bool closed_;
};

} // namespace detail

// -----------------------------------------------------------------------------

class SafeSocketConnection : public detail::SocketHandleBase {
public:
    explicit SafeSocketConnection(int32_t handle) : detail::SocketHandleBase(handle) {}
};

// -----------------------------------------------------------------------------

class SafeSocket : public detail::SocketHandleBase {
public:
    SafeSocket(const std::string& profile_name, const std::string& address,
               const SocketConfig& config = {}, const std::string& socket_type = "client",
               bool auto_connect = false)
        : detail::SocketHandleBase(-1) {
        handle_ = SafeSocket_CreateWithTLS(
            const_cast<char*>(profile_name.c_str()),
            const_cast<char*>(address.c_str()),
            const_cast<char*>(config.public_ip.c_str()),
            const_cast<char*>(config.cert_file.c_str()),
            const_cast<char*>(config.key_file.c_str()),
            const_cast<char*>(config.ca_file.c_str()),
            const_cast<char*>(config.tls_mode.c_str()),
            config.verify_client,
            config.handshake_timeout_ms,
            config.deadline_ms,
            config.heartbeat_interval_ms,
            const_cast<char*>(socket_type.c_str()),
            auto_connect ? 1 : 0
        );

        if (handle_ == -1) {
            closed_ = true;
            throw SafeSocketError(getLastError());
        }
    }

    void open() {
        if (SafeSocket_Open(handle_) == -1) {
            throw SafeSocketError(getLastError());
        }
    }

    void listen() {
        if (SafeSocket_Listen(handle_) == -1) {
            throw SafeSocketError(getLastError());
        }
    }

    std::unique_ptr<SafeSocketConnection> accept() {
        int32_t conn_handle = SafeSocket_Accept(handle_);
        if (conn_handle == -1) {
            throw SafeSocketError(getLastError());
        }
        return std::make_unique<SafeSocketConnection>(conn_handle);
    }
};

// -----------------------------------------------------------------------------

inline std::unique_ptr<SafeSocket> create(const std::string& profile_name, const std::string& address,
                                          const std::string& public_ip = "", const std::string& socket_type = "client",
                                          bool auto_connect = false) {
    SocketConfig config;
    config.public_ip = public_ip;
    return std::make_unique<SafeSocket>(profile_name, address, config, socket_type, auto_connect);
}

inline std::unique_ptr<SafeSocket> create_with_config(const std::string& profile_name, const std::string& address,
                                                      const SocketConfig& config, const std::string& socket_type = "client",
                                                      bool auto_connect = false) {
    return std::make_unique<SafeSocket>(profile_name, address, config, socket_type, auto_connect);
}

} // namespace safesock

#endif // SAFESOCKET_HPP
