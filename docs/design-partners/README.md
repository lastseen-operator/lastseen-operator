# Design partners

Lastseen is a Kubernetes operator that tells you whether it is safe to revoke an
old database credential after a rotation. It is advisory only: it never revokes,
never edits a Secret and never restarts a workload ([ADR-001](../adr/001-advisory-first-and-approval-model.md)).
It is early, it has no known production users and this page is an invitation to
try it carefully, not a claim of adoption.

## The pitch in one page

**The problem.** The last step of a rotation, revoking the old credential, cannot be
undone. The thing that breaks is usually a consumer nobody listed: a CronJob that
runs at 03:00, a second service on the same database role, a laptop script, a pooled
connection that has been idle for hours.

**What Lastseen does.** It compares two kinds of evidence and writes a verdict
(`Blocked` or `SafeToRevoke`, with a confidence and reason codes) into the status of
its own custom resource:

- the cluster: which workloads reference the Secret, and whether each has rolled
  since the new value was distributed;
- the database: through `pg_stat_activity`, whether any session still authenticates
  as the old role, and from where.

**What it is not.** It is not a secret store, a rotator or a restarter. It does not
prove that revoking is harmless. Its blind spots are listed in
[../REASON_CODES.md](../REASON_CODES.md) and [../THREAT_MODEL.md](../THREAT_MODEL.md).

**What the evidence is today.** A scripted benchmark: 120 trials, 4 families. 16 of
120 gave a false go-ahead, all in three variants that the tool is known to miss
(connections shorter than the 15 second sampling interval, and connections idle for
longer than the window). In the other 101 there were none, which bounds the rate
at 2.9% with 95% confidence, for that scripted mix only. About 57% of verdicts
for rotations that were fine to revoke were still `Blocked` after the earliest correct
moment, mostly around CronJobs. Full tables:
[../benchmarks/RESULTS.md](../benchmarks/RESULTS.md).

## Ideal pilot profile

- PostgreSQL on, or reachable from, Kubernetes.
- Several consumers on one database role, **or** CronJobs and batch jobs, ideally
  with schedules longer than a few hours.
- You already rotate, or plan to, and the revoke step makes people nervous.
- A non-production cluster where you can run an operator, and an engineer who can
  read a verdict and tell us when it is wrong.
- You can create a monitoring-only database role with `pg_read_all_stats`.

Not a fit yet: databases other than PostgreSQL, rotation schemes where the old
password stops working the moment the new one is set, and anything that needs the
operator to act for you.

## Zero-telemetry statement

**lastseen-operator sends nothing to its maintainers.** It phones home to zero
endpoints, makes no update checks and collects no usage data. The `kubectl-lastseen`
CLI says the same in its source: it sends no telemetry, makes no update checks and
opens no database connections.

The only network connections the operator makes are:

1. to the Kubernetes API server of the cluster it runs in;
2. to the database hosts that **you** name in a `ProviderConfig`;
3. optionally, to the webhook URLs that **you** pass as operator flags
   (`--notify-webhook-url`, `--notify-slack-webhook-url`, [ADR-010](../adr/010-notifications-and-shadow.md)).
   They are off by default, and an HTTPS-only, no-redirect sender sends a fixed
   payload that has no Secret values.

Your cluster's container runtime pulls the operator image from wherever you host it.
That is outside the operator. You can check all of this: the only use of `net/http`
in non-test code is the notifier, and the code is in this repository.

## What we ask of you, and what we do not

We ask for feedback on false blocks, CronJob patterns and blind spots, using
[FEEDBACK_TEMPLATE.md](FEEDBACK_TEMPLATE.md). We do not ask for Secret values,
connection strings, hostnames, logs or telemetry, and we ask you not to send them.

Start with [SAFETY_CHECKLIST.md](SAFETY_CHECKLIST.md). Stage 1 is a read-only scan.
