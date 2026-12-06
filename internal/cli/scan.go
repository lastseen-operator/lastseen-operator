package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/lastseen-operator/lastseen-operator/internal/discovery"
	"github.com/lastseen-operator/lastseen-operator/internal/verdict"
)

const (
	ExitOK       = 0
	ExitError    = 1
	ExitFindings = 2
)

const JSONSchemaVersion = "lastseen.scan/v1"

const (
	ResultNoKnownConsumers = "NoKnownConsumers"
	ResultConsumersFound   = "ConsumersFound"
	ResultScanIncomplete   = "ScanIncomplete"
)

const (
	KeyStatusComplete       = "Complete"
	KeyStatusMissingKeys    = "MissingKeys"
	KeyStatusSecretNotFound = "SecretNotFound"
	KeyStatusSecretDenied   = "SecretForbidden"
)

const (
	noConsumersSentence = "No known consumers found. This is not a claim that revoking will cause no harm."
	advisorySentence    = "Advisory evidence only. This command never changes anything in the cluster."
	placeholderWindow   = time.Hour
)

type ScanOptions struct {
	Namespace  string
	Secret     string
	Kubeconfig string
	Context    string
	CheckKeys  bool
	Output     string
	Timeout    time.Duration
}

const scanUsage = `Usage: kubectl-lastseen scan --namespace NAMESPACE --secret SECRET [flags]

Read-only scan of one namespace for workloads whose pod templates reference a Secret.
This command never changes anything in the cluster and never reads Secret values.

Flags:
  -n, --namespace string   namespace to scan (required; there is no default)
      --secret string      name of the Secret to look for (required)
      --kubeconfig string  path to a kubeconfig file (default: standard loading rules)
      --context string     kubeconfig context to use
      --check-keys         read key names (never values) of the Secret and report
                           keys that workloads reference but the Secret lacks
  -o, --output string      output format: text or json (default "text")
      --timeout duration   overall timeout (default 15s)

Exit codes:
  0  scan complete, no known consumers found
  1  invalid flags, unreachable API server, or internal error
  2  consumers or blockers found, or the scan is incomplete
`

func ParseScanFlags(args []string) (ScanOptions, error) {
	var o ScanOptions
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.Namespace, "namespace", "", "")
	fs.StringVar(&o.Namespace, "n", "", "")
	fs.StringVar(&o.Secret, "secret", "", "")
	fs.StringVar(&o.Kubeconfig, "kubeconfig", "", "")
	fs.StringVar(&o.Context, "context", "", "")
	fs.BoolVar(&o.CheckKeys, "check-keys", false, "")
	fs.StringVar(&o.Output, "output", "text", "")
	fs.StringVar(&o.Output, "o", "text", "")
	fs.DurationVar(&o.Timeout, "timeout", defaultTimeout, "")
	if err := fs.Parse(args); err != nil {
		return ScanOptions{}, err
	}
	if fs.NArg() > 0 {
		return ScanOptions{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	switch {
	case o.Namespace == "":
		return ScanOptions{}, errors.New("--namespace is required (the scan never falls back to the default namespace)")
	case o.Secret == "":
		return ScanOptions{}, errors.New("--secret is required")
	case o.Output != "text" && o.Output != "json":
		return ScanOptions{}, fmt.Errorf("--output must be text or json, got %q", o.Output)
	case o.Timeout <= 0:
		return ScanOptions{}, errors.New("--timeout must be greater than zero")
	}
	return o, nil
}

func RunScan(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := ParseScanFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(stdout, scrub(scanUsage))
			return ExitOK
		}
		_, _ = fmt.Fprintf(stderr, "kubectl-lastseen: %s\nRun \x27kubectl-lastseen scan --help\x27 for usage.\n", scrub(err.Error()))
		return ExitError
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	cfg, err := NewConfigFromFlags(opts.Kubeconfig, opts.Context)
	if err != nil {
		return fail(stderr, err)
	}
	cfg.Timeout = opts.Timeout
	reader, err := NewAPIReader(cfg)
	if err != nil {
		return fail(stderr, err)
	}
	return Execute(ctx, opts, reader, time.Now(), stdout, stderr)
}

func fail(stderr io.Writer, err error) int {
	_, _ = fmt.Fprintf(stderr, "kubectl-lastseen: %s\n", scrub(err.Error()))
	return ExitError
}

type consumerJSON struct {
	Kind           string   `json:"kind"`
	Name           string   `json:"name"`
	Schedule       string   `json:"schedule,omitempty"`
	Edge           string   `json:"edge"`
	ReferenceKinds []string `json:"referenceKinds"`
}

