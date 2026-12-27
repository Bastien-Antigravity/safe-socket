package models

// =============================================================================
// ESSENTIAL PROCESS:
// Computes transport- and deployment-mode-aware hybrid idle timeouts and adaptive
// 2.5x heartbeat intervals for safe-socket connections:
// - SHM (Shared Memory): Infinite wait (Deadline=0, Heartbeat=0) with zero frame overhead.
// - UDP (Datagrams): Short datagram deadline (5s, Heartbeat=0).
// - TCP/TLS in Local Native Mode: Server=10m, Client=60s (auto 24s heartbeat).
// - TCP/TLS in Docker/Bridge Mode: Server=3m, Client=30s (auto 12s heartbeat to
//   keep NAT/conntrack state warm and reap crashed containers rapidly).
//
// DATA FLOW:
// 1. Input: Profile/transport name, socket role ("client"|"server"), and Docker mode flag.
// 2. Logic: Selects optimal bounded or infinite timeout profile for the transport & mode.
// 3. Output: Configured SocketConfig with Deadline and 2.5x HeartbeatInterval.
//
// KEY PARAMETERS:
// - profileName: Socket profile identifier ("tcp", "tcp-hello", "tls-hello", "shm", "udp").
// - socketRole: Connection role ("client" or "server").
// - isDocker: True when executing inside a containerized/bridge network (DOCKER_ENV=true).
// =============================================================================

