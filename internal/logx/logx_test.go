package logx

import (
	"bytes"
	"strings"
	"testing"
)

// newCapture builds a Logger writing to an in-memory buffer for inspection.
func newCapture(t *testing.T, level Level) (*Logger, *bytes.Buffer) {
	t.Helper()
	buf := &bytes.Buffer{}
	return New(level, buf), buf
}

func TestParseLevel(t *testing.T) {
	cases := []struct {
		in   string
		want Level
		err  bool
	}{
		{"", LevelInfo, false},
		{"  ", LevelInfo, false},
		{"info", LevelInfo, false},
		{"INFO", LevelInfo, false},
		{"Info", LevelInfo, false},
		{"debug", LevelDebug, false},
		{"warn", LevelWarn, false},
		{"error", LevelError, false},
		{"trace", LevelInfo, true},
		{"verbose", LevelInfo, true},
	}
	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := ParseLevel(c.in)
			if c.err {
				if err == nil {
					t.Fatalf("ParseLevel(%q): expected error, got nil", c.in)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLevel(%q): unexpected error: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("ParseLevel(%q): want %q got %q", c.in, c.want, got)
			}
		})
	}
}

func TestNilLogger(t *testing.T) {
	// A nil *Logger must never panic and must drop everything. Every method
	// should be a safe no-op.
	var l *Logger
	l.Debugf("hi %s", "there")
	l.Infof("hi %s", "there")
	l.Warnf("hi %s", "there")
	l.Errorf("hi %s", "there")
	l.Printf("hi %s", "there")
	if l.Enabled(LevelDebug) {
		t.Fatalf("nil logger should not report any level enabled")
	}
	if l.Enabled(LevelError) {
		t.Fatalf("nil logger should not report any level enabled")
	}
}

func TestLevelFiltering(t *testing.T) {
	// A logger at info level should drop debug and emit info/warn/error.
	l, buf := newCapture(t, LevelInfo)
	l.Debugf("debug line %d", 1)
	if buf.Len() != 0 {
		t.Fatalf("debug line emitted below threshold: %q", buf.String())
	}
	l.Infof("info line")
	l.Warnf("warn line")
	l.Errorf("error line")
	out := buf.String()
	for _, want := range []string{"[INFO] info line", "[WARN] warn line", "[ERROR] error line"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output %q", want, out)
		}
	}
	if strings.Contains(out, "debug line") {
		t.Errorf("debug line leaked through info-level logger: %q", out)
	}
}

func TestErrorOnly(t *testing.T) {
	l, buf := newCapture(t, LevelError)
	l.Debugf("d")
	l.Infof("i")
	l.Warnf("w")
	l.Errorf("e")
	out := buf.String()
	if !strings.Contains(out, "[ERROR] e") {
		t.Errorf("error line missing: %q", out)
	}
	for _, leak := range []string{"[DEBUG] d", "[INFO] i", "[WARN] w"} {
		if strings.Contains(out, leak) {
			t.Errorf("lower-level line leaked through error-level logger: %q (had %q)", leak, out)
		}
	}
}

func TestDebugEmitsAll(t *testing.T) {
	l, buf := newCapture(t, LevelDebug)
	l.Debugf("d")
	l.Infof("i")
	l.Warnf("w")
	l.Errorf("e")
	out := buf.String()
	for _, want := range []string{"[DEBUG] d", "[INFO] i", "[WARN] w", "[ERROR] e"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output %q", want, out)
		}
	}
}

func TestEnabledSkipsExpensiveWork(t *testing.T) {
	// Enabled must report false below threshold so callers can skip building
	// expensive arguments. We assert the contract directly.
	l, _ := newCapture(t, LevelWarn)
	if l.Enabled(LevelDebug) {
		t.Errorf("debug should not be enabled at warn threshold")
	}
	if l.Enabled(LevelInfo) {
		t.Errorf("info should not be enabled at warn threshold")
	}
	if !l.Enabled(LevelWarn) {
		t.Errorf("warn should be enabled at warn threshold")
	}
	if !l.Enabled(LevelError) {
		t.Errorf("error should be enabled at warn threshold")
	}
}

func TestSetLevelRuntime(t *testing.T) {
	l, buf := newCapture(t, LevelError)
	// Initially only error passes.
	l.Warnf("before")
	if buf.Len() != 0 {
		t.Fatalf("warn emitted at error threshold: %q", buf.String())
	}
	l.SetLevel(LevelDebug)
	l.Warnf("after")
	if !strings.Contains(buf.String(), "[WARN] after") {
		t.Fatalf("warn not emitted after lowering threshold: %q", buf.String())
	}
}

func TestSetOutputRuntime(t *testing.T) {
	l, buf1 := newCapture(t, LevelInfo)
	buf2 := &bytes.Buffer{}
	l.SetOutput(buf2)
	l.Infof("moved")
	if !strings.Contains(buf2.String(), "[INFO] moved") {
		t.Fatalf("output did not move to new writer: %q", buf2.String())
	}
	if buf1.Len() != 0 {
		t.Fatalf("old writer received data after SetOutput: %q", buf1.String())
	}
}

func TestArgsFormatted(t *testing.T) {
	l, buf := newCapture(t, LevelInfo)
	l.Infof("count=%d name=%s", 3, "alpha")
	if !strings.Contains(buf.String(), "count=3 name=alpha") {
		t.Fatalf("args not formatted: %q", buf.String())
	}
}

func TestNewNilWriterFallsBackToStderr(t *testing.T) {
	// New with a nil writer must not panic and must produce a usable logger.
	l := New(LevelInfo, nil)
	if l == nil || l.Level() != LevelInfo {
		t.Fatalf("New(level, nil) returned unusable logger")
	}
	// Writing to stderr is not directly observable here; just ensure no panic.
	l.Infof("smoke test")
}
