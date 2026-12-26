package utils

// =============================================================================
// ESSENTIAL PROCESS:
// Detects whether an IP address or hostname belongs to the local host machine,
// enabling automatic optimization from network TCP to shared memory transport.
//
// DATA FLOW:
// 1. Input: Hostname or IP address string.
// 2. Logic: Caches local network interfaces and compares candidate IPs with cached set.
// 3. Output: Boolean flag indicating whether the address is local to the machine.
//
// KEY PARAMETERS:
// - MachineDetector: Cached detector struct with TTL-governed network interface refreshes.
// =============================================================================

import (
	"net"
	"os"
	"strings"
	"sync"
	"time"
)

// MachineDetector determines whether an address (IP or hostname) resolves to the local machine
// or requires cross-machine communication.
type MachineDetector struct {
	mu           sync.RWMutex
	localIPs     map[string]bool
	hostname     string
	lastResolved time.Time
	ttl          time.Duration
}

var (
	defaultDetector *MachineDetector
	detectorOnce    sync.Once
)

// GetMachineDetector returns the singleton MachineDetector instance.
func GetMachineDetector() *MachineDetector {
	detectorOnce.Do(func() {
		defaultDetector = &MachineDetector{
			localIPs: make(map[string]bool),
			ttl:      30 * time.Second, // Refresh dynamic NIC interfaces periodically
		}
		defaultDetector.refresh()
	})
	return defaultDetector
}

func (d *MachineDetector) refresh() {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.localIPs = make(map[string]bool)

	// Standard local addresses
	d.localIPs["127.0.0.1"] = true
	d.localIPs["127.0.0.2"] = true
	d.localIPs["::1"] = true
	d.localIPs["0.0.0.0"] = true
	d.localIPs["localhost"] = true

	// Hostname resolution
	if host, err := os.Hostname(); err == nil {
		d.hostname = strings.ToLower(host)
		d.localIPs[d.hostname] = true
	}

	// Enumerate all active network interface addresses on this machine
	addrs, err := net.InterfaceAddrs()
	if err == nil {
		for _, addr := range addrs {
			if ipNet, ok := addr.(*net.IPNet); ok {
				d.localIPs[ipNet.IP.String()] = true
			}
		}
	}

	d.lastResolved = time.Now()
}

// Hostname returns the 30s-TTL cached OS hostname without invoking os.Hostname()
// on every handshake, refreshing automatically alongside NIC interfaces.
func (d *MachineDetector) Hostname() string {
	if d == nil {
		host, _ := os.Hostname()
		return host
	}
	d.mu.RLock()
	if time.Since(d.lastResolved) > d.ttl {
		d.mu.RUnlock()
		d.refresh()
		d.mu.RLock()
	}
	host := d.hostname
	d.mu.RUnlock()
	if host != "" {
		return host
	}
	host, _ = os.Hostname()
	return host
}

// -----------------------------------------------------------------------------

// IsLocalAddress checks if an address ("IP:Port", "host:Port", or "IP") belongs to the local machine.
func (d *MachineDetector) IsLocalAddress(address string) bool {
	if d == nil {
		return false
	}
	cleanAddr := strings.TrimSpace(address)
	if cleanAddr == "" {
		return true
	}

	// Strip port if present
	host, _, err := net.SplitHostPort(cleanAddr)
	if err != nil {
		host = cleanAddr
	}
	host = strings.TrimSpace(strings.ToLower(host))

	// Fast-path for loopbacks
	if strings.HasPrefix(host, "127.") || host == "::1" || host == "localhost" || host == "0.0.0.0" {
		return true
	}

	// Check cached local IPs
	d.mu.RLock()
	if time.Since(d.lastResolved) > d.ttl {
		d.mu.RUnlock()
		d.refresh()
		d.mu.RLock()
	}
	isLocal := d.localIPs[host]
	d.mu.RUnlock()

	if isLocal {
		return true
	}

	// Only perform live DNS lookup for hostnames (e.g. Docker aliases, mDNS);
	// raw IP literals were already verified against d.localIPs above.
	if net.ParseIP(host) == nil {
		if ips, err := net.LookupIP(host); err == nil {
			d.mu.RLock()
			defer d.mu.RUnlock()
			for _, ip := range ips {
				if d.localIPs[ip.String()] {
					return true
				}
			}
		}
	}

	return false
}
