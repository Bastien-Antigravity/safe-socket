package utils

// =============================================================================
// ESSENTIAL PROCESS:
// Validates cold-path TLS enforcement policies and extracts verified peer X.509
// identities (CommonName and SPIFFE URI SAN service accounts) from completed
// TLS handshakes for cryptographic HelloMsg identity binding.
// Failure Policy: Fail-fast on unknown TLS policy strings; TLS credential file
// paths are injected strictly via SocketConfig (zero hidden env-var or host-path
// fallbacks at Tier 0).
//
// DATA FLOW:
// 1. Input: Explicit SocketConfig.TLSMode, service identity slugs, and tls.ConnectionState.
// 2. Logic: Canonicalizes and validates TLSMode, checks file existence, and extracts
//    verified X.509 CN / SPIFFE service-account identities.
// 3. Output: Validated TLSMode strings and verified identity slices.
//
// KEY PARAMETERS:
// - NormalizeTLSMode / ValidateTLSMode: Canonicalizes explicit TLS policy strings.
// - ExtractVerifiedCertIdentities / MatchesVerifiedIdentity: mTLS identity guard.
// =============================================================================

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"
)

var (
	// ErrTLSCredentialsRequired is returned when a non-local connection lacks required TLS credentials.
	ErrTLSCredentialsRequired = errors.New("TLS credentials required for non-local connection")
	// ErrInvalidTLSMode is returned when an unrecognized TLS policy mode is supplied.
	ErrInvalidTLSMode = errors.New("invalid TLS mode")
)

// -----------------------------------------------------------------------------

// NormalizeTLSMode canonicalizes an explicit TLS policy string from SocketConfig,
// defaulting empty strings to "auto" and normalizing "local_plaintext" to "remote_only"
// for parity with microservice-toolbox.
func NormalizeTLSMode(mode string) string {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	switch normalized {
	case "":
		return "auto"
	case "local_plaintext":
		return "remote_only"
	default:
		return normalized
	}
}

// -----------------------------------------------------------------------------

// ValidateTLSMode canonicalizes and strictly validates a TLS policy mode on the cold path.
// Accepted modes: "auto", "local_plaintext", "remote_only", "strict", "required", "disabled"
// (empty defaults to "auto").
func ValidateTLSMode(mode string) (string, error) {
	normalized := NormalizeTLSMode(mode)
	switch normalized {
	case "auto", "remote_only", "strict", "required", "disabled":
		return normalized, nil
	default:
		return "", fmt.Errorf("%w: %q (expected auto, local_plaintext, remote_only, strict, required, or disabled)", ErrInvalidTLSMode, mode)
	}
}

// -----------------------------------------------------------------------------

// NormalizeServiceSlug converts a service identity into its canonical lowercase hyphenated slug.
func NormalizeServiceSlug(identity string) string {
	cleaned := strings.ToLower(strings.TrimSpace(identity))
	if cleaned == "" {
		return ""
	}
	if idx := strings.LastIndex(cleaned, ":"); idx >= 0 && idx+1 < len(cleaned) {
		cleaned = cleaned[idx+1:]
	}
	cleaned = strings.ReplaceAll(cleaned, "_", "-")
	switch cleaned {
	case "tcpclient-generic", "tcpserver-generic", "tlsclient-generic", "tlsserver-generic", "tcpraw-generic", "tlsraw-generic", "autoserver-generic":
		return ""
	}
	return cleaned
}

// -----------------------------------------------------------------------------

// FileExists reports whether path resolves to an existing regular (non-directory) file on disk.
func FileExists(path string) bool {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return false
	}
	info, err := os.Stat(trimmed)
	return err == nil && !info.IsDir()
}

// -----------------------------------------------------------------------------

// ExtractVerifiedCertIdentities extracts normalized lowercase CommonName and SPIFFE
// service account identifiers (spiffe://.../sa/<service>/...) from the verified leaf peer cert.
func ExtractVerifiedCertIdentities(state tls.ConnectionState) []string {
	if len(state.PeerCertificates) == 0 {
		return nil
	}
	leaf := state.PeerCertificates[0]
	if leaf == nil {
		return nil
	}

	seen := make(map[string]struct{}, 4)
	out := make([]string, 0, 4)
	addIdentity := func(raw string) {
		norm := NormalizeServiceSlug(raw)
		if norm == "" {
			return
		}
		if _, exists := seen[norm]; !exists {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}

	if cn := strings.TrimSpace(leaf.Subject.CommonName); cn != "" {
		addIdentity(cn)
	}
	for _, uri := range leaf.URIs {
		if uri == nil || !strings.EqualFold(uri.Scheme, "spiffe") {
			continue
		}
		if sa := extractSPIFFEServiceAccount(uri.Path); sa != "" {
			addIdentity(sa)
		}
	}

	return out
}

// -----------------------------------------------------------------------------

func extractSPIFFEServiceAccount(path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == "sa" && strings.TrimSpace(parts[i+1]) != "" {
			return parts[i+1]
		}
	}
	return ""
}

// -----------------------------------------------------------------------------

// MatchesVerifiedIdentity checks whether a claimed HelloMsg FromName matches any verified
// certificate identity after normalizing '-' and '_' separators.
func MatchesVerifiedIdentity(claimedFromName string, verified []string) bool {
	claimed := NormalizeServiceSlug(claimedFromName)
	if claimed == "" || len(verified) == 0 {
		return false
	}
	for _, candidate := range verified {
		if claimed == NormalizeServiceSlug(candidate) {
			return true
		}
	}
	return false
}
