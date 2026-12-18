# The verdict model

A `CredentialRotation` ends up with a **verdict**: advice about whether the old
credential can be retired. This page explains what the verdict means and how to
read it. Field-level details are in the
[CredentialRotation reference](../reference/credentialrotation.md).

## Decision

`.status.gateVerdict.decision` is one of two values.

| Decision | Meaning |
|---|---|
| `Blocked` | Lastseen cannot say that retiring the credential is safe. Either something still uses it, or Lastseen lacks the evidence to rule that out. |
| `SafeToRevoke` | Within the limits below, every discovered consumer holds the new credential and the old one showed no use for the observation window. This is advice. In v0.x nothing acts on it. |

!!! note "What `SafeToRevoke` does not mean"
    It does not mean the credential is unused. It means Lastseen found no use with
    the evidence it had. Read the [threat model](../security/threat-model.md) for
    what Lastseen cannot see, and the [benchmark results](../benchmarks/RESULTS.md)
    for cases where it is known to be wrong.

A `Blocked` verdict is the safe default. If a scan fails, the evidence source is
unreachable or the data is incomplete, the verdict is `Blocked`.

## Confidence

`.status.gateVerdict.confidence` is `High`, `Medium` or `Low`. It describes how
complete the evidence was, not how likely the advice is to be right. The tiers
are defined in [ADR-006](../adr/006-confidence-tiers-for-gate-verdicts.md).

## Reasons and assumptions

`reasons` explain why the decision is what it is. `assumptions` have the same
shape and record what the verdict assumed. Each entry has a CamelCase `code`,
such as `OldCredentialStillSeen`, and a short `message` written from a fixed
template. The full list is in [Reason codes](../REASON_CODES.md).

## Consumers and edges

`.status.discoveredConsumers` lists the workloads that reference the target
Secret. Each one has an `edge` (`observed` or `inferred`) that records how the
link to the Secret was established. The [evidence model](../adr/007-evidence-model.md)
defines the difference. `rolledToNewCredential` is true when the consumer started
after distribution.

`referenceKinds` says how the workload refers to the Secret (`env`, `envFrom`,
`volume`, `projected`, `csi` or `imagePullSecret`). For CronJobs, `schedule` is
included, because a job that runs once a night can look idle for a day.

## Phases

`.status.phase` shows how far the rotation has progressed:
`Staged`, `Distributed`, `Rolled`, `Observing`, `Revocable`, `Revoked`,
`RolledBack` and `Failed`.

`Revocable` and `Revoked` exist in the API but cannot be reached in v0.x. A test
asserts this, and an ADR must approve the revocation milestone before it changes.

## The observation window

Lastseen starts watching for use of the old credential once every discovered
consumer holds the new one (`.status.rolledAt`). Two settings in
`spec.revocationPolicy` tune the wait:

- `minObservationWindow` is how long the old credential must show no use. The default is `10m` and the minimum is `1m`.
- `scheduleSlackPercent` widens the wait for scheduled consumers such as CronJobs. The default is `150`.

`.status.firstEligibleAt` records when the current unbroken run of `SafeToRevoke`
verdicts began. Any `Blocked` verdict clears it.

## Shadow mode

The manager runs in shadow mode by default (`--shadow-mode`, default `true`).
[ADR-010](../adr/010-notifications-and-shadow.md) defines what that changes.
`kubectl lastseen report` prints the advisory shadow report for a namespace.

## Reading a verdict from the command line

```bash
kubectl get credentialrotations -n <namespace>
kubectl get credentialrotation <name> -n <namespace> \
  -o jsonpath='{range .status.gateVerdict.reasons[*]}{.code}: {.message}{"\n"}{end}'
```

The machine-readable form is versioned. See [ADR-008](../adr/008-verdict-schema-v1.md).
