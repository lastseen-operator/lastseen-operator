# Revoking the old credential is the riskiest step of a rotation

> **DRAFT. For human review before publication.** Every number below comes from
> `docs/benchmarks/RESULTS.md` (commit `547940a`, seed 20261211, Go 1.26.12,
> AMD Ryzen 5 5600H, 4 cores). The author must re-check each figure against the file
> at the commit being published. Before publishing, also reproduce the three bugs
> yourself: apply the Phase 6 patch, revert `internal/`, run `make bench`, and keep the
> output. There are no adopters, quotes or production numbers in this post, because
> there are none.

Rotating a database credential has two halves. The first half is easy to rehearse:
create the new credential, put it in the Secret, restart the workloads. The second
half is a single command that cannot be taken back: revoke the old credential.

If you got the first half wrong, nothing breaks, because the old credential still
works. If you got it wrong and then run the second half, something that you forgot
fails, usually at a bad time. This post is about how to make that moment less
blind, and about how I tested the tool I built for it.

## The 3 AM failure

Take a Deployment and a CronJob that share one database role. You rotate the
password. The Deployment rolls and is happy. The CronJob runs once a day at 03:00.
It still points at the old Secret key. Nothing is wrong until the old credential is
revoked, and nothing tells you, because the CronJob is not running.

The repository has a small reproduction in `demo/3am-cronjob`. It creates two Secrets
and a suspended `nightly-reconciler` CronJob that still references `db-creds-v1`, and
runs the read-only scan:

```text
kubectl lastseen scan -n lastseen-demo --secret db-creds-v1 --check-keys
```

Before the CronJob is migrated, the scan exits with code 2 and names it. After the
migration, it exits with code 0. That demo is a static reference check. It looks at
pod specs, not at database sessions, and exit code 0 only means no known references
remain in the scanned scope. It does not prove that revoking is harmless, and the
demo says so itself.

A reference scan is the cheap half. The part that is hard to do by hand is the
other question: has anything **actually authenticated** with the old credential
since the rollout, including things that do not run all the time?

## What Lastseen does

Lastseen is a Kubernetes operator that is advisory only. It never revokes, never
edits a Secret and never restarts a workload (ADR-001). Its RBAC has no write verb on
Secrets or workloads, and the Kind smoke test asserts it. For each rotation it
writes a verdict into the status of its own object.

A verdict is `Blocked` or `SafeToRevoke`, with a confidence and reason codes. It
looks at two kinds of evidence:

- the **cluster**: which workloads reference the Secret and whether each one has
  rolled since the new value was distributed;
- the **database**: through `pg_stat_activity`, whether any session still
  authenticates as the old role, and from where.

The observation window is not a fixed number. It is the larger of a configured
minimum and the longest CronJob period times a slack factor. A nightly job stretches
the window to cover a night.

The verdict is also designed to fail closed. A restart of the operator, a failed
sample or a truncated consumer scan all block rather than pass.

## How do you test a tool that says "it's safe"?

The expensive error is a **false go-ahead**: the tool says `SafeToRevoke` while a
legitimate consumer still uses the old credential. A tool like this is only worth
having if that is rare, and "it passed my tests" says little, because I wrote the
tests.

So I wrote a harness that tries to break it. It lives in `bench/` and runs with
`make bench`. It uses the real reconciler, the real rollout and attribution code and
the real PostgreSQL session classification, over a simulated clock, cluster and
`pg_stat_activity`. Ground truth comes only from each scenario's script, never from
the operator's output.

It has four scenario families, with 30 trials each and a recorded random seed per
trial:

1. **Long-period CronJob.** Safe rolled CronJobs against ones that still use the old
   credential, including ones stuck in an unrolled state.
2. **Rogue client.** A pod in another namespace or a client outside the cluster that
   uses the old credential, against clean attributed pods.
3. **Idle pooled connection.** A connection kept open and idle, then used again.
4. **Controller killed mid-window.** A restart that leaves a gap in sampling, and a
   provider outage that does the same.

A false go-ahead is counted when the verdict is `SafeToRevoke` at some moment and the
old credential is used within the following observation window. The harness also
counts the opposite error, a false block, which is what makes a tool noisy.

## The harness found three false go-aheads

Building the harness exposed three real paths to a false go-ahead in the code I had
written. Each one was reproduced by the harness before it was fixed, and a regression
test (`TestFixedHolesStayClosed`) now fails if any of them returns.

