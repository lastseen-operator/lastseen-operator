package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	securityv1alpha1 "github.com/lastseen-operator/lastseen-operator/api/v1alpha1"
	"github.com/lastseen-operator/lastseen-operator/internal/verdict"
)

const (
	reportDisclaimer = "Advisory shadow report observed from a single-cluster vantage point; " +
		"no credentials or workloads are modified."

	// staleAfter is how old an evaluation may be before the report stops
	// trusting it. The operator re-evaluates at least once a minute.
	staleAfter = 5 * time.Minute

	outputTable = "table"
	outputJSON  = "json"

	reportUsage = `Usage: kubectl-lastseen report --namespace NAMESPACE [flags]

Read-only advisory report built from CredentialRotation status.

Flags:
  -n, --namespace string   namespace to report on (required)
      --kubeconfig string  path to a kubeconfig file (default: standard loading rules)
      --context string     kubeconfig context to use
  -o, --output string      output format: table or json (default "table")
      --timeout duration   overall timeout (default 15s)

Exit codes:
  0  every rotation has no known blockers
  1  invalid flags, unreachable API server, or internal error
  2  blockers found, or the namespace has no CredentialRotation
`
)

// ReportOptions are the flags of the report command.
type ReportOptions struct {
	Namespace  string
	Kubeconfig string
	Context    string
	Output     string
	Timeout    time.Duration
}

// ParseReportFlags validates the report flags.
func ParseReportFlags(args []string) (ReportOptions, error) {
	var o ReportOptions
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.Namespace, "namespace", "", "")
	fs.StringVar(&o.Namespace, "n", "", "")
	fs.StringVar(&o.Kubeconfig, "kubeconfig", "", "")
	fs.StringVar(&o.Context, "context", "", "")
	fs.StringVar(&o.Output, "output", outputTable, "")
	fs.StringVar(&o.Output, "o", outputTable, "")
	fs.DurationVar(&o.Timeout, "timeout", defaultTimeout, "")
	if err := fs.Parse(args); err != nil {
		return ReportOptions{}, err
	}
	switch {
	case fs.NArg() > 0:
		return ReportOptions{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	case o.Namespace == "":
		return ReportOptions{}, errors.New("--namespace is required")
	case o.Output != outputTable && o.Output != outputJSON:
		return ReportOptions{}, fmt.Errorf("--output must be table or json, got %q", o.Output)
	case o.Timeout <= 0:
		return ReportOptions{}, errors.New("--timeout must be greater than zero")
	}
	return o, nil
}

// RunReport is the entry point of the report command.
func RunReport(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := ParseReportFlags(args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.WriteString(stdout, reportUsage)
			return ExitOK
		}
		return fail(stderr, err)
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
	return ExecuteReport(ctx, opts, reader, time.Now(), stdout, stderr)
}

// ExecuteReport lists the rotations of one namespace and renders them.
func ExecuteReport(
	ctx context.Context, opts ReportOptions, reader client.Reader, now time.Time, stdout, stderr io.Writer,
) int {
	ro, err := NewReadOnlyNamespaceClient(reader, opts.Namespace, "", false)
	if err != nil {
		return fail(stderr, err)
	}
	var list securityv1alpha1.CredentialRotationList
	if err := ro.List(ctx, &list, client.InNamespace(opts.Namespace)); err != nil {
		return fail(stderr, fmt.Errorf("listing CredentialRotations: %w", err))
	}
	slices.SortFunc(list.Items, func(a, b securityv1alpha1.CredentialRotation) int {
		return strings.Compare(a.Name, b.Name)
	})

	exit := ExitOK
	if len(list.Items) == 0 {
		exit = ExitFindings
	}
	docs := make([]verdict.ExportDocument, 0, len(list.Items))
	for i := range list.Items {
		doc := verdict.NewExportDocument(exportInput(&list.Items[i], now))
		if doc.Decision != verdict.ExportNoKnownBlockers {
			exit = ExitFindings
		}
		docs = append(docs, doc)
	}

	var out string
	if opts.Output == outputJSON {
		b, err := json.MarshalIndent(docs, "", "  ")
		if err != nil {
			return fail(stderr, fmt.Errorf("rendering JSON: %w", err))
		}
		out = string(b) + "\n"
		_, _ = fmt.Fprintln(stderr, reportDisclaimer)
	} else {
		out = renderReport(scrub(opts.Namespace), docs)
	}
	if _, err := io.WriteString(stdout, out); err != nil {
		return fail(stderr, fmt.Errorf("writing output: %w", err))
	}
	return exit
}

