# Reason codes

> This file is generated from `internal/verdict/codes.go`. Do not edit it by hand.
> Regenerate it with `go test ./internal/verdict -update-docs`.

A blocked verdict lists one or more of these codes, highest precedence first (ADR-008). Evidence text is built from counts and workload names only. It never contains Secret values, client addresses, SQL text or raw database errors.

## Blocking reason codes

| Precedence | Code | What it means | Evidence text | What to do next |
| --- | --- | --- | --- | --- |
| 1 | `LS-OLD-CREDENTIAL-ACTIVE` | The old credential is still in use by an active database session. | `<count> active session(s) were still using the old credential.` | Wait for these sessions to end, or restart the workloads that hold them, then run the check again. |
| 2 | `LS-POOLED-SESSION-ACTIVE` | Active or idle sessions routed through a configured connection pooler still use the old credential. | `<count> session(s) routed through a trusted connection pooler still hold the old credential.` | Migrate the client workloads to the new credential, then reload or drain the pooler (for example PAUSE/RESUME or RELOAD in PgBouncer, or cycle RDS Proxy connections) and check again. |
| 3 | `LS-UNATTRIBUTED-CLIENT` | Some connections using the old credential could not be tied to a known workload. | `<count> session(s) using the old credential could not be matched to any known workload.` | Find what is making these connections (for example a job or tool outside the cluster) and move it to the new credential. |
| 4 | `LS-AMBIGUOUS-ATTRIBUTION` | Some connections using the old credential could belong to more than one workload. | `<count> session(s) matched more than one possible workload.` | Work out which workload owns each connection, for example by giving each workload its own database user. |
| 5 | `LS-OLD-KEY-REFERENCED` | At least one workload still references the old Secret key. | `<count> workload(s) still reference the old key: <consumers>.` | Change each listed workload to reference only the new key, redeploy it, then check again. |
| 6 | `LS-DUAL-KEY-REFERENCE` | At least one workload references both the old and the new Secret key. | `<count> workload(s) reference both keys: <consumers>.` | Remove the old key reference from each listed workload, redeploy it, then check again. |
| 7 | `LS-CONSUMER-UNROLLED` | At least one workload that reads this credential has not picked up the new one. | `<count> workload(s) have not rolled to the new credential: <consumers>.` | Restart or redeploy the listed workloads so they load the new credential, record the rollout, then check again. |
| 8 | `LS-CONSUMER-INFERRED-UNVERIFIED` | At least one workload is linked to this credential by inference, not by direct observation. | `<count> workload(s) are linked by inference only: <consumers>.` | Confirm each listed link by hand or add direct observation, then check again. |
| 9 | `LS-KEY-USAGE-UNOBSERVABLE` | Which Secret key some workloads use cannot be told, so old key use cannot be ruled out. | `<count> workload(s) do not show which key they use: <consumers>.` | Reference the new key by name (env secretKeyRef or volume items) instead of the whole Secret, then check again. |
| 10 | `LS-EXTERNALLY-MANAGED` | Another system manages this credential, so not every consumer can be seen from this cluster. | `This credential is marked as managed outside this operator.` | Ask the owner of the managing system to confirm that nothing still uses the old credential. |
| 11 | `LS-EVIDENCE-UNAVAILABLE` | Evidence needed to judge this credential is missing, failed, or incomplete. | `Missing or incomplete evidence: <detail>` | Fix the problem named in the evidence (for example restore database access or the sampler permission), then check again. |
| 12 | `LS-WINDOW-NOT-ELAPSED` | The observation window that starts at the rollout has not finished. | `Observation window: <detail>` | Wait until the window ends, then check again. Do not shorten the window. |

## Missing evidence tokens

| Token | What it means |
| --- | --- |
| `PROVIDER_UNREACHABLE` | The database provider could not be reached. |
| `SAMPLER_PRIVILEGE_MISSING` | The sampler lacks the permission it needs to see sessions (pg_read_all_stats). |
| `SAMPLING_GAP` | Sampling paused or failed for longer than the allowed gap. |
| `INSUFFICIENT_SAMPLES` | Sampling did not cover the whole observation window. |
| `UNSUPPORTED_ROTATION_MODE` | This rotation mode is not supported by the provider check. |
| `CONSUMER_SCAN_TRUNCATED` | The list of consumers was cut short, so some may be missing. |
| `CONSUMER_SCAN_FAILED` | Scanning the cluster for consumers failed. |

## Blind spots

These limits apply to every verdict.

- Clients outside the cluster (laptops, scripts, other clusters) are seen only if they connect to the database while sampling is running.
- Sampling is periodic (every 15 seconds), so a connection shorter than the sampling interval can be missed.
- A workload that uses the credential less often than the observation window may not be seen.
- Consumers that read Secrets through the Kubernetes API at runtime, with no visible mount or reference, may not be discovered.
- Copies of the credential in other systems (CI, vaults, config files) are not visible to this operator.
- For irregular CronJob schedules (for example month-end), the period is measured from one pair of upcoming runs and may be shorter than the longest real gap.
- This result is advisory evidence. It does not prove that revoking the old credential will cause no outage.
