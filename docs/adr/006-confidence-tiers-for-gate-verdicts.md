# 006. Confidence tiers for gate verdicts

- Status: Accepted
- Date: 2026-12-04
- Deciders: Varun Nair (sole maintainer)

## Context
gateVerdict carries a confidence of High, Medium or Low. The operator cannot see every consumer of a credential: applications may read Secrets through the API, run outside the cluster, or reload files without restarting. Evidence from Kubernetes alone is therefore incomplete by nature.

## Decision
1. The tiers are ordinal. They are not calibrated probabilities. Only the benchmark's measured false-safe rate may support a probabilistic claim (docs/BENCHMARK_SPEC.md).
2. In versions 0.x the operator emits SafeToRevoke only with High confidence. Medium and Low always mean Blocked.
3. High requires all of the following:
   - provider evidence with full coverage for at least the whole observation window plus the provider's known lag, reporting no use of the old credential
   - the observation window, which starts at status.rolledAt, has elapsed
   - every discovered consumer has rolled, and none was truncated from the list
   - every consumer edge is observed, none inferred
   - scheduled consumers (CronJobs) are covered by a window that includes their period and schedule slack
4. Caps. Any of these limits the tier to Medium: partial provider coverage, an inferred edge, truncated consumers, a CronJob whose period exceeds the window. Any of these limits it to Low: provider evidence that is unknown, unsupported or unavailable, or evidence from Kubernetes alone.
5. Kubernetes discovery alone can never produce High, because undiscoverable consumers exist (docs/THREAT_MODEL.md).
6. Every verdict lists its reasons as codes and its assumptions, so a reader can see why the tier is not higher.
7. Changing a rule, a cap or a threshold needs an ADR.

## Consequences
- Most verdicts will be Blocked or Medium, which is the intended fail-closed behaviour.
- The criteria are necessary conditions. The controller's classification (Day 4) may add conditions through an amendment, never remove them.
- Users cannot tune the tiers. Only minObservationWindow and scheduleSlackPercent are configurable.

## Alternatives
- A numeric probability: rejected, nothing calibrates it.
- SafeToRevoke at Medium with a warning: rejected, it invites acting on weak evidence.
- Letting providers set the confidence: rejected, each provider would define it differently.
