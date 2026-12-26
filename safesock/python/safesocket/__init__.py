#!/usr/bin/env python
# coding:utf-8

"""
ESSENTIAL PROCESS:
Public package entrypoint for the safe-socket Python SDK, re-exporting core classes,
error sentinels, write-status constants, and factory functions for direct package imports.

DATA FLOW:
1. Input: Consumer imports (`import safesocket` or `from safesocket import safesocket`).
2. Logic: Re-exports SafeSocket, SafeSocketConnection, SocketConfig, and errors cleanly.
3. Output: Ergonomic top-level Python API with full backward compatibility.

KEY PARAMETERS:
- __all__: Explicit public re-export list for static analyzers and IDE completion.
"""

from .connection import SafeSocketConnection
from .errors import (
    WRITE_STATUS_DELIVERY_UNKNOWN,
    WRITE_STATUS_NOT_SENT,
    WRITE_STATUS_OK,
    SafeSocketDeliveryUnknownError,
    SafeSocketError,
)
from .models import SocketConfig
from .safesocket import SafeSocket, create, create_with_config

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
