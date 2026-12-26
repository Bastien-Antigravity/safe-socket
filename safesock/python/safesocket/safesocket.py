#!/usr/bin/env python
# coding:utf-8

"""
ESSENTIAL PROCESS:
Python wrapper for libsafesocket. Provides native access to the safe-socket ecosystem,
allowing high-performance, resilient network connections across multiple protocols.

DATA FLOW:
Loads shared library -> Creates handles via CGO bridge -> Manages socket state and
data transmission through shared _SafeSocketHandleBase ctypes bindings.

KEY PARAMETERS:
- profile_name: The safe-socket profile to use (e.g., 'tcp-hello', 'auto-hello', 'udp', 'shm').
- address: Target destination (IP:Port or FilePath).
- config: Advanced SocketConfig for timeouts, identity, and TLS credentials.
"""

from typing import Optional as typeOptional

from .bridge import HAS_CREATE_WITH_TLS, get_last_error, lib
from .connection import SafeSocketConnection, _SafeSocketHandleBase
from .errors import (
    WRITE_STATUS_DELIVERY_UNKNOWN,
    WRITE_STATUS_NOT_SENT,
    WRITE_STATUS_OK,
    SafeSocketDeliveryUnknownError,
    SafeSocketError,
)
from .models import SocketConfig

# -----------------------------------------------------------------------------------------------

__all__ = [
    "SafeSocket",
    "SafeSocketConnection",
    "SocketConfig",
    "SafeSocketError",
    "SafeSocketDeliveryUnknownError",
    "WRITE_STATUS_OK",
    "WRITE_STATUS_NOT_SENT",
    "WRITE_STATUS_DELIVERY_UNKNOWN",
    "create",
    "create_with_config",
]

# -----------------------------------------------------------------------------------------------


class SafeSocket(_SafeSocketHandleBase):
    """High-level Socket manager for Clients and Servers."""

    Name = "SafeSocket"

    def __init__(
        self,
        profile_name: str,
        address: str,
        config: typeOptional[SocketConfig] = None,
        socket_type: str = "client",
        auto_connect: bool = False,
    ) -> None:
        if config is None:
            config = SocketConfig()

        if HAS_CREATE_WITH_TLS:
            verify_int = -1 if config.verify_client is None else (1 if config.verify_client else 0)
            handle = lib.SafeSocket_CreateWithTLS(
                profile_name.encode("utf-8"),
                address.encode("utf-8"),
                config.public_ip.encode("utf-8"),
                (config.cert_file or "").encode("utf-8"),
                (config.key_file or "").encode("utf-8"),
                (config.ca_file or "").encode("utf-8"),
                (config.tls_mode or "").encode("utf-8"),
                verify_int,
                config.handshake_timeout_ms,
                config.deadline_ms,
                config.heartbeat_interval_ms,
                socket_type.encode("utf-8"),
                1 if auto_connect else 0,
            )
        else:
            handle = lib.SafeSocket_CreateExtended(
                profile_name.encode("utf-8"),
                address.encode("utf-8"),
                config.public_ip.encode("utf-8"),
                socket_type.encode("utf-8"),
                config.handshake_timeout_ms,
                config.deadline_ms,
                config.heartbeat_interval_ms,
                1 if auto_connect else 0,
            )
        if handle == -1:
            raise SafeSocketError(f"SafeSocket (Python): Initialization failed - {get_last_error()}")
        super().__init__(handle)

    # -----------------------------------------------------------------------------------------------

    def open(self) -> None:
        if lib.SafeSocket_Open(self.handle) == -1:
            raise SafeSocketError(f"SafeSocket (Python): Open failed - {get_last_error()}")

    # -----------------------------------------------------------------------------------------------

    def listen(self) -> None:
        if lib.SafeSocket_Listen(self.handle) == -1:
            raise SafeSocketError(f"SafeSocket (Python): Listen failed - {get_last_error()}")

    # -----------------------------------------------------------------------------------------------

    def accept(self) -> SafeSocketConnection:
        conn_handle = lib.SafeSocket_Accept(self.handle)
        if conn_handle == -1:
            raise SafeSocketError(f"SafeSocket (Python): Accept failed - {get_last_error()}")
        return SafeSocketConnection(conn_handle)

    # -----------------------------------------------------------------------------------------------

    def __enter__(self) -> "SafeSocket":
        return self


# -----------------------------------------------------------------------------------------------


def create(
    profile_name: str,
    address: str,
    public_ip: str = "",
    socket_type: str = "client",
    auto_connect: bool = False,
) -> SafeSocket:
    """Simplified entry point matching Go safesocket.Create() signature."""
    config = SocketConfig(public_ip=public_ip)
    return SafeSocket(profile_name, address, config, socket_type, auto_connect)


# -----------------------------------------------------------------------------------------------


# safe:ignore: compat:reexport
def create_with_config(  # compat:reexport
    profile_name: str,
    address: str,
    config: SocketConfig,
    socket_type: str = "client",
    auto_connect: bool = False,
) -> SafeSocket:
    """Advanced entry point matching Go safesocket.CreateWithConfig() signature."""
    return SafeSocket(profile_name, address, config, socket_type, auto_connect)
