package models

// =============================================================================
// ESSENTIAL PROCESS:
// Defines the canonical 11-level Printf-style non-owning Logger contract for
// safe-socket components, structurally compatible with flexible-logger,
// universal-logger, distributed-config, and microservice-toolbox loggers.
//
// DATA FLOW:
// 1. Input: Formatted diagnostic, lifecycle, and security log calls across 11 levels.
// 2. Logic: Dispatches to the injected logger or a zero-alloc NoOpLogger singleton.
// 3. Output: Structured logs emitted by the caller's logger without closing or owning it.
//
// KEY PARAMETERS:
// - Logger: Non-owning 11-level variadic logging contract (Debug..Critical).
// - EnsureSafeLogger: Zero-allocation nil-safe guard returning defaultNoOpLogger.
// =============================================================================

// -----------------------------------------------------------------------------

// Logger is the canonical 11-level Printf-style logging contract matching
// flexible-logger, universal-logger, distributed-config, and microservice-toolbox.
// It intentionally omits Close() because safe-socket borrows—never owns—the logger.
type Logger interface {
	Debug(format string, args ...any)
	Stream(format string, args ...any)
	Info(format string, args ...any)
	Logon(format string, args ...any)
	Logout(format string, args ...any)
	Trade(format string, args ...any)
	Schedule(format string, args ...any)
	Report(format string, args ...any)
	Warning(format string, args ...any)
	Error(format string, args ...any)
	Critical(format string, args ...any)
}

// -----------------------------------------------------------------------------

var defaultNoOpLogger Logger = &NoOpLogger{}

// EnsureSafeLogger returns a zero-allocation NoOpLogger singleton when l is nil,
// eliminating nil-pointer checks on cold-path logging sites across safe-socket.
func EnsureSafeLogger(l Logger) Logger {
	if l == nil {
		return defaultNoOpLogger
	}
	return l
}

// -----------------------------------------------------------------------------

// NoOpLogger is a silent discard logger conforming to all 11 canonical levels.
type NoOpLogger struct{}

func (n *NoOpLogger) Debug(string, ...any)    {}
func (n *NoOpLogger) Stream(string, ...any)   {}
func (n *NoOpLogger) Info(string, ...any)     {}
func (n *NoOpLogger) Logon(string, ...any)    {}
func (n *NoOpLogger) Logout(string, ...any)   {}
func (n *NoOpLogger) Trade(string, ...any)    {}
func (n *NoOpLogger) Schedule(string, ...any) {}
func (n *NoOpLogger) Report(string, ...any)   {}
func (n *NoOpLogger) Warning(string, ...any)  {}
func (n *NoOpLogger) Error(string, ...any)    {}
func (n *NoOpLogger) Critical(string, ...any) {}
