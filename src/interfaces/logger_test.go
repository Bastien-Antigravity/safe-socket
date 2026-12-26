package interfaces_test

// =============================================================================
// ESSENTIAL PROCESS:
// Unit tests for the 11-level non-owning Logger contract, zero-allocation
// EnsureSafeLogger singleton, and SocketConfig drop-in logger injection.
//
// DATA FLOW:
// 1. Input: Nil and custom 11-level variadic Logger implementations.
// 2. Logic: Verifies all 11 canonical severity methods, singleton reuse, and
//    lifecycle isolation (safe-socket never closes or owns caller loggers).
// 3. Output: Deterministic Zone-1 unit test assertions.
//
// KEY PARAMETERS:
// - Logger: 11-level Printf-style non-owning interface in interfaces/models.
// =============================================================================

import (
	"fmt"
	"sync"
	"testing"

	"github.com/Bastien-Antigravity/safe-socket/src/facade"
	"github.com/Bastien-Antigravity/safe-socket/src/interfaces"
	"github.com/Bastien-Antigravity/safe-socket/src/models"
	"github.com/Bastien-Antigravity/safe-socket/src/profiles"
)

// -----------------------------------------------------------------------------

type recordingLogger struct {
	mu      sync.Mutex
	entries []string
	closed  bool
}

func (r *recordingLogger) record(level, format string, args ...any) {
	r.mu.Lock()
	r.entries = append(r.entries, level+":"+fmt.Sprintf(format, args...))
	r.mu.Unlock()
}

func (r *recordingLogger) Debug(format string, args ...any)    { r.record("DEBUG", format, args...) }
func (r *recordingLogger) Stream(format string, args ...any)   { r.record("STREAM", format, args...) }
func (r *recordingLogger) Info(format string, args ...any)     { r.record("INFO", format, args...) }
func (r *recordingLogger) Logon(format string, args ...any)    { r.record("LOGON", format, args...) }
func (r *recordingLogger) Logout(format string, args ...any)   { r.record("LOGOUT", format, args...) }
func (r *recordingLogger) Trade(format string, args ...any)    { r.record("TRADE", format, args...) }
func (r *recordingLogger) Schedule(format string, args ...any) { r.record("SCHEDULE", format, args...) }
func (r *recordingLogger) Report(format string, args ...any)   { r.record("REPORT", format, args...) }
func (r *recordingLogger) Warning(format string, args ...any)  { r.record("WARNING", format, args...) }
func (r *recordingLogger) Error(format string, args ...any)    { r.record("ERROR", format, args...) }
func (r *recordingLogger) Critical(format string, args ...any) { r.record("CRITICAL", format, args...) }
func (r *recordingLogger) Close()                              { r.mu.Lock(); r.closed = true; r.mu.Unlock() }

// -----------------------------------------------------------------------------

func TestEnsureSafeLogger_NormalFallback(t *testing.T) {
	l1 := interfaces.EnsureSafeLogger(nil)
	l2 := interfaces.EnsureSafeLogger(nil)
	if l1 == nil {
		t.Fatal("expected non-nil logger from EnsureSafeLogger")
	}
	if l1 != l2 {
		t.Fatal("expected EnsureSafeLogger(nil) to return shared singleton NoOpLogger")
	}

	// Calling all 11 canonical methods on NoOpLogger must not panic
	l1.Debug("debug %d", 1)
	l1.Stream("stream %d", 2)
	l1.Info("info %d", 3)
	l1.Logon("logon %d", 4)
	l1.Logout("logout %d", 5)
	l1.Trade("trade %d", 6)
	l1.Schedule("schedule %d", 7)
	l1.Report("report %d", 8)
	l1.Warning("warning %d", 9)
	l1.Error("error %d", 10)
	l1.Critical("critical %d", 11)
}

// -----------------------------------------------------------------------------

func TestEnsureSafeLogger_All11CanonicalLevelsVariadic(t *testing.T) {
	spy := &recordingLogger{}
	var iface interfaces.Logger = interfaces.EnsureSafeLogger(spy)

	iface.Debug("d=%d", 1)
	iface.Stream("s=%d", 2)
	iface.Info("i=%d", 3)
	iface.Logon("li=%d", 4)
	iface.Logout("lo=%d", 5)
	iface.Trade("t=%d", 6)
	iface.Schedule("sc=%d", 7)
	iface.Report("r=%d", 8)
	iface.Warning("w=%d", 9)
	iface.Error("e=%d", 10)
	iface.Critical("c=%d", 11)

	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.entries) != 11 {
		t.Fatalf("expected 11 canonical log entries, got %d: %v", len(spy.entries), spy.entries)
	}
	if spy.entries[0] != "DEBUG:d=1" || spy.entries[3] != "LOGON:li=4" || spy.entries[10] != "CRITICAL:c=11" {
		t.Fatalf("unexpected formatted entries: %v", spy.entries)
	}
}

// -----------------------------------------------------------------------------

func TestSocketConfig_DropInLoggerNoCloseMixedConcern(t *testing.T) {
	spy := &recordingLogger{}
	cfg := models.SocketConfig{Logger: spy}

	srv := facade.NewSocketServer(profiles.NewTcpHelloServerProfile("dropin-srv", "127.0.0.1:0", 200), cfg)
	cli := facade.NewSocketClient(profiles.NewTcpHelloClientProfile("dropin-cli", "127.0.0.1:1", 200), cfg)

	if srv.Logger != spy || cli.Logger != spy {
		t.Fatal("expected SocketConfig.Logger to be wired directly without wrapper adapters")
	}

	_ = cli.Close()
	_ = srv.Close()

	spy.mu.Lock()
	wasClosed := spy.closed
	spy.mu.Unlock()
	if wasClosed {
		t.Fatal("safe-socket must never close a caller-owned injected logger")
	}
}
