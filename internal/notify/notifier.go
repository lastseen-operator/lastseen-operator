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

// Package notify sends best-effort, fail-open, redacted advisory notifications
// to operator-configured generic webhook and Slack sinks (ADR-005, ADR-009, ADR-010).
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/lastseen-operator/lastseen-operator/internal/redact"
)

const (
	// SchemaVersion identifies the generic notification JSON contract.
	SchemaVersion = "lastseen.notification/v1"

	// DefaultRateLimit is the default minimum interval between notifications per rotation.
	DefaultRateLimit = 15 * time.Minute

	// DefaultTimeout bounds every outgoing notification HTTP request.
	DefaultTimeout = 5 * time.Second

	maxResponseBytes    = 4096
	maxFieldLen         = 256
	maxTrackedRotations = 4096
)

var (
	// urlPattern strips DSNs and credentialed URLs before payload serialization.
	urlPattern = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)

	// ipPattern strips IPv4 (with optional port), full IPv6, and compressed IPv6.
	// RFC3339 timestamps do not match any branch.
	ipPattern = regexp.MustCompile(`(?:\b(?:\d{1,3}\.){3}\d{1,3}(?::\d+)?\b)` +
		`|(?:\b(?:[0-9A-Fa-f]{1,4}:){7}[0-9A-Fa-f]{1,4}\b)` +
		`|(?:(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?::(?:[0-9A-Fa-f]{1,4}(?::[0-9A-Fa-f]{1,4})*)?)`)
)

// Reason is one sanitized blocking reason included in a notification.
type Reason struct {
	Code     string `json:"code"`
	Evidence string `json:"evidence"`
}

// Notification is the advisory event emitted after a CredentialRotation status patch.
type Notification struct {
	Namespace       string
	Name            string
	Decision        string
	Confidence      string
	FirstEligibleAt *time.Time
	EvaluatedAt     *time.Time
	Reasons         []Reason
	Shadow          bool
}

// Notifier delivers best-effort advisory notifications. Implementations must
// never return errors that affect reconciliation or alter verdicts.
type Notifier interface {
	Notify(ctx context.Context, event Notification)
}

// Config holds operator-level notification sink settings.
type Config struct {
	WebhookURL      string
	SlackWebhookURL string
	RateLimit       time.Duration
	Timeout         time.Duration
	Redactor        *redact.Registry
	Now             func() time.Time

	// AllowInsecureLoopback permits http://127.0.0.1, http://[::1], and
	// http://localhost endpoints for unit tests using httptest.NewServer.
	// Production deployments must leave this false (HTTPS only).
	AllowInsecureLoopback bool
}

type rotationState struct {
	fingerprint string
	lastSent    time.Time
}

// Dispatcher sends redacted, deduplicated, rate-limited notifications.
type Dispatcher struct {
	webhookURL            string
	slackWebhookURL       string
	rateLimit             time.Duration
	redactor              *redact.Registry
	nowFn                 func() time.Time
	client                *http.Client
	allowInsecureLoopback bool

	mu    sync.Mutex
	state map[string]rotationState
}

