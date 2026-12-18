# Security

This section summarises Lastseen's security posture and points to the canonical
threat model. Read the full threat model before you rely on a verdict.

- **Canonical threat model:** [docs/THREAT_MODEL.md](../THREAT_MODEL.md)
- **Security policy and vulnerability reporting:** [SECURITY.md](../../SECURITY.md)

## What Lastseen guarantees by design

These are rules the code and tests enforce, not promises about the environment.

| Guarantee | Detail |
|---|---|
| Advisory only in v0.x | No code path may revoke, delete or alter a provider credential. The operator never mutates your workloads or Secrets. The phases `Revocable` and `Revoked` cannot be reached, and a test asserts it. |
| Zero secrets | No secret value in the spec, status, logs, Events, errors or documentation. Only Secret names and non-secret key identifiers. |
| Narrow Secret access | The operator never reads application Secrets. The only Secret it reads is the provider audit credential, in its own namespace. |
| Read-only provider access | The audit role is read-only. See [Create a PostgreSQL audit role](../how-to/postgresql-audit-role.md). |
| Fail closed | If a scan or an evidence read fails, the verdict is `Blocked`. A partial result is never presented as complete. |
| Fixed-template messages | Status and Event text comes from fixed templates, never from provider output. |

## What Lastseen cannot prove

A `SafeToRevoke` verdict means that Lastseen found no use with the evidence it
had. It does not mean the credential is unused. The canonical threat model
([docs/THREAT_MODEL.md](../THREAT_MODEL.md)) lists the specific limits,
including short-lived connections (< 15s), external clients outside sampling,
runtime Secret API reads, and copies in external vaults or CI.

The [benchmark results](../benchmarks/RESULTS.md) report where Lastseen was
wrong in testing, including the weaknesses that are already known.

## Report a vulnerability

Do not open a public issue for a security problem. Follow the process in the
[security policy](../../SECURITY.md).
