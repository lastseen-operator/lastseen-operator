// Command lastseen-bench runs the falsification and usefulness benchmark.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/lastseen-operator/lastseen-operator/bench"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "lastseen-bench:", err)
		os.Exit(1)
	}
}

func run() error {
	trials := flag.Int("trials-per-family", 30, "trials per scenario family")
	seed := flag.Int64("seed", 20261211, "base RNG seed")
	out := flag.String("out", "", "directory for results.json and RESULTS.md; empty writes no files")
	commit := flag.String("commit", "unknown", "git commit recorded in the results")
	workers := flag.Int("workers", min(runtime.NumCPU(), 4), "parallel trial workers (results do not depend on it)")
	flag.Parse()
	if *trials < 1 {
		return errors.New("--trials-per-family must be at least 1")
	}

	start := time.Now()
	results, err := bench.RunAll(context.Background(), *seed, *trials, *workers)
	if err != nil {
		return err
	}
	meta := bench.CollectMetadata()
	meta.GeneratedAt = start.UTC().Format(time.RFC3339)
	meta.GitCommit, meta.BaseSeed, meta.TrialsPerFamily = *commit, *seed, *trials
	rep := bench.NewReport(meta, results)

	for _, s := range append(rep.Families, rep.Overall) {
		fmt.Printf("%-22s n=%-3d false-safe=%d (95%% upper %.1f%%) false-block=%d/%d\n",
			s.Name, s.N, s.FalseSafe, 100*s.FalseSafeUpper95, s.FalseBlock, s.SafeN)
	}
	fmt.Printf("elapsed %s\n", time.Since(start).Round(time.Millisecond))

	if *out != "" {
		if err := write(*out, rep); err != nil {
			return err
		}
	}
	if v := rep.Violations(); len(v) > 0 {
		for _, s := range v {
			fmt.Fprintln(os.Stderr, s)
		}
		return fmt.Errorf("%d safety invariant violation(s)", len(v))
	}
	return nil
}

func write(dir string, rep bench.Report) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "results.json"), append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "RESULTS.md"), []byte(rep.Markdown()), 0o600)
}