// New constructs a Dispatcher from operator-level Config.
// When neither URL is configured, Notify is a fast no-op.
func New(cfg Config) *Dispatcher {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	rateLimit := cfg.RateLimit
	if rateLimit < 0 {
		rateLimit = DefaultRateLimit
	}
	redactor := cfg.Redactor
	if redactor == nil {
		redactor = redact.NewRegistry()
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Dispatcher{
		webhookURL:            strings.TrimSpace(cfg.WebhookURL),
		slackWebhookURL:       strings.TrimSpace(cfg.SlackWebhookURL),
		rateLimit:             rateLimit,
		redactor:              redactor,
		nowFn:                 nowFn,
		allowInsecureLoopback: cfg.AllowInsecureLoopback,
		state:                 make(map[string]rotationState),
		client: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

// Notify evaluates deduplication and rate limits, sanitizes payloads, and
// dispatches to any configured sinks. All errors are absorbed (fail-open).
func (d *Dispatcher) Notify(ctx context.Context, event Notification) {
	if d == nil || (d.webhookURL == "" && d.slackWebhookURL == "") {
		return
	}

	rotKey := event.Namespace + "/" + event.Name
	fp := fingerprint(event)
	now := d.nowFn().UTC()

	if !d.shouldSend(rotKey, fp, now) {
		return
	}

	payload := d.buildGenericPayload(event)

	if d.webhookURL != "" {
		body, err := json.Marshal(payload)
		if err != nil {
			logf.FromContext(ctx).Info("notification skipped", "sink", "webhook", "errorClass", "marshal_failed")
		} else {
			d.post(ctx, "webhook", d.webhookURL, body)
		}
	}

	if d.slackWebhookURL != "" {
		slackPayload := buildSlackPayload(payload, event.Shadow)
		body, err := json.Marshal(slackPayload)
		if err != nil {
			logf.FromContext(ctx).Info("notification skipped", "sink", "slack", "errorClass", "marshal_failed")
		} else {
			d.post(ctx, "slack", d.slackWebhookURL, body)
		}
	}
}

func (d *Dispatcher) shouldSend(rotKey, fp string, now time.Time) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if prev, ok := d.state[rotKey]; ok {
		if prev.fingerprint == fp {
			return false
		}
		if d.rateLimit > 0 && now.Sub(prev.lastSent) < d.rateLimit {
			return false
		}
	} else if len(d.state) >= maxTrackedRotations {
		d.evictOldestLocked()
	}

	d.state[rotKey] = rotationState{
		fingerprint: fp,
		lastSent:    now,
	}
	return true
}

func (d *Dispatcher) evictOldestLocked() {
	var oldestKey string
	var oldestTime time.Time
	for k, v := range d.state {
		if oldestKey == "" || v.lastSent.Before(oldestTime) {
			oldestKey = k
			oldestTime = v.lastSent
		}
	}
	if oldestKey != "" {
		delete(d.state, oldestKey)
	}
}

func fingerprint(event Notification) string {
	codes := make([]string, 0, len(event.Reasons))
	for _, r := range event.Reasons {
		codes = append(codes, r.Code)
	}
	slices.Sort(codes)
	codes = slices.Compact(codes)
	return event.Decision + "|" + strings.Join(codes, ",")
}

// GenericPayload is the lastseen.notification/v1 wire format.
type GenericPayload struct {
	SchemaVersion   string          `json:"schemaVersion"`
	Rotation        GenericRotation `json:"rotation"`
	Decision        string          `json:"decision"`
	Confidence      string          `json:"confidence"`
	FirstEligibleAt *string         `json:"firstEligibleAt"`
	Reasons         []Reason        `json:"reasons"`
	AdvisoryOnly    bool            `json:"advisoryOnly"`
}

// GenericRotation identifies the CredentialRotation object.
type GenericRotation struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func (d *Dispatcher) buildGenericPayload(event Notification) GenericPayload {
	reasons := make([]Reason, 0, len(event.Reasons))
	for _, r := range event.Reasons {
		reasons = append(reasons, Reason{
			Code:     d.sanitize(r.Code, 64),
			Evidence: d.sanitize(r.Evidence, maxFieldLen),
		})
	}
	slices.SortFunc(reasons, func(a, b Reason) int {
		return strings.Compare(a.Code, b.Code)
	})

	var firstEligible *string
	if event.FirstEligibleAt != nil && !event.FirstEligibleAt.IsZero() {
		s := event.FirstEligibleAt.UTC().Format(time.RFC3339)
		firstEligible = &s
	}

	return GenericPayload{
		SchemaVersion: SchemaVersion,
		Rotation: GenericRotation{
			Namespace: d.sanitize(event.Namespace, 253),
			Name:      d.sanitize(event.Name, 253),
		},
		Decision:        d.sanitize(event.Decision, 64),
		Confidence:      d.sanitize(event.Confidence, 32),
		FirstEligibleAt: firstEligible,
		Reasons:         reasons,
		AdvisoryOnly:    true,
	}
}

type slackText struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type slackBlock struct {
	Type     string      `json:"type"`
	Text     *slackText  `json:"text,omitempty"`
	Fields   []slackText `json:"fields,omitempty"`
	Elements []slackText `json:"elements,omitempty"`
}

// SlackPayload is a Slack Block Kit incoming-webhook message.
type SlackPayload struct {
	Text   string       `json:"text"`
	Blocks []slackBlock `json:"blocks"`
}

func buildSlackPayload(p GenericPayload, shadow bool) SlackPayload {
	mode := "Advisory only"
	if shadow {
		mode = "Shadow mode (advisory only)"
	}
	eligible := "n/a"
	if p.FirstEligibleAt != nil {
		eligible = *p.FirstEligibleAt
	}

	rotRef := p.Rotation.Namespace + "/" + p.Rotation.Name
	summary := fmt.Sprintf("Lastseen advisory verdict for %s: %s (confidence: %s)", rotRef, p.Decision, p.Confidence)

	blocks := []slackBlock{
		{
			Type: "header",
			Text: &slackText{
				Type: "plain_text",
				Text: "Lastseen CredentialRotation Verdict",
			},
		},
		{
			Type: "section",
			Fields: []slackText{
				{Type: "mrkdwn", Text: "*Rotation:*\n`" + rotRef + "`"},
				{Type: "mrkdwn", Text: "*Decision:*\n" + p.Decision},
				{Type: "mrkdwn", Text: "*Confidence:*\n" + p.Confidence},
				{Type: "mrkdwn", Text: "*First Eligible At:*\n" + eligible},
			},
		},
	}

	if len(p.Reasons) > 0 {
		var b strings.Builder
		b.WriteString("*Blocking Reasons:*")
		for _, r := range p.Reasons {
			fmt.Fprintf(&b, "\n• `%s`: %s", r.Code, r.Evidence)
		}
		blocks = append(blocks, slackBlock{
			Type: "section",
			Text: &slackText{Type: "mrkdwn", Text: b.String()},
		})
	}

	blocks = append(blocks, slackBlock{
		Type: "context",
		Elements: []slackText{
			{Type: "mrkdwn", Text: mode + " — Lastseen never revokes credentials automatically."},
		},
	})

	return SlackPayload{
		Text:   summary,
		Blocks: blocks,
	}
}

// sanitize runs every outgoing string through redact.Registry and strips
// control characters, URLs/DSNs, and IP addresses (ADR-005).
func (d *Dispatcher) sanitize(s string, maxLen int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || (r >= 0x7f && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	s = d.redactor.Message(s, maxLen)
	s = urlPattern.ReplaceAllString(s, "[redacted-url]")
	s = ipPattern.ReplaceAllString(s, "[redacted-ip]")
	return d.redactor.Message(s, maxLen)
}

func (d *Dispatcher) post(ctx context.Context, sink, rawURL string, body []byte) {
	log := logf.FromContext(ctx)

	if err := validateEndpointURL(rawURL, d.allowInsecureLoopback); err != nil {
		log.Info("notification skipped", "sink", sink, "errorClass", "invalid_url")
		return
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(body))
	if err != nil {
		log.Info("notification failed", "sink", sink, "errorClass", "request_build_failed")
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "lastseen-operator/v0")

	resp, err := d.client.Do(req)
	if err != nil {
		// Never log err.Error() directly: *url.Error embeds the webhook URL (ADR-005).
		log.Info("notification failed", "sink", sink, "errorClass", classifyHTTPError(err))
		return
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		log.Info("notification rejected", "sink", sink, "errorClass", "http_status", "statusCode", resp.StatusCode)
	}
}

func validateEndpointURL(raw string, allowInsecureLoopback bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return errors.New("malformed url")
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if !allowInsecureLoopback {
			return errors.New("https required")
		}
		host := u.Hostname()
		if host == "localhost" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return errors.New("insecure non-loopback url")
	default:
		return errors.New("unsupported scheme")
	}
}

func classifyHTTPError(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	return "request_failed"
}
