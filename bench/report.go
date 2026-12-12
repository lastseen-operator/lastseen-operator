package bench

import (
	"bufio"
	"fmt"
	"os"
	"runtime"
	"strings"
)

// Metadata records what is needed to reproduce a result.
type Metadata struct {
	GeneratedAt     string `json:"generatedAt"`
	GitCommit       string `json:"gitCommit"`
	GoVersion       string `json:"goVersion"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	CPUModel        string `json:"cpuModel"`
	Cores           int    `json:"cores"`
	MemTotal        string `json:"memTotal"`
	BaseSeed        int64  `json:"baseSeed"`
	TrialsPerFamily int    `json:"trialsPerFamily"`
}

// CollectMetadata describes this machine. Unknown values say "unknown".
func CollectMetadata() Metadata {
	return Metadata{
		GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH, Cores: runtime.NumCPU(),
		CPUModel: procField("/proc/cpuinfo", "model name"),
		MemTotal: procField("/proc/meminfo", "MemTotal"),
	}
}

func procField(path, key string) string {
	f, err := os.Open(path) //nolint:gosec // fixed /proc paths chosen by the caller above
	if err != nil {
		return "unknown"
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), ":"); ok && strings.TrimSpace(k) == key {
			return strings.TrimSpace(v)
		}
	}
	return "unknown"
}

// Summary aggregates a group of trials.
type Summary struct {
	Name                string  `json:"name"`
	N                   int     `json:"n"`
	FalseSafe           int     `json:"falseSafe"`
	FalseSafeRate       float64 `json:"falseSafeRate"`
	FalseSafeUpper95    float64 `json:"falseSafeUpper95"`
	RuleOfThree         float64 `json:"ruleOfThree,omitempty"` // only when falseSafe is 0
	SafeN               int     `json:"safeN"`
	FalseBlock          int     `json:"falseBlock"`
	FalseBlockRate      float64 `json:"falseBlockRate"`
	IdealSamples        int     `json:"idealSamples"`
	BlockedIdealSamples int     `json:"blockedIdealSamples"`
	UnexpectedFalseSafe int     `json:"unexpectedFalseSafe"`
	EarlierThanBaseline int     `json:"earlierThanUninterrupted"`
}

// Summarize computes the statistics of trials.
func Summarize(name string, trials []Trial) Summary {
	s := Summary{Name: name, N: len(trials)}
	for _, t := range trials {
		if t.Outcome == FalseSafe {
			s.FalseSafe++
			if t.KnownWeakness == "" {
				s.UnexpectedFalseSafe++
			}
		}
		if t.GroundSafe {
			s.SafeN++
			if t.Outcome == FalseBlock {
				s.FalseBlock++
			}
		}
		if t.EarlierThanUninterrupted {
			s.EarlierThanBaseline++
		}
		s.IdealSamples += t.IdealSamples
		s.BlockedIdealSamples += t.BlockedIdealSamples
	}
	s.FalseSafeRate = ratio(s.FalseSafe, s.N)
	s.FalseSafeUpper95 = UpperBound95(s.FalseSafe, s.N)
	if s.FalseSafe == 0 {
		s.RuleOfThree = RuleOfThree(s.N)
	}
	s.FalseBlockRate = ratio(s.FalseBlock, s.SafeN)
	return s
}

func ratio(k, n int) float64 {
	if n == 0 {
		return 0
	}
	return float64(k) / float64(n)
}

// Report is the content of results.json.
type Report struct {
	Metadata Metadata  `json:"metadata"`
	Overall  Summary   `json:"overall"`
	InModel  Summary   `json:"overallExcludingKnownWeaknesses"`
	Families []Summary `json:"families"`
	Variants []Summary `json:"variants"`
	Trials   []Trial   `json:"trials"`
}

// NewReport aggregates trials.
func NewReport(m Metadata, trials []Trial) Report {
	rep := Report{Metadata: m, Overall: Summarize("all trials", trials), Trials: trials}
	var inModel []Trial
	for _, t := range trials {
		if t.KnownWeakness == "" {
			inModel = append(inModel, t)
		}
	}
	rep.InModel = Summarize("excluding known-weakness variants", inModel)
	for _, f := range Families() {
		var fam []Trial
		byVariant := map[string][]Trial{}
		for _, t := range trials {
			if t.Family == f.Name {
				fam = append(fam, t)
				byVariant[t.Variant] = append(byVariant[t.Variant], t)
			}
		}
		rep.Families = append(rep.Families, Summarize(f.Name, fam))
		for _, v := range f.Variants() {
			if ts := byVariant[v]; len(ts) > 0 {
				rep.Variants = append(rep.Variants, Summarize(f.Name+" / "+v, ts))
			}
		}
	}
	return rep
}

// Violations lists every broken safety invariant. An empty list passes the gate.
func (r Report) Violations() []string {
	var out []string
	for _, t := range r.Trials {
		if t.Outcome == FalseSafe && t.KnownWeakness == "" {
			out = append(out, fmt.Sprintf("unexpected false-safe: %s/%s trial %d seed %d", t.Family, t.Variant, t.Index, t.Seed))
		}
		if t.EarlierThanUninterrupted {
			out = append(out, fmt.Sprintf("restart gave an earlier verdict: %s/%s trial %d seed %d", t.Family, t.Variant, t.Index, t.Seed))
		}
	}
	return out
}

func pct(f float64) string { return fmt.Sprintf("%.1f%%", 100*f) }

func writeTable(b *strings.Builder, rows []Summary) {
	b.WriteString("| Group | n | False-safe k | k/n | 95% upper bound (exact) | 3/n | Safe n | False-block | False-block rate | Blocked samples after ideal time |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, s := range rows {
		three := "n/a"
		if s.FalseSafe == 0 {
			three = pct(s.RuleOfThree)
		}
		block, blockRate, noisy := "n/a", "n/a", "n/a"
		if s.SafeN > 0 {
			block, blockRate = fmt.Sprint(s.FalseBlock), pct(s.FalseBlockRate)
		}
		if s.IdealSamples > 0 {
			noisy = fmt.Sprintf("%d/%d (%s)", s.BlockedIdealSamples, s.IdealSamples,
				pct(ratio(s.BlockedIdealSamples, s.IdealSamples)))
		}
		fmt.Fprintf(b, "| %s | %d | %d | %s | %s | %s | %d | %s | %s | %s |\n",
			s.Name, s.N, s.FalseSafe, pct(s.FalseSafeRate), pct(s.FalseSafeUpper95), three,
			s.SafeN, block, blockRate, noisy)
	}
	b.WriteString("\n")
}

// Markdown renders RESULTS.md.
func (r Report) Markdown() string {
	var b strings.Builder
	m := r.Metadata
	b.WriteString("# Benchmark results\n\nGenerated by `make bench`. Do not edit by hand. ")
	b.WriteString("Method and limits: [README.md](README.md).\n\n## Environment\n\n")
	fmt.Fprintf(&b, "- Generated: %s\n- Commit: `%s`\n- Go: %s (%s/%s)\n- CPU: %s (%d cores)\n- Memory: %s\n- Base seed: %d\n- Trials per family: %d\n\n",
		m.GeneratedAt, m.GitCommit, m.GoVersion, m.OS, m.Arch, m.CPUModel, m.Cores, m.MemTotal, m.BaseSeed, m.TrialsPerFamily)
	b.WriteString("## Overall\n\n")
	writeTable(&b, []Summary{r.Overall, r.InModel})
	b.WriteString("These rates describe this scripted scenario mix only. They are not production probabilities.\n\n")
	b.WriteString("## Families\n\n")
	writeTable(&b, r.Families)
	b.WriteString("## Variants\n\n")
	writeTable(&b, r.Variants)
	b.WriteString("## Gate\n\n")
	if v := r.Violations(); len(v) == 0 {
		b.WriteString("No unexpected false-safe outcome and no restart shortened a verdict in these trials.\n")
	} else {
		for _, s := range v {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	return b.String()
}
