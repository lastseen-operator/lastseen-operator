# Security policy

lastseen-operator is pre-alpha.

## Supported versions

| Version | Supported |
| --- | --- |
| `main` | Yes |
| `0.1.x` (from the first release) | Yes |
| Anything older | No |

## Reporting a vulnerability

Please do not open a public issue for a security problem.

Report it privately through GitHub: open the repository's Security tab and choose "Report a vulnerability".
Do not include real credentials or secret values in a report. Describe where they would appear instead.

## What to expect

The project currently has one maintainer, so these are best-effort commitments:

- Acknowledgement within 5 business days.
- An initial assessment (accepted, needs more information, or declined, with reasons) within 14 days.
- A coordinated disclosure date agreed with you, normally within 90 days of the report.
- Credit in the advisory, if you want it.

## Verifying release artifacts

Releases are built by GitHub Actions and signed without long-lived keys.
Verify the image, chart, SBOM and binaries before you use them: see [docs/RELEASING.md](docs/RELEASING.md#verify-a-release).

## Scope

In scope: the operator, its custom resource definitions, its RBAC, and its container image.
The operator is advisory only in versions 0.x. It must never revoke, delete or alter a credential, never change workloads or Secrets, and never log or store secret values.
A report showing any of those is treated as a security issue.

Known limits are listed in docs/THREAT_MODEL.md.