// exportInput maps status to the export. A stale or unevaluated status is
// reported as Blocked, so a stopped operator cannot look healthy.
func exportInput(cr *securityv1alpha1.CredentialRotation, now time.Time) verdict.ExportInput {
	st := cr.Status
	in := verdict.ExportInput{
		Rotation: verdict.ExportRotation{Name: cr.Name, Namespace: cr.Namespace},
		Phase:    string(st.Phase),
		Decision: verdict.DecisionBlocked,
	}
	if st.FirstEligibleAt != nil {
		t := st.FirstEligibleAt.Time
		in.FirstEligibleAt = &t
	}
	for _, c := range st.DiscoveredConsumers {
		in.Consumers = append(in.Consumers, verdict.ExportConsumer{
			Kind: string(c.Kind), Name: c.Name, Edge: string(c.Edge), Rolled: c.RolledToNewCredential,
		})
	}

	problem := ""
	gv := st.GateVerdict
	switch {
	case gv == nil || gv.EvaluatedAt == nil:
		problem = "The operator has not evaluated this rotation yet."
	case st.ObservedGeneration != cr.Generation:
		problem = "The status does not match the latest spec."
	case now.Sub(gv.EvaluatedAt.Time) > staleAfter:
		problem = "The last evaluation is older than 5m. The operator may not be running."
	}
	if gv != nil {
		in.Decision = verdict.Decision(gv.Decision)
		in.Confidence = verdict.Confidence(gv.Confidence)
		if gv.EvaluatedAt != nil {
			t := gv.EvaluatedAt.Time
			in.EvaluatedAt = &t
		}
		for _, r := range gv.Reasons {
			// Status messages have the form "LS-CODE: evidence".
			code, evidence, _ := strings.Cut(r.Message, ": ")
			in.Reasons = append(in.Reasons, verdict.Reason{Code: verdict.Code(code), Evidence: evidence})
		}
	}
	if problem != "" {
		in.Decision, in.Confidence = verdict.DecisionBlocked, verdict.ConfidenceLow
		in.Reasons = append(in.Reasons, verdict.Reason{Code: verdict.CodeEvidenceUnavailable, Evidence: problem})
	}
	return in
}

func renderReport(namespace string, docs []verdict.ExportDocument) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nNamespace: %s\n", reportDisclaimer, namespace)
	if len(docs) == 0 {
		b.WriteString("No CredentialRotation objects found, so nothing was assessed.\n")
	}
	for _, d := range docs {
		fmt.Fprintf(&b, "\n%s (phase %s, confidence %s)\n", d.Rotation.Name, d.Phase, d.Confidence)
		if d.Decision == verdict.ExportNoKnownBlockers && d.FirstEligibleAt != nil {
			fmt.Fprintf(&b, "  would have had no known blockers since %s\n", *d.FirstEligibleAt)
			continue
		}
		if len(d.Reasons) == 0 {
			b.WriteString("  no start time is recorded yet; treat as blocked\n")
		}
		for _, r := range d.Reasons {
			fmt.Fprintf(&b, "  blocked: %s: %s\n", r.Code, r.Evidence)
		}
	}
	fmt.Fprintf(&b, "\n%s\n", reportDisclaimer)
	return b.String()
}
