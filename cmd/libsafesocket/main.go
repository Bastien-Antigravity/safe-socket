package main

// =============================================================================
// ESSENTIAL PROCESS:
// Exports C-compatible shared library symbols (libsafesocket) for polyglot consumers
// (Python, Rust, C++) to interact with safe-socket over the standard C ABI.
//
// DATA FLOW:
// 1. Input: C types (*C.char, C.int, *C.uchar) from foreign language runtimes.
// 2. Logic: Pins the OS thread across blocking CGO calls, sanitizes strings,
//    delegates to cgo_bridge, and safely stores thread-local errors.
// 3. Output: Integer handle identifiers, read/write byte counts, and exported C ABI functions.
//
// KEY PARAMETERS:
// - SafeSocket_Create / SafeSocket_CreateExtended: C exports for socket creation.
// - SafeSocket_Send / SafeSocket_Receive: C exports for framed I/O.
// =============================================================================

/*
#include <stdlib.h>
#include <string.h>

#ifndef SAFE_SOCKET_ABI_VERSION
#define SAFE_SOCKET_ABI_VERSION 1
#endif

#ifndef SAFE_SOCKET_MAX_PAYLOAD
#define SAFE_SOCKET_MAX_PAYLOAD (64 * 1024 * 1024)
#endif

#ifndef HELPERS_H
#define HELPERS_H

#ifdef __cplusplus
extern "C" {
#endif
char* get_socket_error(void);
void set_socket_error(const char* err);
void free_socket_error(char* ptr);
#ifdef __cplusplus
}
#endif

#endif
*/
import "C"

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"github.com/Bastien-Antigravity/safe-socket/src/cgo_bridge"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

func main() {}

func setError(err error) {
	if err != nil {
		cStr := C.CString(err.Error())
		C.set_socket_error(cStr)
		C.free(unsafe.Pointer(cStr))
	} else {
		C.set_socket_error(nil)
	}
}

func validateCBuffer(ptr *C.uchar, length C.int) error {
	if length < 0 || int64(length) > int64(transports.MaxPayloadSize) {
		return fmt.Errorf("invalid buffer length: %d", int(length))
	}
	if length > 0 && ptr == nil {
		return errors.New("nil buffer pointer with non-zero length")
	}
	return nil
}

func optionalGoString(ptr *C.char) string {
	if ptr == nil {
		return ""
	}
	return cgo_bridge.SanitizeString(C.GoString(ptr))
}

//export SafeSocket_GetABIVersion
func SafeSocket_GetABIVersion() int32 {
	return 1
}

//export SafeSocket_FreeString
func SafeSocket_FreeString(ptr *C.char) {
	C.free_socket_error(ptr)
}

//export SafeSocket_FreeBuffer
func SafeSocket_FreeBuffer(ptr *C.uchar) {
	if ptr != nil {
		C.free(unsafe.Pointer(ptr))
	}
}

//export SafeSocket_GetSocketError
func SafeSocket_GetSocketError() *C.char {
	return C.get_socket_error()
}

//export SafeSocket_Create
func SafeSocket_Create(profileName, address, publicIP, socketType *C.char, autoConnect C.int) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if profileName == nil || address == nil || socketType == nil {
		setError(errors.New("profileName, address, and socketType must be non-null"))
		return -1
	}

	pName := cgo_bridge.SanitizeString(C.GoString(profileName))
	addr := cgo_bridge.SanitizeString(C.GoString(address))
	pIP := optionalGoString(publicIP)
	sType := cgo_bridge.SanitizeString(C.GoString(socketType))
	auto := autoConnect != 0

	handle, err := cgo_bridge.Create(pName, addr, pIP, sType, auto)
	setError(err)
	return handle
}

//export SafeSocket_CreateExtended
func SafeSocket_CreateExtended(profileName, address, publicIP, socketType *C.char, handshakeTimeoutMs, deadlineMs, heartbeatIntervalMs C.int, autoConnect C.int) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if profileName == nil || address == nil || socketType == nil {
		setError(errors.New("profileName, address, and socketType must be non-null"))
		return -1
	}

	pName := cgo_bridge.SanitizeString(C.GoString(profileName))
	addr := cgo_bridge.SanitizeString(C.GoString(address))
	pIP := optionalGoString(publicIP)
	sType := cgo_bridge.SanitizeString(C.GoString(socketType))
	auto := autoConnect != 0

	handle, err := cgo_bridge.CreateWithConfig(
		pName, addr, pIP,
		int(handshakeTimeoutMs), int(deadlineMs), int(heartbeatIntervalMs),
		sType, auto,
	)
	setError(err)
	return handle
}

