package utils

// =============================================================================
// ESSENTIAL PROCESS:
// Resolves default X.509 TLS/mTLS credential paths on the cold path and extracts
// verified peer identities (CommonName and SPIFFE URI SAN service accounts) from
// completed TLS handshakes for cryptographic HelloMsg identity binding.
// Failure Policy: Missing optional auto-discovered files are skipped cleanly;
// callers fail fast when required TLS credentials are absent.
//
// DATA FLOW:
// 1. Input: Service identity slug, SocketConfig, and tls.ConnectionState.
// 2. Logic: Resolves TLSMode and cert/key/CA files from explicit config, env vars,
//    BASTIEN_TLS_DIR, or /etc/bastien/tls, and matches verified X.509 identities.
// 3. Output: Populated SocketConfig TLS paths and verified identity slices.
//
// KEY PARAMETERS:
// - NormalizeTLSMode: Canonicalizes explicit or BASTIEN_TLS_MODE policies.
// - ResolveDefaultTLSFiles: Populates missing CA/Cert/Key paths once at boot.
// - ExtractVerifiedCertIdentities / MatchesVerifiedIdentity: mTLS identity guard.
// =============================================================================

import (
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bastien-Antigravity/safe-socket/src/models"
)

const defaultSystemTLSDir = "/etc/bastien/tls"

var (
	// ErrTLSCredentialsRequired is returned when a non-local connection lacks required TLS credentials.
	ErrTLSCredentialsRequired = errors.New("TLS credentials required for non-local connection")
	// ErrInvalidTLSMode is returned when an unrecognized TLS policy mode is supplied.
	ErrInvalidTLSMode = errors.New("invalid TLS mode")
)

// -----------------------------------------------------------------------------

// NormalizeTLSMode canonicalizes a TLS policy string, falling back to BASTIEN_TLS_MODE or "auto".
func NormalizeTLSMode(mode string) string {
	normalized := strings.ToLower(strings.TrimSpace(mode))
	if normalized == "" {
		normalized = strings.ToLower(strings.TrimSpace(os.Getenv("BASTIEN_TLS_MODE")))
	}
	if normalized == "" {
		return "auto"
	}
	return normalized
}

// -----------------------------------------------------------------------------

// ValidateTLSMode canonicalizes and strictly validates a TLS policy mode on the cold path.
// Accepted modes: "auto", "remote_only", "strict", "required", "disabled" (empty defaults to "auto").
func ValidateTLSMode(mode string) (string, error) {
	normalized := NormalizeTLSMode(mode)
	switch normalized {
	case "auto", "remote_only", "strict", "required", "disabled":
		return normalized, nil
	default:
		return "", fmt.Errorf("%w: %q (expected auto, remote_only, strict, required, or disabled)", ErrInvalidTLSMode, mode)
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

// ResolveDefaultTLSFiles populates missing TLS file paths in SocketConfig on the cold path.
// Precedence: explicit SocketConfig -> BASTIEN_TLS_{CA,CERT,KEY} -> $BASTIEN_TLS_DIR -> /etc/bastien/tls.
// Intentionally excludes ~/.bastien/tls so developer host artifacts never leak into Zone-1 unit tests.
func ResolveDefaultTLSFiles(identity string, cfg *models.SocketConfig) {
	if cfg == nil {
		return
	}

	if strings.TrimSpace(cfg.CAFile) == "" {
		if envCA := strings.TrimSpace(os.Getenv("BASTIEN_TLS_CA")); envCA != "" {
			cfg.CAFile = envCA
		}
	}
	if strings.TrimSpace(cfg.CertFile) == "" {
		if envCert := strings.TrimSpace(os.Getenv("BASTIEN_TLS_CERT")); envCert != "" {
			cfg.CertFile = envCert
		}
	}
	if strings.TrimSpace(cfg.KeyFile) == "" {
		if envKey := strings.TrimSpace(os.Getenv("BASTIEN_TLS_KEY")); envKey != "" {
			cfg.KeyFile = envKey
		}
	}

	candidateDirs := make([]string, 0, 2)
	if envDir := strings.TrimSpace(os.Getenv("BASTIEN_TLS_DIR")); envDir != "" {
		candidateDirs = append(candidateDirs, envDir)
	}
	candidateDirs = append(candidateDirs, defaultSystemTLSDir)

	slug := NormalizeServiceSlug(identity)
	for _, dir := range candidateDirs {
		if strings.TrimSpace(cfg.CAFile) == "" {
			caCandidate := filepath.Join(dir, "ca.crt")
			if FileExists(caCandidate) {
				cfg.CAFile = caCandidate
			}
		}
		if slug != "" && strings.TrimSpace(cfg.CertFile) == "" && strings.TrimSpace(cfg.KeyFile) == "" {
			certCandidate := filepath.Join(dir, slug+".crt")
			keyCandidate := filepath.Join(dir, slug+".key")
			if FileExists(certCandidate) && FileExists(keyCandidate) {
				cfg.CertFile = certCandidate
				cfg.KeyFile = keyCandidate
			}
		}
	}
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
