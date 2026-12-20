#!/usr/bin/env python
# coding:utf-8

"""
ESSENTIAL PROCESS:
Defines the SafeSocketError exception class for the safe-socket Python SDK.

DATA FLOW:
1. Input: Error message string retrieved from the libsafesocket C ABI.
2. Logic: Encapsulates transport, handshake, and lifecycle errors as a Python Exception.
3. Output: Raised SafeSocketError instances handled by Python SDK consumers.

KEY PARAMETERS:
- SafeSocketError: Base exception class for all safe-socket Python failures.
"""

# -----------------------------------------------------------------------------------------------

WRITE_STATUS_OK = 0
WRITE_STATUS_NOT_SENT = 1
WRITE_STATUS_DELIVERY_UNKNOWN = 2


class SafeSocketError(Exception):
    """Base exception for SafeSocket operations."""

    Name = "SafeSocketError"


class SafeSocketDeliveryUnknownError(SafeSocketError):
    """Raised when >0 wire bytes left the transport before a write failure (unsafe to replay)."""

    Name = "SafeSocketDeliveryUnknownError"

    def __init__(self, message: str, bytes_written: int = 0) -> None:
        super().__init__(message)
        self.bytes_written = bytes_written
        self.status = WRITE_STATUS_DELIVERY_UNKNOWN