type scanSection struct {
	Complete  bool           `json:"complete"`
	Truncated bool           `json:"truncated"`
	Forbidden bool           `json:"forbidden"`
	Error     string         `json:"error,omitempty"`
	Consumers []consumerJSON `json:"consumers"`
}

type keyCheck struct {
	Status         string   `json:"status"`
	SecretFound    bool     `json:"secretFound"`
	SecretKeys     []string `json:"secretKeys"`
	ReferencedKeys []string `json:"referencedKeys"`
	MissingKeys    []string `json:"missingKeys"`
}

type report struct {
	SchemaVersion string          `json:"schemaVersion"`
	Namespace     string          `json:"namespace"`
	Secret        string          `json:"secret"`
	Result        string          `json:"result"`
	ExitCode      int             `json:"exitCode"`
	Advisory      string          `json:"advisory"`
	Scan          scanSection     `json:"scan"`
	KeyCheck      *keyCheck       `json:"keyCheck,omitempty"`
	Verdict       json.RawMessage `json:"verdict"`
}

func Execute(ctx context.Context, opts ScanOptions, reader client.Reader, now time.Time, stdout, stderr io.Writer) int {
	ro, err := NewReadOnlyNamespaceClient(reader, opts.Namespace, opts.Secret, opts.CheckKeys)
	if err != nil {
		return fail(stderr, err)
	}

	scanner := &discovery.Scanner{Reader: ro}
	res, scanErr := scanner.Scan(ctx, opts.Namespace, opts.Secret)
	forbidden := false
	if scanErr != nil {
		if !apierrors.IsForbidden(scanErr) {
			return fail(stderr, scanErr)
		}
		forbidden = true
	}

	var kc *keyCheck
	if opts.CheckKeys && scanErr == nil {
		kc, err = runKeyCheck(ctx, ro, opts.Namespace, opts.Secret, res.Consumers)
		if err != nil {
			return fail(stderr, fmt.Errorf("checking key names of Secret %q: %w", opts.Secret, err))
		}
	}
	keysIncomplete := kc != nil && kc.Status != KeyStatusComplete

	complete := !forbidden && !res.Truncated && !keysIncomplete
	exit := ExitOK
	result := ResultNoKnownConsumers
	switch {
	case len(res.Consumers) > 0 || res.Truncated:
		exit, result = ExitFindings, ResultConsumersFound
	case !complete:
		exit, result = ExitFindings, ResultScanIncomplete
	}

	v := verdict.Evaluate(verdict.Input{
		Now:                  now,
		MinObservationWindow: placeholderWindow,
		ScanErr:              forbidden,
		ConsumersTruncated:   res.Truncated,
		Consumers:            toVerdictConsumers(opts.Namespace, res.Consumers),
	})

	rep := &report{
		SchemaVersion: JSONSchemaVersion,
		Namespace:     opts.Namespace,
		Secret:        opts.Secret,
		Result:        result,
		ExitCode:      exit,
		Advisory:      advisorySentence,
		Scan: scanSection{
			Complete:  complete,
			Truncated: res.Truncated,
			Forbidden: forbidden,
			Consumers: toConsumerJSON(res.Consumers),
		},
		KeyCheck: kc,
	}
	if exit == ExitOK {
		rep.Advisory = noConsumersSentence
	}
	if forbidden {
		rep.Scan.Error = scanErr.Error()
	}

	var out string
	if opts.Output == "json" {
		vj, err := verdict.RenderJSON(v)
		if err != nil {
			return fail(stderr, fmt.Errorf("rendering verdict: %w", err))
		}
		rep.Verdict = vj
		b, err := json.MarshalIndent(rep, "", "  ") //nolint:gosec // Secret field holds the Secret name only, never a value
		if err != nil {
			return fail(stderr, fmt.Errorf("rendering JSON: %w", err))
		}
		out = string(b) + "\n"
	} else {
		out = renderText(rep, opts.CheckKeys, v)
	}
	if _, err := io.WriteString(stdout, scrub(out)); err != nil {
		return fail(stderr, fmt.Errorf("writing output: %w", err))
	}
	return exit
}

func toVerdictConsumers(ns string, in []discovery.Consumer) []verdict.Consumer {
	out := make([]verdict.Consumer, 0, len(in))
	for _, c := range in {
		out = append(out, verdict.Consumer{
			Kind:      c.Kind,
			Namespace: ns,
			Name:      c.Name,
			Edge:      c.Edge,
			Rolled:    false,
			Schedule:  c.Schedule,
		})
	}
	return out
}