import (
	"os"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------

const (
	// LocalTCPServerIdleTimeout bounds zombie sockets on native loopback hosts.
	LocalTCPServerIdleTimeout = 10 * time.Minute
	// LocalTCPClientIdleTimeout drives a 24s (60s / 2.5) client heartbeat on native loopback hosts.
	LocalTCPClientIdleTimeout = 60 * time.Second
	// LocalTCPClientHeartbeat satisfies the 2.5x safety ratio for LocalTCPClientIdleTimeout.
	LocalTCPClientHeartbeat = 24 * time.Second
	// LocalTCPKeepAlivePeriod sets the OS TCP keepalive interval on native local hosts.
	LocalTCPKeepAlivePeriod = 30 * time.Second

	// DockerTCPServerIdleTimeout reaps crashed container peers rapidly across Docker bridges/overlays.
	DockerTCPServerIdleTimeout = 3 * time.Minute
	// DockerTCPClientIdleTimeout drives a 12s (30s / 2.5) client heartbeat to prevent conntrack eviction.
	DockerTCPClientIdleTimeout = 30 * time.Second
	// DockerTCPClientHeartbeat satisfies the 2.5x safety ratio for DockerTCPClientIdleTimeout.
	DockerTCPClientHeartbeat = 12 * time.Second
	// DockerTCPKeepAlivePeriod sets the OS TCP keepalive interval inside Docker/multi-host bridges.
	DockerTCPKeepAlivePeriod = 15 * time.Second

	// DefaultUDPIdleTimeout bounds single-datagram UDP socket reads/writes.
	DefaultUDPIdleTimeout = 5 * time.Second

	// DefaultServerShutdownTimeout bounds graceful connection draining on SocketServer.Close.
	DefaultServerShutdownTimeout = 5 * time.Second

	// DefaultNetworkConnectTimeout is the fallback TCP/TLS dial timeout when profile timeout is 0.
	DefaultNetworkConnectTimeout = 5 * time.Second

	// MinHeartbeatThresholdNetwork disables automatic heartbeats below 300ms on network links.
	MinHeartbeatThresholdNetwork = 300 * time.Millisecond
	// MinHeartbeatThresholdLocal disables automatic heartbeats below 150ms on local loopback links.
	MinHeartbeatThresholdLocal = 150 * time.Millisecond
	// MinHeartbeatThresholdSHM disables automatic heartbeats below 50ms on shared memory links.
	MinHeartbeatThresholdSHM = 50 * time.Millisecond
)

// -----------------------------------------------------------------------------

// ResolvedSocketConfig holds the single authoritative runtime timeout and heartbeat
// configuration derived from SocketProfile, SocketConfig, and deployment environment.
type ResolvedSocketConfig struct {
	ConnectTimeout          time.Duration
	HandshakeTimeout        time.Duration
	IdleTimeout             time.Duration
	HeartbeatInterval       time.Duration
	MinHeartbeatThreshold   time.Duration
	KeepAlivePeriod         time.Duration
	ShutdownTimeout         time.Duration
	DisableTimeout          bool
	AdjustedUnsafeHeartbeat bool
	RequestedHeartbeat      time.Duration
}

// -----------------------------------------------------------------------------

// ResolveRuntimeConfig consolidates connect, handshake, idle, heartbeat, threshold, and
// shutdown timeout rules into one pure, deterministic resolution operation shared by
// factory, SocketClient, and SocketServer.
func ResolveRuntimeConfig(
	transportName string,
	socketRole string,
	profileConnectTimeoutMs int,
	isLocal bool,
	isDocker bool,
	cfg SocketConfig,
) ResolvedSocketConfig {
	lowerTransport := strings.ToLower(strings.TrimSpace(transportName))
	isServer := strings.EqualFold(strings.TrimSpace(socketRole), "server")
	isShm := isShmTransportName(lowerTransport)
	isUDP := strings.HasPrefix(lowerTransport, "udp")

	connectTimeout := time.Duration(profileConnectTimeoutMs) * time.Millisecond
	if connectTimeout <= 0 {
		connectTimeout = DefaultNetworkConnectTimeout
	}

	handshakeTimeout := time.Duration(profileConnectTimeoutMs) * time.Millisecond
	if cfg.HandshakeTimeout > 0 {
		handshakeTimeout = cfg.HandshakeTimeout
	}

	var idleTimeout time.Duration
	disableTimeout := cfg.DisableTimeout || cfg.Deadline < 0
	if disableTimeout {
		idleTimeout = 0
	} else if cfg.Deadline > 0 {
		idleTimeout = cfg.Deadline
	} else {
		defaultDeadline, _ := ResolveHybridTimeouts(lowerTransport, socketRole, isDocker)
		idleTimeout = defaultDeadline
		if defaultDeadline == 0 {
			disableTimeout = true
		}
	}

	keepAlivePeriod := time.Duration(0)
	if !isShm && !isUDP {
		if isDocker {
			keepAlivePeriod = DockerTCPKeepAlivePeriod
		} else {
			keepAlivePeriod = LocalTCPKeepAlivePeriod
		}
	}

	threshold := MinHeartbeatThresholdNetwork
	if isShm {
		threshold = MinHeartbeatThresholdSHM
	} else if isLocal {
		threshold = MinHeartbeatThresholdLocal
	}

	heartbeatInterval := cfg.HeartbeatInterval
	requestedHB := heartbeatInterval
	adjustedUnsafe := false

	if isUDP || idleTimeout == 0 || disableTimeout {
		heartbeatInterval = 0
	} else if isServer {
		if heartbeatInterval <= 0 {
			heartbeatInterval = 0
		} else if float64(heartbeatInterval)*2.5 > float64(idleTimeout) {
			heartbeatInterval = time.Duration(float64(idleTimeout) / 2.5)
			adjustedUnsafe = true
		}
		if heartbeatInterval > 0 && idleTimeout < threshold {
			heartbeatInterval = 0
		}
	} else {
		if heartbeatInterval < 0 {
			heartbeatInterval = 0
		} else if heartbeatInterval == 0 {
			if idleTimeout < threshold {
				heartbeatInterval = 0
			} else {
				heartbeatInterval = time.Duration(float64(idleTimeout) / 2.5)
			}
		} else if float64(heartbeatInterval)*2.5 > float64(idleTimeout) {
			heartbeatInterval = time.Duration(float64(idleTimeout) / 2.5)
			adjustedUnsafe = true
		}
		if heartbeatInterval > 0 && idleTimeout < threshold {
			heartbeatInterval = 0
			adjustedUnsafe = false
		}
	}

	shutdownTimeout := cfg.ShutdownTimeout
	if shutdownTimeout < 0 {
		shutdownTimeout = 0
	} else if shutdownTimeout == 0 {
		if cfg.Deadline > 0 && cfg.Deadline < DefaultServerShutdownTimeout {
			shutdownTimeout = cfg.Deadline
		} else {
			shutdownTimeout = DefaultServerShutdownTimeout
		}
	}

	return ResolvedSocketConfig{
		ConnectTimeout:          connectTimeout,
		HandshakeTimeout:        handshakeTimeout,
		IdleTimeout:             idleTimeout,
		HeartbeatInterval:       heartbeatInterval,
		MinHeartbeatThreshold:   threshold,
		KeepAlivePeriod:         keepAlivePeriod,
		ShutdownTimeout:         shutdownTimeout,
		DisableTimeout:          idleTimeout == 0,
		AdjustedUnsafeHeartbeat: adjustedUnsafe,
		RequestedHeartbeat:      requestedHB,
	}
}

// -----------------------------------------------------------------------------

func isShmTransportName(lower string) bool {
	return strings.HasPrefix(lower, "shm") || strings.Contains(lower, "sharedmemory")
}

// -----------------------------------------------------------------------------

// IsDockerRuntime detects containerized execution strictly from DOCKER_ENV=true.
func IsDockerRuntime() bool {
	return os.Getenv("DOCKER_ENV") == "true"
}

// -----------------------------------------------------------------------------

// ResolveIsDocker returns the explicit SocketConfig.IsDocker override when provided,
// otherwise falling back to IsDockerRuntime().
func ResolveIsDocker(cfg SocketConfig) bool {
	if cfg.IsDocker != nil {
		return *cfg.IsDocker
	}
	return IsDockerRuntime()
}

// -----------------------------------------------------------------------------

// ResolveHybridTimeouts returns the optimal (Deadline, HeartbeatInterval) pair for a given
// profile/transport name, socket role ("client" or "server"), and deployment mode (isDocker).
func ResolveHybridTimeouts(profileName string, socketRole string, isDocker bool) (time.Duration, time.Duration) {
	lowerProfile := strings.ToLower(strings.TrimSpace(profileName))
	isServer := strings.EqualFold(strings.TrimSpace(socketRole), "server")

	// 1. Shared Memory (SHM): zero kernel TCP half-open hazard -> pure infinite wait (0 overhead)
	if isShmTransportName(lowerProfile) {
		return 0, 0
	}

	// 2. Unreliable/Reliable Datagrams (UDP): bounded datagram timeout, zero background heartbeats
	if strings.HasPrefix(lowerProfile, "udp") {
		return DefaultUDPIdleTimeout, 0
	}

	// 3. Framed TCP / TLS persistent streams: mode-aware bounded timeout + 2.5x client heartbeat
	if isDocker {
		if isServer {
			return DockerTCPServerIdleTimeout, 0
		}
		return DockerTCPClientIdleTimeout, DockerTCPClientHeartbeat
	}

	if isServer {
		return LocalTCPServerIdleTimeout, 0
	}
	return LocalTCPClientIdleTimeout, LocalTCPClientHeartbeat
}

// -----------------------------------------------------------------------------

// NewHybridSocketConfig constructs a SocketConfig pre-populated with hybrid transport/mode timeouts.
func NewHybridSocketConfig(profileName string, socketRole string, publicIP string, isDocker bool) SocketConfig {
	deadline, heartbeat := ResolveHybridTimeouts(profileName, socketRole, isDocker)
	return SocketConfig{
		PublicIP:          publicIP,
		Deadline:          deadline,
		DisableTimeout:    deadline == 0,
		HeartbeatInterval: heartbeat,
	}
}
