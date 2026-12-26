package cgo_bridge

// =============================================================================
// ESSENTIAL PROCESS:
// Implements Go-level orchestration for CGO bridge functions, exposing socket
// lifecycle (create, open, accept, read, write, close) through integer handles.
//
// DATA FLOW:
// 1. Input: Profile names, addresses, timeout parameters, and byte buffers from C.
// 2. Logic: Calls Go safesocket package methods; converts Go slices to memory copies.
// 3. Output: Read byte counts, error codes, and handle IDs returned to C ABI.
//
// KEY PARAMETERS:
// - Create: Creates and registers a socket handle.
// - Read/Write: Performs buffered I/O across registered connection handles.
// =============================================================================

import (
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/Bastien-Antigravity/safe-socket"
	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/transports"
)

const maxTimeoutSeconds = 86400.0 * 365.0 * 10.0

func validateTimeoutSeconds(seconds float64) error {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) {
		return errors.New("invalid timeout: NaN or Inf")
	}
	if seconds < -1 || seconds > maxTimeoutSeconds {
		return fmt.Errorf("invalid timeout seconds: %v", seconds)
	}
	return nil
}

func Create(profileName, address, publicIP, socketType string, autoConnect bool) (int32, error) {
	sock, err := safesocket.Create(profileName, address, publicIP, socketType, autoConnect)
	if err != nil {
		return -1, err
	}
	return Register(sock), nil
}

func CreateWithConfig(profileName, address, publicIP string, handshakeTimeoutMs, deadlineMs, heartbeatIntervalMs int, socketType string, autoConnect bool) (int32, error) {
	if handshakeTimeoutMs < 0 {
		return -1, errors.New("invalid negative handshakeTimeoutMs")
	}
	config := safesocket.SocketConfig{
		PublicIP:          publicIP,
		HandshakeTimeout:  time.Duration(handshakeTimeoutMs) * time.Millisecond,
		Deadline:          time.Duration(deadlineMs) * time.Millisecond,
		HeartbeatInterval: time.Duration(heartbeatIntervalMs) * time.Millisecond,
	}

	sock, err := safesocket.CreateWithConfig(profileName, address, config, socketType, autoConnect)
	if err != nil {
		return -1, err
	}
	return Register(sock), nil
}

func CreateWithTLS(
	profileName, address, publicIP, certFile, keyFile, caFile, tlsMode string,
	verifyClient int,
	handshakeTimeoutMs, deadlineMs, heartbeatIntervalMs int,
	socketType string,
	autoConnect bool,
) (int32, error) {
	if handshakeTimeoutMs < 0 {
		return -1, errors.New("invalid negative handshakeTimeoutMs")
	}
	var verifyPtr *bool
	if verifyClient == 0 {
		v := false
		verifyPtr = &v
	} else if verifyClient > 0 {
		v := true
		verifyPtr = &v
	}
	config := safesocket.SocketConfig{
		PublicIP:          publicIP,
		CertFile:          certFile,
		KeyFile:           keyFile,
		CAFile:            caFile,
		TLSMode:           tlsMode,
		VerifyClient:      verifyPtr,
		HandshakeTimeout:  time.Duration(handshakeTimeoutMs) * time.Millisecond,
		Deadline:          time.Duration(deadlineMs) * time.Millisecond,
		HeartbeatInterval: time.Duration(heartbeatIntervalMs) * time.Millisecond,
	}

	sock, err := safesocket.CreateWithConfig(profileName, address, config, socketType, autoConnect)
	if err != nil {
		return -1, err
	}
	return Register(sock), nil
}

func SetTelemetryEnabled(enabled bool) {
	safesocket.SetTelemetryEnabled(enabled)
}

func Open(handle int32) error {
	val, ok := Get(handle)
	if !ok {
		return errors.New("invalid handle")
	}

	sock, ok := val.(interfaces.Socket)
	if !ok {
		return errors.New("handle is not a socket")
	}

	return sock.Open()
}

func Close(handle int32) error {
	val, ok := Get(handle)
	if !ok {
		return errors.New("invalid handle")
	}

	var err error
	if sock, ok := val.(interfaces.Socket); ok {
		err = sock.Close()
	} else if conn, ok := val.(interfaces.TransportConnection); ok {
		err = conn.Close()
	} else {
		return errors.New("invalid handle type")
	}

	Unregister(handle)
	return err
}

// Write status codes returned by SendEx and SafeSocket_SendEx C ABI.
const (
	WriteStatusOK              int32 = 0
	WriteStatusNotSent         int32 = 1
	WriteStatusDeliveryUnknown int32 = 2
)

func Send(handle int32, data []byte) (int32, error) {
	val, ok := Get(handle)
	if !ok {
		return -1, errors.New("invalid handle")
	}

	if sock, ok := val.(interfaces.Socket); ok {
		err := sock.Send(data)
		if err != nil {
			return -1, err
		}
		return int32(len(data)), nil
	}

	if conn, ok := val.(interfaces.TransportConnection); ok {
		n, err := conn.Write(data)
		if err != nil {
			return -1, err
		}
		return int32(n), nil
	}

	return -1, errors.New("invalid handle type for Send")
}