//export SafeSocket_CreateWithTLS
func SafeSocket_CreateWithTLS(
	profileName, address, publicIP, certFile, keyFile, caFile, tlsMode *C.char,
	verifyClient, handshakeTimeoutMs, deadlineMs, heartbeatIntervalMs C.int,
	socketType *C.char,
	autoConnect C.int,
) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if profileName == nil || address == nil || socketType == nil {
		setError(errors.New("profileName, address, and socketType must be non-null"))
		return -1
	}

	pName := cgo_bridge.SanitizeString(C.GoString(profileName))
	addr := cgo_bridge.SanitizeString(C.GoString(address))
	pIP := optionalGoString(publicIP)
	cFile := optionalGoString(certFile)
	kFile := optionalGoString(keyFile)
	ca := optionalGoString(caFile)
	tMode := optionalGoString(tlsMode)
	sType := cgo_bridge.SanitizeString(C.GoString(socketType))
	auto := autoConnect != 0

	handle, err := cgo_bridge.CreateWithTLS(
		pName, addr, pIP, cFile, kFile, ca, tMode,
		int(verifyClient), int(handshakeTimeoutMs), int(deadlineMs), int(heartbeatIntervalMs),
		sType, auto,
	)
	setError(err)
	return handle
}

//export SafeSocket_SetTelemetryEnabled
func SafeSocket_SetTelemetryEnabled(enabled C.int) {
	cgo_bridge.SetTelemetryEnabled(enabled != 0)
}

//export SafeSocket_Open
func SafeSocket_Open(handle int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err := cgo_bridge.Open(handle)
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}

//export SafeSocket_Close
func SafeSocket_Close(handle int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err := cgo_bridge.Close(handle)
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}

//export SafeSocket_Send
func SafeSocket_Send(handle int32, data *C.uchar, length C.int) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := validateCBuffer(data, length); err != nil {
		setError(err)
		return -1
	}

	var buf []byte
	if length > 0 {
		// Synchronous Send never retains buf after returning, enabling zero-copy C-buffer viewing.
		buf = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(length))
	} else {
		buf = []byte{}
	}
	n, err := cgo_bridge.Send(handle, buf)
	setError(err)
	return n
}

//export SafeSocket_SendEx
func SafeSocket_SendEx(handle int32, data *C.uchar, length C.int, outWritten *C.int, outStatus *C.int) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if outWritten != nil {
		*outWritten = 0
	}
	if outStatus != nil {
		*outStatus = C.int(cgo_bridge.WriteStatusNotSent)
	}

	if err := validateCBuffer(data, length); err != nil {
		setError(err)
		return -1
	}

	var buf []byte
	if length > 0 {
		// Synchronous SendEx never retains buf after returning, enabling zero-copy C-buffer viewing.
		buf = unsafe.Slice((*byte)(unsafe.Pointer(data)), int(length))
	} else {
		buf = []byte{}
	}

	written, status, err := cgo_bridge.SendEx(handle, buf)
	if outWritten != nil {
		*outWritten = C.int(written)
	}
	if outStatus != nil {
		*outStatus = C.int(status)
	}
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}

//export SafeSocket_Receive
func SafeSocket_Receive(handle int32, buffer *C.uchar, maxLength C.int) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := validateCBuffer(buffer, maxLength); err != nil {
		setError(err)
		return -1
	}

	data, err := cgo_bridge.Receive(handle, int(maxLength))
	setError(err)
	if err != nil {
		return -1
	}

	if len(data) > int(maxLength) {
		setError(fmt.Errorf("received message (%d bytes) exceeds buffer capacity (%d bytes)", len(data), maxLength))
		return -1
	}

	if len(data) > 0 {
		C.memmove(unsafe.Pointer(buffer), unsafe.Pointer(&data[0]), C.size_t(len(data)))
	}
	return int32(len(data))
}

//export SafeSocket_ReceiveAlloc
func SafeSocket_ReceiveAlloc(handle int32, outBuffer **C.uchar) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if outBuffer == nil {
		setError(errors.New("outBuffer pointer must be non-null"))
		return -1
	}
	*outBuffer = nil

	data, err := cgo_bridge.ReceiveAlloc(handle)
	setError(err)
	if err != nil {
		return -1
	}

	if len(data) == 0 {
		return 0
	}

	cBuf := C.malloc(C.size_t(len(data)))
	if cBuf == nil {
		setError(errors.New("failed to allocate C receive buffer"))
		return -1
	}
	C.memmove(cBuf, unsafe.Pointer(&data[0]), C.size_t(len(data)))
	*outBuffer = (*C.uchar)(cBuf)
	return int32(len(data))
}

//export SafeSocket_Listen
func SafeSocket_Listen(handle int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err := cgo_bridge.Listen(handle)
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}

//export SafeSocket_Accept
func SafeSocket_Accept(handle int32) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	connHandle, err := cgo_bridge.Accept(handle)
	setError(err)
	return connHandle
}

//export SafeSocket_SetIdleTimeout
func SafeSocket_SetIdleTimeout(handle int32, seconds C.double) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err := cgo_bridge.SetIdleTimeout(handle, float64(seconds))
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}

//export SafeSocket_SetDeadline
func SafeSocket_SetDeadline(handle int32, seconds C.double) int32 {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	err := cgo_bridge.SetDeadline(handle, float64(seconds))
	setError(err)
	if err != nil {
		return -1
	}
	return 0
}
