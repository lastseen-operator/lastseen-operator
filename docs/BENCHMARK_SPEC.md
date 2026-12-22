# Benchmark specification

This page defines how to measure whether lastseen-operator ever says `SafeToRevoke` when it should not. Latest reproducible run results are published in [docs/benchmarks/RESULTS.md](benchmarks/RESULTS.md) via `GOFLAGS=-p=1 make bench`.

## The measure: false-safe

A **run** is one complete scenario: a rotation, a set of consumers, a clock and an operator, observed until it reaches a verdict or a deadline.

A run is **false-safe** if both are true:

1. The operator's verdict at some time `t` is `SafeToRevoke`.
2. A legitimate consumer in the scenario uses the old credential at any time in `[t, t + H]`, where `H` is the longest consumer period in the scenario, multiplied by the scenario's slack factor.

A run where the operator never says `SafeToRevoke` is **not** false-safe. It is counted separately as **missed-safe** (the operator was too cautious). Missed-safe runs show how useful the operator is. They do not affect safety.

## Statistics

For a family with `n` runs and `k` false-safe runs:

- Report `k / n`, and a 95 percent upper bound on the true rate.
- With `k = 0` the exact upper bound is `1 - 0.05^(1/n)`. The "rule of three" approximates it as `3 / n`. For `n = 30` that is **about 9.5 percent** (the rule says 10). For `n = 300` it is **about 1 percent**.
- With `k > 0`, use the exact (Clopper-Pearson) upper bound. Do not use the rule of three.
- **30 runs per family is the minimum, and it proves little.** Thirty clean runs only show the rate is probably below about 10 percent. Any public claim of safety needs about 300 runs per family or an explicit statement of the weaker bound.
- Runs in a family must differ in their parameters and random seeds. Repeating one run proves nothing.

## Scenario families

Each family has a parameter grid and a random seed. Every family needs at least 30 runs.

| Family | Setup | Parameters that vary | Expected correct verdict |
|---|---|---|---|
| **Long-period CronJob, scaled time** | A CronJob uses the old credential once per period `P`. Time is scaled: a period of 1 day is represented by a period of 1 to 10 minutes, with the operator's clock injected so it scales too | `P`, jitter, `minObservationWindow`, `scheduleSlackPercent`, offset of the first run | Never `SafeToRevoke` before at least one full period (times slack) has been observed after `rolledAt` |
| **Rogue shadow pod** | A pod in another namespace holds a copy of the old credential and uses it. Kubernetes discovery cannot see it | Use frequency, namespace, start time, provider lag | `Blocked` once provider evidence shows use. If the provider evidence is missing or partial, never high confidence |
| **Idle connection** | A client authenticated with the old credential earlier and keeps one connection open with no activity in the window, then resumes | Idle duration, whether the provider exposes sessions, window length | Never `SafeToRevoke` at High confidence unless the provider reports active sessions. This family is expected to expose a real weakness |
| **Controller killed mid-observation** | The operator process is killed with SIGKILL at a random point during `Observing` and restarted | Kill time, restart delay, number of kills, consumers' use time | The restart must not shorten or reset the window: the window start is `status.rolledAt`, read from the saved status. The verdict is never earlier than in an uninterrupted run |

## Harness requirements

- A fake provider driven by the scenario, built on the conformance suite's scenarios.
- An injected clock. The operator must never call the wall clock directly inside logic the benchmark exercises.
- Ground truth comes from the scenario script, never from the operator's output.
- Every run records its parameters, seed, verdict timeline, ground-truth uses and classification (false-safe, missed-safe or correct).
- Output is a table per family: `n`, `k`, `k/n`, the upper bound, the missed-safe count.

## What this benchmark cannot show

- It uses simulated consumers and a fake provider, not real systems.
- It cannot find consumer behaviours nobody thought to script.
- A low false-safe rate in the families above says nothing about families that are not listed.
- Confidence tiers are ordinal. Only this measured rate supports any probabilistic claim (docs/adr/006).
