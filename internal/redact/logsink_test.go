package redact

import (
	"errors"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
)

type capture struct{ lines []string }

func (c *capture) logger(opts funcr.Options) logr.Logger {
	return funcr.New(func(prefix, args string) {
		c.lines = append(c.lines, prefix+" "+args)
	}, opts)
}

func (c *capture) text() string { return strings.Join(c.lines, "\n") }

type stringerWithSecret struct{ token string }

func (s stringerWithSecret) String() string { return "stringer:" + s.token }

type marshalerWithSecret struct{ token string }

func (m marshalerWithSecret) MarshalLog() any { return map[string]string{"token": m.token} }

type phase string

type structWithBytes struct {
	Name string
	Raw  []byte
}

func newTestLogger(t *testing.T, c *capture) logr.Logger {
	t.Helper()
	reg := NewRegistry()
	mustRegister(t, reg, goodSecret)
	base := c.logger(funcr.Options{})
	return logr.New(NewLogSink(base.GetSink(), reg))
}

func TestLogSinkRemovesTheSecretFromEverything(t *testing.T) {
	c := &capture{}
	log := newTestLogger(t, c)

	log.Info("message with "+goodSecret,
		"key-"+goodSecret, "value "+goodSecret,
		"err", fmt.Errorf("failed %s", goodSecret),
		"stringer", stringerWithSecret{goodSecret},
		"marshaler", marshalerWithSecret{goodSecret},
		"bytes", []byte(goodSecret),
		"phase", phase(goodSecret),
		"struct", structWithBytes{"n", []byte(goodSecret)},
		"map", map[string]string{"k": goodSecret},
		"list", []string{goodSecret},
		42, "numeric key",
	)
	log.Error(errors.New("boom "+goodSecret), "failed "+goodSecret, "k", goodSecret)
	log.WithName("name").WithValues("ctx", goodSecret).Info("after WithValues")

	text := c.text()
	if !strings.Contains(text, Marker) {
		t.Fatal("nothing was logged, or nothing was redacted")
	}
	for _, f := range independentForms(goodSecret) {
		if strings.Contains(text, f.text) {
			t.Errorf("the %s form reached the output", f.name)
		}
	}
}

func TestLogSinkRemovesSecretsRegisteredAfterTheLoggerWasBuilt(t *testing.T) {
	c := &capture{}
	reg := NewRegistry()
	base := c.logger(funcr.Options{})
	log := logr.New(NewLogSink(base.GetSink(), reg)).WithValues("ctx", goodSecret)

	log.Info("before registration")
	if !strings.Contains(c.text(), goodSecret) {
		t.Fatal("test setup: nothing is registered yet, so the value should appear")
	}
	c.lines = nil

	mustRegister(t, reg, goodSecret)
	log.Info("after registration")
	if strings.Contains(c.text(), goodSecret) {
		t.Fatal("a value stored by WithValues leaked after the secret was registered")
	}
}

// Known limit, pinned here so a change is deliberate: numeric values are not redacted.
func TestKnownLimitNumericValuesAreNotRedacted(t *testing.T) {
	c := &capture{}
	reg := NewRegistry()
	mustRegister(t, reg, "12345678")
	log := logr.New(NewLogSink(c.logger(funcr.Options{}).GetSink(), reg))
	log.Info("n", "number", 12345678)
	if !strings.Contains(c.text(), "12345678") {
		t.Fatal("numeric values are expected to pass through; update docs/THREAT_MODEL.md if this changed")
	}
}

var callerLine = regexp.MustCompile(`"line"[=:](\d+)`)

func TestLogSinkAttributesTheCallerNotTheWrapper(t *testing.T) {
	c := &capture{}
	base := c.logger(funcr.Options{LogCaller: funcr.All})
	log := logr.New(NewLogSink(base.GetSink(), NewRegistry()))

	check := func(name string, wantLine int) {
		t.Helper()
		text := c.text()
		if !strings.Contains(text, "logsink_test.go") {
			t.Fatalf("%s: the call site is not this file: %s", name, text)
		}
		m := callerLine.FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("%s: no caller line in output: %s", name, text)
		}
		got, err := strconv.Atoi(m[1])
		if err != nil || got != wantLine {
			t.Fatalf("%s: reported line %s, want %d", name, m[1], wantLine)
		}
	}

	_, _, line, _ := runtime.Caller(0)
	log.Info("info call")
	check("Info", line+1)

	c.lines = nil
	_, _, line, _ = runtime.Caller(0)
	log.Error(errors.New("e"), "error call")
	check("Error", line+1)
}

func TestLogSinkDerivedLoggersDoNotShareValues(t *testing.T) {
	c := &capture{}
	log := newTestLogger(t, c)
	parent := log.WithValues("parent-key", "p")
	_ = parent.WithValues("child-key", "c")
	parent.Info("from parent")
	if strings.Contains(c.text(), "child-key") {
		t.Fatal("a child's values appeared on its parent")
	}
}

func TestLogSinkHandlesOddAndNilArguments(t *testing.T) {
	c := &capture{}
	log := newTestLogger(t, c)
	log.WithValues("only-a-key").Info("odd")
	if !strings.Contains(c.text(), "(MISSING)") {
		t.Fatal("an odd trailing key should get the value (MISSING)")
	}
	log.Error(nil, "no error")
	log.Info("nil value", "k", nil)
}
