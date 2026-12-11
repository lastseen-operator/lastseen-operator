// Command kubectl-lastseen is the read-only Lastseen CLI. It sends no telemetry,
// makes no update checks and opens no database connections.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/lastseen-operator/lastseen-operator/internal/cli"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const usage = `Usage: kubectl-lastseen <command> [flags]

Commands:
  scan     read-only scan of one namespace for consumers of a Secret
  report   advisory shadow report for the CredentialRotations in a namespace
  version  print the version

Run 'kubectl-lastseen <command> --help' for the flags.
Exit codes: 0 no known consumers or blockers, 1 error,
2 consumers or blockers found, or nothing could be assessed.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprint(stderr, usage)
		return cli.ExitError
	}
	switch args[0] {
	case "scan":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return cli.RunScan(ctx, args[1:], stdout, stderr)
	case "report":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return cli.RunReport(ctx, args[1:], stdout, stderr)
	case "version", "--version":
		_, _ = fmt.Fprintf(stdout, "kubectl-lastseen %s\n", version)
		return cli.ExitOK
	case "help", "-h", "--help":
		_, _ = fmt.Fprint(stdout, usage)
		return cli.ExitOK
	default:
		_, _ = fmt.Fprintf(stderr, "kubectl-lastseen: unknown command %q\n\n%s", args[0], usage)
		return cli.ExitError
	}
}