// SendEx writes data and classifies the exact delivery outcome across the FFI boundary:
//   - WriteStatusOK (0): entire frame accepted by the transport.
//   - WriteStatusNotSent (1): 0 wire bytes left the process before error (safe to reconnect & retry).
//   - WriteStatusDeliveryUnknown (2): >0 wire bytes written before error (unsafe to replay).
func SendEx(handle int32, data []byte) (int32, int32, error) {
	val, ok := Get(handle)
	if !ok {
		return 0, WriteStatusNotSent, errors.New("invalid handle")
	}

	if sock, ok := val.(interfaces.Socket); ok {
		err := sock.Send(data)
		if err != nil {
			if transports.IsDeliveryUnknown(err) {
				var dErr *transports.WriteDeliveryUnknownError
				written := int32(0)
				if errors.As(err, &dErr) && dErr.WireBytesWritten > 0 {
					written = int32(dErr.WireBytesWritten)
				}
				return written, WriteStatusDeliveryUnknown, err
			}
			return 0, WriteStatusNotSent, err
		}
		return int32(len(data)), WriteStatusOK, nil
	}

	if conn, ok := val.(interfaces.TransportConnection); ok {
		n, err := conn.Write(data)
		if err != nil {
			if transports.IsDeliveryUnknown(err) || n > 0 {
				written := int32(n)
				var dErr *transports.WriteDeliveryUnknownError
				if errors.As(err, &dErr) && dErr.WireBytesWritten > 0 {
					written = int32(dErr.WireBytesWritten)
				}
				return written, WriteStatusDeliveryUnknown, err
			}
			return 0, WriteStatusNotSent, err
		}
		if n < len(data) {
			return int32(n), WriteStatusDeliveryUnknown, &transports.WriteDeliveryUnknownError{
				WireBytesWritten: int64(n),
				Err:              io.ErrShortWrite,
			}
		}
		return int32(n), WriteStatusOK, nil
	}

	return 0, WriteStatusNotSent, errors.New("invalid handle type for Send")
}

func Receive(handle int32, maxLength int) ([]byte, error) {
	if maxLength < 0 || maxLength > transports.MaxPayloadSize {
		return nil, fmt.Errorf("invalid receive buffer length: %d", maxLength)
	}

	val, ok := Get(handle)
	if !ok {
		return nil, errors.New("invalid handle")
	}

	if maxLength > 0 {
		if bounded, ok := val.(interfaces.BoundedMessageReader); ok {
			return bounded.ReadMessageBounded(maxLength)
		}
	}

	if sock, ok := val.(interfaces.Socket); ok {
		data, err := sock.Receive()
		if err != nil {
			return nil, err
		}
		if maxLength > 0 && len(data) > maxLength {
			return nil, fmt.Errorf("received message (%d bytes) exceeds buffer capacity (%d bytes)", len(data), maxLength)
		}
		return data, nil
	}

	if conn, ok := val.(interfaces.TransportConnection); ok {
		data, err := conn.ReadMessage()
		if err != nil {
			return nil, err
		}
		if maxLength > 0 && len(data) > maxLength {
			return nil, fmt.Errorf("received message (%d bytes) exceeds buffer capacity (%d bytes)", len(data), maxLength)
		}
		return data, nil
	}

	return nil, errors.New("invalid handle type for Receive")
}

func ReceiveAlloc(handle int32) ([]byte, error) {
	return Receive(handle, transports.MaxPayloadSize)
}

func Listen(handle int32) error {
	val, ok := Get(handle)
	if !ok {
		return errors.New("invalid handle")
	}

	sock, ok := val.(interfaces.Socket)
	if !ok {
		return errors.New("handle is not a socket")
	}

	return sock.Listen()
}

func Accept(handle int32) (int32, error) {
	val, ok := Get(handle)
	if !ok {
		return -1, errors.New("invalid handle")
	}

	sock, ok := val.(interfaces.Socket)
	if !ok {
		return -1, errors.New("handle is not a socket")
	}

	conn, err := sock.Accept()
	if err != nil {
		return -1, err
	}

	return Register(conn), nil
}

func SetIdleTimeout(handle int32, seconds float64) error {
	if err := validateTimeoutSeconds(seconds); err != nil {
		return err
	}
	val, ok := Get(handle)
	if !ok {
		return errors.New("invalid handle")
	}

	timeout := time.Duration(seconds * float64(time.Second))

	if sock, ok := val.(interfaces.Socket); ok {
		return sock.SetIdleTimeout(timeout)
	}

	if conn, ok := val.(interfaces.TransportConnection); ok {
		return conn.SetIdleTimeout(timeout)
	}

	return errors.New("invalid handle type for SetIdleTimeout")
}

func SetDeadline(handle int32, seconds float64) error {
	if err := validateTimeoutSeconds(seconds); err != nil {
		return err
	}
	val, ok := Get(handle)
	if !ok {
		return errors.New("invalid handle")
	}

	var deadline time.Time
	if seconds > 0 {
		deadline = time.Now().Add(time.Duration(seconds * float64(time.Second)))
	}

	if sock, ok := val.(interfaces.Socket); ok {
		return sock.SetDeadline(deadline)
	}

	if conn, ok := val.(interfaces.TransportConnection); ok {
		return conn.SetDeadline(deadline)
	}

	return errors.New("invalid handle type for SetDeadline")
}
