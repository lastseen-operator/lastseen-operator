/*
Copyright 2026 The Lastseen Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type captureServer struct {
	srv    *httptest.Server
	mu     sync.Mutex
	bodies [][]byte
}

func newCaptureServer(t *testing.T, status int, delay time.Duration) *captureServer {
	t.Helper()
	cs := &captureServer{}
	cs.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		b, _ := io.ReadAll(r.Body)
		cs.mu.Lock()
		cs.bodies = append(cs.bodies, b)
		cs.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(cs.srv.Close)
	return cs
}

func (cs *captureServer) snapshot() [][]byte {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	out := make([][]byte, len(cs.bodies))
	copy(out, cs.bodies)
	return out
}

func TestNotifierGenericAndSlackPayloads(t *testing.T) {
	genericSrv := newCaptureServer(t, http.StatusOK, 0)
	slackSrv := newCaptureServer(t, http.StatusOK, 0)
	clock := &fakeClock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}

	d := New(Config{
		WebhookURL:            genericSrv.srv.URL,
		SlackWebhookURL:       slackSrv.srv.URL,
		RateLimit:             15 * time.Minute,
		Timeout:               2 * time.Second,
		Redactor:              redact.NewRegistry(),
		Now:                   clock.Now,
		AllowInsecureLoopback: true,
	})

	// 1. Blocked verdict
	d.Notify(context.Background(), Notification{
		Namespace:  "payments",
		Name:       "db-rot",
		Decision:   "Blocked",
		Confidence: "Low",
		Reasons: []Reason{
			{Code: "LS-OLD-CREDENTIAL-ACTIVE", Evidence: "2 active session(s) were still using the old credential."},
		},
		Shadow: true,
	})

	// 2. SafeToRevoke verdict after rate-limit interval
	clock.Advance(15 * time.Minute)
	firstEligible := clock.Now()
	d.Notify(context.Background(), Notification{
		Namespace:       "payments",
		Name:            "db-rot",
		Decision:        "SafeToRevoke",
		Confidence:      "High",
		FirstEligibleAt: &firstEligible,
		Shadow:          true,
	})

	gBodies := genericSrv.snapshot()
	sBodies := slackSrv.snapshot()
	if len(gBodies) != 2 || len(sBodies) != 2 {
		t.Fatalf("expected 2 generic and 2 slack deliveries, got %d and %d", len(gBodies), len(sBodies))
	}

	// Verify Blocked generic payload.
	var blocked GenericPayload
	if err := json.Unmarshal(gBodies[0], &blocked); err != nil {
		t.Fatalf("unmarshal blocked generic payload: %v", err)
	}
	if blocked.SchemaVersion != SchemaVersion || !blocked.AdvisoryOnly {
		t.Errorf("unexpected schemaVersion/advisoryOnly: %+v", blocked)
	}
	if blocked.Rotation.Namespace != "payments" || blocked.Rotation.Name != "db-rot" {
		t.Errorf("unexpected rotation: %+v", blocked.Rotation)
	}
	if blocked.Decision != "Blocked" || blocked.Confidence != "Low" || blocked.FirstEligibleAt != nil {
		t.Errorf("unexpected blocked verdict fields: %+v", blocked)
	}
	if len(blocked.Reasons) != 1 || blocked.Reasons[0].Code != "LS-OLD-CREDENTIAL-ACTIVE" {
		t.Errorf("unexpected reasons: %+v", blocked.Reasons)
	}

	// Verify SafeToRevoke generic payload.
	var eligible GenericPayload
	if err := json.Unmarshal(gBodies[1], &eligible); err != nil {
		t.Fatalf("unmarshal eligible generic payload: %v", err)
	}
	if eligible.Decision != "SafeToRevoke" || eligible.Confidence != "High" || !eligible.AdvisoryOnly {
		t.Errorf("unexpected eligible verdict fields: %+v", eligible)
	}
	if eligible.FirstEligibleAt == nil || *eligible.FirstEligibleAt != "2026-12-11T12:15:00Z" {
		t.Errorf("unexpected firstEligibleAt: %v", eligible.FirstEligibleAt)
	}
	if eligible.Reasons == nil || len(eligible.Reasons) != 0 {
		t.Errorf("expected empty non-nil reasons slice, got %#v", eligible.Reasons)
	}

	// Verify Slack Block Kit structure.
	var slackMsg SlackPayload
	if err := json.Unmarshal(sBodies[0], &slackMsg); err != nil {
		t.Fatalf("unmarshal slack payload: %v", err)
	}
	if !strings.Contains(slackMsg.Text, "payments/db-rot") || !strings.Contains(slackMsg.Text, "Blocked") {
		t.Errorf("unexpected slack fallback text: %q", slackMsg.Text)
	}
	if len(slackMsg.Blocks) < 3 {
		t.Fatalf("expected header + fields + reasons + context blocks, got %d", len(slackMsg.Blocks))
	}
	if slackMsg.Blocks[0].Type != "header" || len(slackMsg.Blocks[1].Fields) != 4 {
		t.Errorf("unexpected slack block structure: %+v", slackMsg.Blocks)
	}
}

func TestNotifierDeduplicationAndStateTransition(t *testing.T) {
	srv := newCaptureServer(t, http.StatusOK, 0)
	clock := &fakeClock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}

	d := New(Config{
		WebhookURL:            srv.srv.URL,
		RateLimit:             15 * time.Minute,
		Now:                   clock.Now,
		AllowInsecureLoopback: true,
	})

	blockedA := Notification{
		Namespace:  "ns",
		Name:       "rot",
		Decision:   "Blocked",
		Confidence: "Low",
		Reasons: []Reason{
			{Code: "LS-WINDOW-NOT-ELAPSED", Evidence: "still waiting"},
			{Code: "LS-OLD-CREDENTIAL-ACTIVE", Evidence: "1 active"},
		},
	}
	// Same reason codes in opposite order must deduplicate.
	blockedB := Notification{
		Namespace:  "ns",
		Name:       "rot",
		Decision:   "Blocked",
		Confidence: "Low",
		Reasons: []Reason{
			{Code: "LS-OLD-CREDENTIAL-ACTIVE", Evidence: "2 active"},
			{Code: "LS-WINDOW-NOT-ELAPSED", Evidence: "still waiting"},
		},
	}

	d.Notify(context.Background(), blockedA)
	clock.Advance(15 * time.Second)
	d.Notify(context.Background(), blockedB)
	clock.Advance(30 * time.Minute)
	d.Notify(context.Background(), blockedA)

	if got := len(srv.snapshot()); got != 1 {
		t.Fatalf("expected duplicate notifications to be suppressed (count=1), got %d", got)
	}

	// State transition Blocked -> SafeToRevoke after rate limit triggers a new send.
	d.Notify(context.Background(), Notification{
		Namespace:  "ns",
		Name:       "rot",
		Decision:   "SafeToRevoke",
		Confidence: "High",
	})
	if got := len(srv.snapshot()); got != 2 {
		t.Fatalf("expected state transition to send (count=2), got %d", got)
	}

	// Identical SafeToRevoke after another 30m must not re-send.
	clock.Advance(30 * time.Minute)
	d.Notify(context.Background(), Notification{
		Namespace:  "ns",
		Name:       "rot",
		Decision:   "SafeToRevoke",
		Confidence: "High",
	})
	if got := len(srv.snapshot()); got != 2 {
		t.Fatalf("expected repeated SafeToRevoke to be deduplicated (count=2), got %d", got)
	}
}

func TestNotifierRateLimiting(t *testing.T) {
	srv := newCaptureServer(t, http.StatusOK, 0)
	clock := &fakeClock{t: time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)}

	d := New(Config{
		WebhookURL:            srv.srv.URL,
		RateLimit:             15 * time.Minute,
		Now:                   clock.Now,
		AllowInsecureLoopback: true,
	})

	d.Notify(context.Background(), Notification{
		Namespace: "ns", Name: "rot", Decision: "Blocked", Confidence: "Low",
		Reasons: []Reason{{Code: "LS-CONSUMER-UNROLLED", Evidence: "unrolled"}},
	})
	if got := len(srv.snapshot()); got != 1 {
		t.Fatalf("initial send count=%d, want 1", got)
	}

	// State changes within 15m must be suppressed.
	clock.Advance(15 * time.Second)
	d.Notify(context.Background(), Notification{
		Namespace: "ns", Name: "rot", Decision: "Blocked", Confidence: "Medium",
		Reasons: []Reason{{Code: "LS-WINDOW-NOT-ELAPSED", Evidence: "observing"}},
	})
	clock.Advance(14*time.Minute + 44*time.Second) // total 14m59s
	d.Notify(context.Background(), Notification{
		Namespace: "ns", Name: "rot", Decision: "SafeToRevoke", Confidence: "High",
	})
	if got := len(srv.snapshot()); got != 1 {
		t.Fatalf("expected rate-limited notifications to be dropped (count=1), got %d", got)
	}

	// Reaching 15m allows the pending new state to send.
	clock.Advance(1 * time.Second)
	d.Notify(context.Background(), Notification{
		Namespace: "ns", Name: "rot", Decision: "SafeToRevoke", Confidence: "High",
	})
	if got := len(srv.snapshot()); got != 2 {
		t.Fatalf("expected notification after minInterval (count=2), got %d", got)
	}
}

func TestNotifierFailOpen(t *testing.T) {
	event := Notification{
		Namespace:  "ns",
		Name:       "rot",
		Decision:   "Blocked",
		Confidence: "Low",
		Reasons:    []Reason{{Code: "LS-EVIDENCE-UNAVAILABLE", Evidence: "provider unreachable"}},
	}

	t.Run("http 500", func(t *testing.T) {
		srv := newCaptureServer(t, http.StatusInternalServerError, 0)
		d := New(Config{WebhookURL: srv.srv.URL, AllowInsecureLoopback: true})
		d.Notify(context.Background(), event)
		if len(srv.snapshot()) != 1 {
			t.Fatalf("expected 1 request to 500 server")
		}
	})

	t.Run("closed server", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := srv.URL
		srv.Close()
		d := New(Config{WebhookURL: closedURL, Timeout: 200 * time.Millisecond, AllowInsecureLoopback: true})
		d.Notify(context.Background(), event)
	})

	t.Run("slow timeout", func(t *testing.T) {
		srv := newCaptureServer(t, http.StatusOK, 500*time.Millisecond)
		d := New(Config{WebhookURL: srv.srv.URL, Timeout: 50 * time.Millisecond, AllowInsecureLoopback: true})
		start := time.Now()
		d.Notify(context.Background(), event)
		if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
			t.Fatalf("expected timeout to bound Notify, took %v", elapsed)
		}
	})

	t.Run("malformed and non-https rejected in production mode", func(t *testing.T) {
		srv := newCaptureServer(t, http.StatusOK, 0)
		d := New(Config{
			WebhookURL:            srv.srv.URL, // http://127.0.0.1 with AllowInsecureLoopback=false
			SlackWebhookURL:       "://not-a-url",
			AllowInsecureLoopback: false,
		})
		d.Notify(context.Background(), event)
		if len(srv.snapshot()) != 0 {
			t.Fatalf("expected insecure http URL to be rejected when AllowInsecureLoopback is false")
		}
	})
}

func TestNotifierPayloadSecretAndIPScan(t *testing.T) {
	const canary = "CANARY_DB_SECRET_99421"
	const rawIPv4 = "10.96.4.12"
	const rawIPv6 = "fd00:1234::abcd"
	const rawDSN = "postgres://audit:" + canary + "@192.168.10.5:5432/prod"

	reg := redact.NewRegistry()
	if err := reg.Register(canary); err != nil {
		t.Fatalf("register canary: %v", err)
	}

	genericSrv := newCaptureServer(t, http.StatusOK, 0)
	slackSrv := newCaptureServer(t, http.StatusOK, 0)

	d := New(Config{
		WebhookURL:            genericSrv.srv.URL,
		SlackWebhookURL:       slackSrv.srv.URL,
		Redactor:              reg,
		AllowInsecureLoopback: true,
	})

	d.Notify(context.Background(), Notification{
		Namespace:  "payments",
		Name:       "db-rot",
		Decision:   "Blocked",
		Confidence: "Low",
		Reasons: []Reason{
			{
				Code:     "LS-OLD-CREDENTIAL-ACTIVE",
				Evidence: "seen password=" + canary + " from " + rawIPv4 + ":5432 and " + rawIPv6 + " via " + rawDSN,
			},
		},
	})

	gBodies := genericSrv.snapshot()
	sBodies := slackSrv.snapshot()
	if len(gBodies) != 1 || len(sBodies) != 1 {
		t.Fatalf("expected 1 generic and 1 slack request, got %d and %d", len(gBodies), len(sBodies))
	}

	forbidden := []string{canary, rawIPv4, rawIPv6, "192.168.10.5", "postgres://"}
	for name, raw := range map[string]string{
		"generic": string(gBodies[0]),
		"slack":   string(sBodies[0]),
	} {
		for _, needle := range forbidden {
			if strings.Contains(raw, needle) {
				t.Errorf("%s wire payload leaked %q:\n%s", name, needle, raw)
			}
		}
	}
}
