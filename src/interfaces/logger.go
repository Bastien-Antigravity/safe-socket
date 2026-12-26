package interfaces

// =============================================================================
// ESSENTIAL PROCESS:
// Exposes the canonical 11-level non-owning Logger contract and zero-allocation
// EnsureSafeLogger guard from models, decoupling safe-socket from concrete backends.
//
// DATA FLOW:
// 1. Input: Optional caller-supplied Logger implementation (flexible-logger, unilog, etc.).
// 2. Logic: Re-exports models.Logger and models.NoOpLogger via Go type aliases.
// 3. Output: Drop-in compatible interfaces.Logger contract across the fleet.
//
// KEY PARAMETERS:
// - Logger: Alias for models.Logger (11 canonical variadic log levels, no Close()).
// - EnsureSafeLogger: Nil-safe singleton wrapper returning NoOpLogger when nil.
// =============================================================================

import (
	"github.com/Bastien-Antigravity/safe-socket/src/models"
)

// -----------------------------------------------------------------------------

// Logger is the main 11-level non-owning interface for safe-socket logging.
type Logger = models.Logger

// NoOpLogger is a silent discard logger conforming to interfaces.Logger.
type NoOpLogger = models.NoOpLogger

// -----------------------------------------------------------------------------

// EnsureSafeLogger returns a zero-allocation NoOpLogger singleton if l is nil.
func EnsureSafeLogger(l Logger) Logger {
	return models.EnsureSafeLogger(l)
}