func toConsumerJSON(in []discovery.Consumer) []consumerJSON {
	out := make([]consumerJSON, 0, len(in))
	for _, c := range in {
		refs := append([]string{}, c.ReferenceKinds...)
		out = append(out, consumerJSON{Kind: c.Kind, Name: c.Name, Schedule: c.Schedule, Edge: c.Edge, ReferenceKinds: refs})
	}
	return out
}

func runKeyCheck(ctx context.Context, ro *ReadOnlyNamespaceClient, ns, name string, consumers []discovery.Consumer) (*keyCheck, error) {
	referenced := referencedKeys(consumers)
	kc := &keyCheck{SecretKeys: []string{}, ReferencedKeys: referenced, MissingKeys: []string{}}

	keys, err := readSecretKeyNames(ctx, ro, ns, name)
	switch {
	case err == nil:
		kc.SecretFound = true
		kc.SecretKeys = keys
		have := make(map[string]struct{}, len(keys))
		for _, k := range keys {
			have[k] = struct{}{}
		}
		for _, k := range referenced {
			if _, ok := have[k]; !ok {
				kc.MissingKeys = append(kc.MissingKeys, k)
			}
		}
		kc.Status = KeyStatusComplete
		if len(kc.MissingKeys) > 0 {
			kc.Status = KeyStatusMissingKeys
		}
	case apierrors.IsNotFound(err):
		kc.Status = KeyStatusSecretNotFound
	case apierrors.IsForbidden(err):
		kc.Status = KeyStatusSecretDenied
	default:
		return nil, err
	}
	return kc, nil
}

func readSecretKeyNames(ctx context.Context, ro *ReadOnlyNamespaceClient, ns, name string) ([]string, error) {
	secret := &corev1.Secret{}
	defer wipeSecret(secret)
	if err := ro.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, secret); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(secret.Data))
	for k := range secret.Data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

func wipeSecret(s *corev1.Secret) {
	for _, v := range s.Data {
		clear(v)
	}
	s.Data = nil
	s.StringData = nil
}
func referencedKeys(consumers []discovery.Consumer) []string {
	set := map[string]struct{}{}
	for _, c := range consumers {
		for _, k := range c.Match.Keys {
			set[string(k)] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
func listOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}
func renderText(r *report, checkKeys bool, v verdict.Verdict) string {
	var b strings.Builder
	b.WriteString("Lastseen scan (read-only, advisory)\n")
	fmt.Fprintf(&b, "Namespace: %s\n", r.Namespace)
	fmt.Fprintf(&b, "Secret: %s\n", r.Secret)
	fmt.Fprintf(&b, "Result: %s\n", r.Result)
	fmt.Fprintf(&b, "Scan complete: %s\n", yesNo(r.Scan.Complete))
	fmt.Fprintf(&b, "Consumers found: %d\n", len(r.Scan.Consumers))
	for i, c := range r.Scan.Consumers {
		refs := listOrNone(c.ReferenceKinds)
		if c.Schedule != "" {
			fmt.Fprintf(&b, "  %d. %s %s (schedule %q; %s link; references: %s)\n", i+1, c.Kind, c.Name, c.Schedule, c.Edge, refs)
		} else {
			fmt.Fprintf(&b, "  %d. %s %s (%s link; references: %s)\n", i+1, c.Kind, c.Name, c.Edge, refs)
		}
	}
	if r.Scan.Truncated {
		b.WriteString("The consumer list was cut short at the scanner limit. More consumers may exist.\n")
	}
	if r.Scan.Forbidden {
		fmt.Fprintf(&b, "Scan error: access was denied for at least one workload kind: %s\n", r.Scan.Error)
	}
	if r.KeyCheck != nil {
		b.WriteString("\nKey check (names only, values are never read)\n")
		fmt.Fprintf(&b, "  Status: %s\n", r.KeyCheck.Status)
		fmt.Fprintf(&b, "  Keys on the Secret: %s\n", listOrNone(r.KeyCheck.SecretKeys))
		fmt.Fprintf(&b, "  Keys referenced by consumers: %s\n", listOrNone(r.KeyCheck.ReferencedKeys))
		fmt.Fprintf(&b, "  Missing keys: %s\n", listOrNone(r.KeyCheck.MissingKeys))
	} else if !checkKeys {
		b.WriteString("\nKey check: not requested (use --check-keys). The Secret itself was not read.\n")
	}
	b.WriteString("\n")
	if r.ExitCode == ExitOK {
		b.WriteString(noConsumersSentence + "\n\n")
		b.WriteString("Blind spots (limits of this check)\n")
		for _, s := range v.BlindSpots {
			fmt.Fprintf(&b, "  - %s\n", s)
		}
		return b.String()
	}
	b.WriteString(verdict.RenderText(v, true))
	return b.String()
}
