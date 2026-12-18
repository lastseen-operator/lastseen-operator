# Threat model and honest limits

Status: draft for version 0.x. Revisit at every milestone. This page lists what the project does not and cannot prove. Anything not listed as enforced should be assumed unverified.

## What lastseen-operator is

An advisory-only Kubernetes operator. It reads provider usage records and cluster state and reports whether revoking an old credential looks safe. In versions 0.x it never revokes, deletes or alters a credential, never restarts workloads, and never reads application Secrets (docs/adr/001).

## Assets

| Asset | Why it matters |
|---|---|
| The audit credential (one Secret, in the operator's namespace) | It can read usage records at a provider |
| The verdict | Someone may act on it by revoking a credential |
| Application credentials being rotated | The operator never holds their values |
| Provider usage records | They reveal who uses which identity, and when |

## Trust boundaries

1. People with access to a namespace, and the operator.
2. The operator and the Kubernetes API server.
3. The operator and the provider's network endpoint.
4. The operator's namespace and application namespaces.
5. Logs, Events and status, and everyone who can read them.

## STRIDE

| Threat | Example | What reduces it | What remains |
|---|---|---|---|
| Spoofing | A fake database endpoint receives the audit credential | `sslMode` is limited to `require`, `verify-ca` and `verify-full`; ProviderConfig is cluster-scoped, so only administrators set the host | `require` encrypts but does not check the server's identity; use `verify-full` |
| Tampering | A user sets `spec.distributedAt` to a false time | It can be set once only; it is documented as a user claim | A false claim cannot be corrected in place or detected |
| Tampering | Someone edits a ProviderConfig host to point at their server | Only cluster administrators can write it | An administrator can still redirect the audit credential |
| Repudiation | Nobody knows who asserted a distribution time | API server audit logs; the field is immutable once set | Only as good as the cluster's audit policy |
| Information disclosure | A secret reaches a log, Event or status | No Secret access, no free-form fields, fixed message templates, redaction (docs/adr/005) | The redaction limits below |
| Information disclosure | A user learns when another team's identity was last used | `allowedNamespaces` (see the confused-deputy section) | It limits who may use a ProviderConfig, not which identities |
| Denial of service | Many rotations exhaust a provider's rate limit | `ErrRateLimited` backoff; bounded status size | One provider connection is shared by all rotations that use it |
| Denial of service | A weak audit credential cannot be redacted, so the operator stops | Failing closed is deliberate: the reason code `CredentialNotRedactable` says what to do | The operator is unavailable until the credential is replaced |
| Elevation of privilege | The operator's token is stolen | No write verbs; one namespaced Secret read; no application Secret access | The attacker can read the audit credential, so it must be read-only at the provider |

## Confused-deputy analysis

The operator reads usage records using its own audit credential on behalf of whoever creates a `CredentialRotation`. A user in a tenant namespace could try to use that authority for a question they should not be able to ask.

- **Attack 1: using another team's ProviderConfig.** `ProviderConfig` is cluster-scoped. `spec.allowedNamespaces` lists the namespaces that may use it. CEL cannot look at other objects, so **the reconciler** enforces it. A rotation in a namespace that is not listed is reported as failed and no provider request is made. A reconciler bug could bypass this (limit 10).
- **Attack 2: asking about someone else's identity.** `allowedNamespaces` does not restrict `spec.target.identity`. A user in an allowed namespace can name any identity the audit credential can see, and learn when it was last used. **Mitigation:** create one ProviderConfig per team and give its audit credential access to that team's identities only. The operator cannot enforce this.
- **Attack 3: pointing the operator at a hostile endpoint.** Only administrators can write a ProviderConfig. Validation rejects connection strings in `host`, but it cannot tell a legitimate host from a hostile one.

## Enforced mechanically

- The controller's ClusterRole has no write access to Secrets, workloads or providers. `hack/check-rbac.sh` fails on wildcards, and on `delete`, `deletecollection`, `escalate`, `bind`, `impersonate` and `secrets`. A full allow-list test of write verbs is planned.
- Phases `Revocable` and `Revoked` exist in the API but are unreachable. A test for this is planned with the reconciler.
- Validation limits (list sizes, string lengths, immutable fields) are enforced by the API server and covered by envtest tests.
- Providers must pass the conformance suite, which plants a canary secret and fails if it appears anywhere (`internal/provider/conformance`).

## Known limits

1. Provider records can be late, partial or short-lived. "No use seen" is not evidence of non-use unless coverage is complete for the whole window. The provider interface reports coverage and lag, and incomplete evidence is reported as unknown (docs/adr/004).
2. The audit credential is the most sensitive item. The operator reads one Secret, in its own namespace, holding a read-only audit credential. The operator cannot verify that it really is read-only at the provider. Users must create it that way (docs/adr/001, 003).
3. Kubernetes RBAC cannot limit a Secret read to its metadata. For that reason the operator has no access to application Secrets at all (docs/adr/001).
4. Without reading Secrets, the operator cannot tell whether a Secret key was changed, or when.
5. Workloads that use `envFrom` or mount a whole Secret expose no key names. For them, distribution is a claim made by the user in `spec.distributedAt`, and rollout is judged from container start times. The claim cannot be verified (docs/adr/002).
6. A wrongly entered `spec.distributedAt` cannot be corrected in place. The object must be recreated.
7. Applications that reload mounted Secret files without restarting are not recognised as rolled. Mounts that use `subPath` are not updated by the kubelet.
8. Consumers outside the cluster are visible only through provider telemetry.
9. At most 50 consumers are listed in status. Larger sets are marked as truncated.
10. The allowed-namespaces check on ProviderConfig is enforced by the reconciler, not by admission. A reconciler bug could bypass it.
11. Status text comes from fixed templates, never from provider output. This is a design rule that tests must keep enforcing. It is not yet proven by a test.
12. The scaffolded admin, editor and viewer roles in `config/rbac` are for human users. The admin role grants all verbs on the project's own resources. They are not bound to the controller.

### Limits of redaction (defence in depth, docs/adr/005)

13. Redacting a base64 value that sits inside a larger base64 blob leaves one to three boundary characters visible. That leaks a few bits.
14. Numeric log values are not redacted. A numeric secret logged as a number passes through (a test pins this behaviour).
15. A secret split across two fields or log lines, compressed, encrypted or hashed is not recognised.
16. Redaction can remove ordinary text that equals a registered value. Values with fewer than 4 distinct bytes, or fewer than 8 bytes, are refused (reason code `CredentialNotRedactable`).
17. Only output that goes through the redacting log sink and the message helper is covered. A library that writes to standard output or uses another logger bypasses it.
18. Registered secrets live in the process's memory, and so do the registry's copies of their encoded forms.

### Undiscoverable consumers

Some consumers of a credential cannot be found by looking at Kubernetes:

- applications that read Secrets through the Kubernetes API at run time (no mention in any pod spec)
- clients outside the cluster, and CI systems
- copies of the credential in another namespace, another cluster or someone's notes
- long-lived connections that authenticated once and now sit idle

**Consequence: Kubernetes discovery alone can never produce high confidence that revoking is safe.** A workload list that is complete for the cluster is still silent about everything above. Only provider evidence that covers the whole window can raise confidence, and even that cannot see an idle connection that used no records (docs/adr/006).

### Limits of workload discovery

19. The scanner reads the pod templates of Deployments, StatefulSets, DaemonSets, CronJobs and Jobs only. Bare Pods, ReplicaSets, ReplicationControllers and custom workload kinds (for example Argo Rollouts, Knative services, or resources owned by other operators) are not scanned. A test pins the bare Pod case.
20. A reference is found by the Secret's name. A copy of the credential under another name, or in another namespace or cluster, is invisible.
21. Several older in-tree volume types can name a Secret (for example azureFile, cephfs, rbd, iscsi, flexVolume, scaleIO, storageos, cinder). They are not inspected. UNVERIFIED: check the current PodSpec API reference for the full list.
22. CSI drivers that read Secrets through their own resources (for example a SecretProviderClass) are invisible. Only `nodePublishSecretRef` is read.
23. References created by annotations or by an injecting webhook are not visible in the template.
24. A template says what **new** pods will use, not what the **running** pods use. Rollout checks are a separate step.
25. A finished Job that is not owned by a CronJob is still reported as a consumer. It cannot use the Secret again, but the scanner does not yet tell finished and active Jobs apart.
26. A Job that uses the Secret the same way as its CronJob is folded into the CronJob. A Job that has since been deleted and recreated from the same template is indistinguishable from the CronJob's own use.
27. The scanner reports at most 500 matching consumers. More than that is reported as truncated, and truncation lowers confidence (docs/adr/006).

## Out of scope in 0.x

Revoking credentials, rotating secrets, restarting workloads, and any action on a provider.

## PostgreSQL Monitoring Role & `AdminSecretRef` Security Posture

`ProviderConfig.spec.adminSecretRef` MUST reference a dedicated, monitoring-only PostgreSQL role — **never** a superuser, database owner, or DDL/DML role.

* **Minimum required grants:** `LOGIN`, `CONNECT` on the target database, and membership in the built-in `pg_read_all_stats` role (`GRANT pg_read_all_stats TO <monitor_role>`).
* **Why `pg_read_all_stats` is mandatory (fail-closed preflight):** Without `pg_read_all_stats`, PostgreSQL silently omits or masks other roles' rows in `pg_stat_activity`. Treating an empty result set as "not used" would produce a false `SafeToRevoke` verdict while workloads still hold active connections. The adapter executes `SELECT pg_has_role(current_user, 'pg_read_all_stats', 'MEMBER')` before reading any session rows and fails closed (`PreflightOK: false`, `ErrUnauthorized` / `LS-EVIDENCE-UNAVAILABLE`) if membership is absent.
* **Read-only and transport enforcement:** Every adapter connection sets `default_transaction_read_only = on` and `statement_timeout = 3000`, defaults to `sslmode = verify-full` (rejecting plaintext modes), zeroes credential byte slices on `New()`, and restricts queries to `usename`, `state`, `backend_start`, `xact_start`, and `host(client_addr)` — never reading SQL text (`query`) or application labels.
* **Blast radius if `AdminSecretRef` is compromised:** An attacker who exfiltrates the monitoring secret can only read session metadata in `pg_stat_activity` over TLS; they cannot mutate schema, read application tables, alter roles, or rotate credentials.

## Short-Lived Connection Blind Spot (`pg_stat_activity` Point-in-Time Sampling)

`pg_stat_activity` is a point-in-time snapshot of live backend processes, not an authentication audit log.

* **Sampling gap for bursty clients:** A client that opens a TCP connection, authenticates with the old role, runs a sub-second query, and disconnects entirely between two 15-second sample ticks will not appear in `pg_stat_activity` at either tick.
* **Mitigation for periodic/inferred consumers (`CronJob`):** Because scheduled batch jobs often connect briefly on a fixed cadence, inferred `CronJob` consumers require either an observed execution after credential distribution or an observation window of at least `schedule * slack` (configured via `ScheduleSlackPercent`) before the controller considers the old credential unused.
* **Controller restart & gap detection (`SIGKILL` durability):** Status timestamps are persisted across reconciles so that if the operator pod is killed or stalled mid-window, any inter-sample gap exceeding `maxSampleGap = 2 * sampleInterval` is detected on recovery. Unobserved time is never treated as idle; the controller fails closed and refuses to advance to `SafeToRevoke` until a continuous, gap-free observation window completes.
