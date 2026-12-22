package log

import (
	"testing"
)

// TestNewLogger_BothModesProduceWorkingLoggers exercises NewLogger's real branch (debug ->
// zap.NewDevelopment, else zap.NewProduction) and confirms every Logger method can be called
// without panicking, regardless of which zap config was selected.
func TestNewLogger_BothModesProduceWorkingLoggers(t *testing.T) {
	for _, debug := range []bool{true, false} {
		l := NewLogger(debug)
		if l == nil {
			t.Fatalf("NewLogger(%v) returned nil", debug)
		}

		l.Debug("debug msg", String("k", "v"))
		l.Info("info msg", Int("n", 1))
		l.Warn("warn msg", Bool("b", true))
		l.Error("error msg", Err(nil))
	}
}

func TestFieldConstructors(_ *testing.T) {
	// These just need to not panic and to be usable as zap.Field values; the actual
	// encoding is zap's responsibility, not ours.
	_ = String("k", "v")
	_ = Strings("k", []string{"a", "b"})
	_ = Int("k", 1)
	_ = Bool("k", true)
	_ = Duration("k", 0)
	_ = Any("k", struct{}{})
	_ = Err(nil)
	_ = Uint32("k", 0)
}
