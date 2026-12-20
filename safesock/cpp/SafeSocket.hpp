// =============================================================================
// ESSENTIAL PROCESS:
// C++ header-only client wrapper for the safe-socket library, providing RAII
// connection management, framed read/write operations, and CGO bridge interop.
//
// DATA FLOW:
// 1. Input: Network addresses, payloads (bytes/strings), and timeout options.
// 2. Logic: Calls libsafesocket C ABI for socket creation, read, write, and close.
// 3. Output: Dispatches length-prefixed frames over robust TCP connections.
//
// KEY PARAMETERS:
// - profile_name: TCP handshake identity profile name.
// - address: Target host:port socket address string.
// =============================================================================

#ifndef SAFESOCKET_HPP
#define SAFESOCKET_HPP

#include <string>
#include <vector>
#include <stdexcept>
#include <memory>
#include <iostream>
#include <cstdint>

// Include the generated C header
#include "../libsafesocket/libsafesocket.h"

namespace safesock {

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

class SafeSocketConnection {
public:
    explicit SafeSocketConnection(int32_t handle) : handle_(handle), closed_(false) {}
    
    ~SafeSocketConnection() {
        try {
            close();
        } catch (...) {}
    }

    // Disable copy
    SafeSocketConnection(const SafeSocketConnection&) = delete;
    SafeSocketConnection& operator=(const SafeSocketConnection&) = delete;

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

    std::vector<uint8_t> receive(int max_length = 65535) {
        if (max_length < 0) {
            throw SafeSocketError("invalid negative max_length");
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

private:
    std::string getLastError() const {
        char* err = SafeSocket_GetSocketError();
        return err ? std::string(err) : "Unknown error";
    }

    int32_t handle_;
    bool closed_;
};

class SafeSocket {
public:
    SafeSocket(const std::string& profile_name, const std::string& address, 
               const SocketConfig& config = {}, const std::string& socket_type = "client", 
               bool auto_connect = false) 
        : closed_(false) {
        
        handle_ = SafeSocket_CreateWithTLS(
            (char*)profile_name.c_str(),
            (char*)address.c_str(),
            (char*)config.public_ip.c_str(),
            (char*)config.cert_file.c_str(),
            (char*)config.key_file.c_str(),
            (char*)config.ca_file.c_str(),
            (char*)config.tls_mode.c_str(),
            config.verify_client,
            config.handshake_timeout_ms,
            config.deadline_ms,
            config.heartbeat_interval_ms,
            (char*)socket_type.c_str(),
            auto_connect ? 1 : 0
        );
        
        if (handle_ == -1) {
            throw SafeSocketError(getLastError());
        }
    }

    ~SafeSocket() {
        try {
            close();
        } catch (...) {}
    }

    // Disable copy
    SafeSocket(const SafeSocket&) = delete;
    SafeSocket& operator=(const SafeSocket&) = delete;

    void open() {
        if (SafeSocket_Open(handle_) == -1) {
            throw SafeSocketError(getLastError());
        }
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

    std::vector<uint8_t> receive(int max_length = 65535) {
        if (max_length < 0) {
            throw SafeSocketError("invalid negative max_length");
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

private:
    std::string getLastError() const {
        char* err = SafeSocket_GetSocketError();
        return err ? std::string(err) : "Unknown error";
    }

    int32_t handle_;
    bool closed_;
};

// Factory functions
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
