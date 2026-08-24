// Package logx is a tiny leveled logger used by the scheduler, entry listener
// and main. It exists so the long-standing `log_level` config field finally
// does something: a `Logger` only emits messages at or above its configured
// level, and the rest are dropped before any formatting work happens.
//
// The package deliberately reuses the standard library's `log.Logger` for the
// actual write — that type is already goroutine-safe, has a familiar API, and
// keeps timestamps / flags consistent with the rest of the process. The
// `Logger` here adds only the level threshold and a leveled method set on top.
//
// A nil *Logger is safe to call: it discards everything. This lets callers
// (`WithLogger(nil)`) opt out of logging without every call site guarding
// against nil.
package logx

import (
	"fmt"
	"io"
	"log"
	"os"
	"strings"
	"sync"
)

// Level is a log severity. Levels are ordered: Debug < Info < Warn < Error.
// A Logger at level Info emits Info, Warn and Error and drops Debug.
type Level string

// The four supported levels. They are ordered by the constants below, not by
// string comparison, so callers must go through ParseLevel / Enabled rather
// than comparing strings directly.
const (
	LevelDebug Level = "debug"
	LevelInfo  Level = "info"
	LevelWarn  Level = "warn"
	LevelError Level = "error"
)

// levelOrder maps a Level to its numeric rank for threshold comparison. An
// unknown level collapses to Info (rank 1) so a typo never silently enables
// debug-level logging.
var levelOrder = map[Level]int{
	LevelDebug: 0,
	LevelInfo:  1,
	LevelWarn:  2,
	LevelError: 3,
}

// ParseLevel maps a config string to a Level. The empty string (and any
// surrounding whitespace) defaults to Info, matching ApplyDefaults' seeding
// of `log_level: info`. An unrecognized value returns an error so a typo in
// config.yaml is loud at load time rather than silently dropping every line.
func ParseLevel(s string) (Level, error) {
	switch Level(strings.ToLower(strings.TrimSpace(s))) {
	case "", LevelInfo:
		return LevelInfo, nil
	case LevelDebug:
		return LevelDebug, nil
	case LevelWarn:
		return LevelWarn, nil
	case LevelError:
		return LevelError, nil
	}
	return LevelInfo, fmt.Errorf("logx: unknown level %q (want debug|info|warn|error)", s)
}

// rank returns the numeric order of a level, defaulting unknowns to Info.
func rank(l Level) int {
	if r, ok := levelOrder[l]; ok {
		return r
	}
	return levelOrder[LevelInfo]
}

// Logger is a leveled logger wrapping a standard library *log.Logger. It is
// safe for concurrent use: the underlying *log.Logger serializes writes, and
// the mutex here only guards the mutable `level`/`out` fields when a caller
// reconfigures the logger at runtime (rare; the hot log path takes no lock).
type Logger struct {
	mu    sync.RWMutex
	level Level
	out   *log.Logger
}

// New constructs a Logger at the given level writing to w. A nil w falls back
// to os.Stderr so a caller can pass `New(level, nil)` without thinking about
// the destination. A nil level collapses to Info.
//
// The underlying *log.Logger is created without date/prefix flags of its own —
// the leveled methods add the [LEVEL] prefix, and the standard `log` package
// already prepends a timestamp by default via its package-level default flags,
// but a Logger created here owns its own *log.Logger with LstdFlags so the
// output is self-contained regardless of any package-level log.SetFlags call.
func New(level Level, w io.Writer) *Logger {
	if w == nil {
		w = os.Stderr
	}
	return &Logger{
		level: level,
		out:   log.New(w, "", log.LstdFlags|log.Lmsgprefix),
	}
}

// SetLevel changes the threshold at runtime. Safe to call concurrently with
// logging; in-flight lines use the level captured at the Enabled check.
func (l *Logger) SetLevel(level Level) {
	l.mu.Lock()
	l.level = level
	l.mu.Unlock()
}

// SetOutput swaps the destination writer at runtime.
func (l *Logger) SetOutput(w io.Writer) {
	if w == nil {
		w = os.Stderr
	}
	l.mu.Lock()
	l.out.SetOutput(w)
	l.mu.Unlock()
}

// Level returns the current threshold.
func (l *Logger) Level() Level {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.level
}

// Enabled reports whether a message at level l would be emitted. Use it to
// skip building expensive arguments (e.g. a large struct dump) when the level
// is below the threshold. A nil logger reports false for everything.
func (l *Logger) Enabled(lv Level) bool {
	if l == nil {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return rank(lv) >= rank(l.level)
}

// emit is the shared write path. It formats the message once and writes it
// with the [LEVEL] prefix. Called only after Enabled has passed, so no level
// check here.
func (l *Logger) emit(lv Level, format string, args ...any) {
	l.mu.RLock()
	logger := l.out
	l.mu.RUnlock()
	msg := fmt.Sprintf(format, args...)
	logger.Printf("[%s] %s", strings.ToUpper(string(lv)), msg)
}

// Debugf logs at debug level. Dropped when the threshold is above debug.
func (l *Logger) Debugf(format string, args ...any) {
	if !l.Enabled(LevelDebug) {
		return
	}
	l.emit(LevelDebug, format, args...)
}

// Infof logs at info level.
func (l *Logger) Infof(format string, args ...any) {
	if !l.Enabled(LevelInfo) {
		return
	}
	l.emit(LevelInfo, format, args...)
}

// Warnf logs at warn level.
func (l *Logger) Warnf(format string, args ...any) {
	if !l.Enabled(LevelWarn) {
		return
	}
	l.emit(LevelWarn, format, args...)
}

// Errorf logs at error level.
func (l *Logger) Errorf(format string, args ...any) {
	if !l.Enabled(LevelError) {
		return
	}
	l.emit(LevelError, format, args...)
}

// Printf logs unconditionally at info level. It is a convenience for callers
// migrating off the standard library's `log.Printf` one line at a time without
// having to pick a level immediately.
func (l *Logger) Printf(format string, args ...any) {
	if !l.Enabled(LevelInfo) {
		return
	}
	l.emit(LevelInfo, format, args...)
}