1. **Idle pooled connections were invisible.** The session query read `xact_start`,
   which is null for an idle connection. A pooled connection older than the window was
   skipped even when it had just run a query. The query now also reads `state_change`.
2. **Sightings and sampling gaps were forgotten too early.** They were kept for the
   minimum window and not for the CronJob-stretched one. With a CronJob in the
   namespace, a rogue client that had been seen could be forgotten before the verdict
   was evaluated. They are now kept for the whole effective window.
3. **A provider outage left no trace.** A failed sample did not count as a gap, so
   an outage in the middle of the window was not remembered. It is now recorded like
   a restart gap.

I did not find these by thinking harder about the design. I found them because a
script had to say, in advance, what the right answer was.

## The results

The run was `make bench` on the author's VM: 4 families, 30 trials each, 120 in total.

| Group | n | False go-ahead (k/n) | 95% upper bound (exact) |
| --- | --- | --- | --- |
| All trials | 120 | 16/120 (13.3%) | 19.5% |
| Excluding the three known-weakness variants | 101 | 0/101 (0.0%) | 2.9% (rule of three: 3.0%) |

Read the second row with care, because it is the number that would look best in a
headline and it needs its caveat in the same sentence. The 101 trials are the ones
that remain **after I removed the three variants that I know the tool cannot
handle**. They are removed by label, not by outcome, and all 16 false go-aheads are in
them:

| Known weakness | False go-ahead |
| --- | --- |
| A CronJob whose connection is shorter than the 15 second sampling interval | 5/6 |
| An outside client whose connection is shorter than the sampling interval | 4/6 |
| A connection idle for longer than the window, which then resumes | 7/7 |

These are physical limits of the evidence. A session that opens and closes between two
samples leaves no trace in `pg_stat_activity`. A connection that has been idle for longer than
the window looks the same as one that nobody will use again. No sampler built on this
evidence can tell them apart. The documentation lists short connections as a blind spot,
and the benchmark spec predicted the idle case. The
numbers say how often the harness's scripted versions of them fooled the tool: nearly always.

A zero in a count of 101 does not mean zero risk. With no failures in 101 trials, the
exact one-sided 95% upper bound on the rate is 2.9%, and 3/n, the rule of three, gives 3.0%.
It takes about 300 trials per group to reach a bound near 1%. The rates also describe
this scripted mix of variants (five per family, about six trials each), and not what happens in production. Change the
mix and the rates change.

## The cost: the tool is noisy around CronJobs

The other side of the ledger is usefulness. Across 57 scenarios where revoking was in
fact fine, the verdict stayed `Blocked` to the end of the scripted horizon in 0 of 57.
That sounds good, and it hides a second number.

After the earliest moment at which a verdict of `SafeToRevoke` was correct, 675 of
1187 verdicts (56.9%) were still `Blocked`. In the long-period CronJob family it was 68.4%,
and in the rogue-client family, where some trials include a CronJob, 70.3%.

The reason is in the rollout logic. A CronJob that has no running pod is linked to the
Secret by inference, not by observation, and an inferred link blocks the verdict with
`LS-CONSUMER-INFERRED-UNVERIFIED`. So the verdict is only unblocked while one of the
CronJob's pods is running, and flips back to `Blocked` afterwards. An operator who looks at
the wrong minute sees "blocked", and one who looks during a run sees "go".

That is a deliberate fail-closed choice, and it is also a real usability problem. I have
not fixed it, and I do not yet know the right fix, which is why it appears here and not
in a footnote.

## What this does not show

- **The harness is simulated.** Time, the database and the clients are scripted. It can
  only find failure modes that somebody thought to script.
- **The families are four.** Nothing here says anything about consumers that read Secrets
  through the Kubernetes API at runtime, about failover, or about databases other than
  PostgreSQL.
- **30 trials per family is small.** The upper bounds above are wide on purpose.
- **There is no field data.** The tool has no production users that I can cite.

## Try it

```bash
GOFLAGS=-p=1 make bench
GOFLAGS=-p=1 make bench-smoke
make demo
```

`make bench` writes `docs/benchmarks/RESULTS.md` and `results.json`. If it shows a false
go-ahead outside the labelled weaknesses, that is a bug, and I would like the seed.

If you rotate PostgreSQL credentials in Kubernetes and have CronJobs or several services
on one role, a pilot is described in [../design-partners/README.md](../design-partners/README.md).
It starts with a read-only scan and changes nothing.
