package redact

import (
	"fmt"

	"github.com/go-logr/logr"
)

// logSink wraps another sink and sanitizes everything it is given at emit time.
type logSink struct {
	inner  logr.LogSink
	reg    *Registry
	values []any // key/value pairs from WithValues, sanitized when a line is emitted
}

var (
	_ logr.LogSink          = (*logSink)(nil)
	_ logr.CallDepthLogSink = (*logSink)(nil)
)

// NewLogSink wraps inner so that its message, keys, values and error text are
// sanitized by reg when each line is written, not when WithValues is called.
// A secret registered after the logger was built is therefore still removed.
//
// inner must come from a logger that is already in use: pass logger.GetSink().
// The wrapper does not forward Init, because that would initialise inner twice.
// Instead it adds one call-depth frame once, so call sites stay correct.
//
// Values are converted to text before inner sees them, so inner cannot serialise
// a struct around the sanitizer. Numbers and booleans pass through unchanged: a
// numeric secret is not redacted (docs/THREAT_MODEL.md). Do not put secrets in
// logger names. An odd trailing key in WithValues gets the value "(MISSING)".
func NewLogSink(inner logr.LogSink, reg *Registry) logr.LogSink {
	if inner == nil || reg == nil {
		panic("redact: NewLogSink requires an inner sink and a registry")
	}
	if cd, ok := inner.(logr.CallDepthLogSink); ok {
		inner = cd.WithCallDepth(1)
	}
	return &logSink{inner: inner, reg: reg}
}

// Init does nothing: inner is already initialised (see NewLogSink).
func (s *logSink) Init(logr.RuntimeInfo) {}

func (s *logSink) Enabled(level int) bool { return s.inner.Enabled(level) }

func (s *logSink) Info(level int, msg string, kv ...any) {
	s.inner.Info(level, s.reg.Sanitize(msg), s.render(kv)...)
}

func (s *logSink) Error(err error, msg string, kv ...any) {
	s.inner.Error(s.reg.SanitizeError(err), s.reg.Sanitize(msg), s.render(kv)...)
}

func (s *logSink) WithValues(kv ...any) logr.LogSink {
	if len(kv)%2 == 1 {
		kv = append(kv[:len(kv):len(kv)], "(MISSING)")
	}
	merged := make([]any, 0, len(s.values)+len(kv))
	merged = append(merged, s.values...)
	merged = append(merged, kv...)
	return &logSink{inner: s.inner, reg: s.reg, values: merged}
}

func (s *logSink) WithName(name string) logr.LogSink {
	return &logSink{inner: s.inner.WithName(name), reg: s.reg, values: s.values}
}

// WithCallDepth is additive, as the logr documentation requires.
func (s *logSink) WithCallDepth(depth int) logr.LogSink {
	cd, ok := s.inner.(logr.CallDepthLogSink)
	if !ok {
		return s
	}
	return &logSink{inner: cd.WithCallDepth(depth), reg: s.reg, values: s.values}
}

func (s *logSink) render(kv []any) []any {
	out := make([]any, 0, len(s.values)+len(kv))
	out = append(out, s.pairs(s.values)...)
	out = append(out, s.pairs(kv)...)
	return out
}

func (s *logSink) pairs(kv []any) []any {
	out := make([]any, len(kv))
	for i, item := range kv {
		if i%2 == 0 {
			out[i] = s.key(item)
		} else {
			out[i] = s.value(item)
		}
	}
	return out
}

func (s *logSink) key(k any) any {
	if str, ok := k.(string); ok {
		return s.reg.Sanitize(str)
	}
	return s.reg.Sanitize(fmt.Sprint(k))
}

func (s *logSink) value(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case string:
		return s.reg.Sanitize(t)
	case error:
		return s.reg.SanitizeError(t)
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64,
		uintptr, float32, float64, complex64, complex128:
		return v
	case logr.Marshaler:
		return s.reg.Sanitize(fmt.Sprintf("%+v", t.MarshalLog()))
	default:
		return s.reg.Sanitize(fmt.Sprintf("%+v", t))
	}
}
