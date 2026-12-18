# Lastseen

Lastseen is a Kubernetes operator that answers one question before you retire an
old credential: **has anything used it recently, and does anything still depend
on it?** It combines the workloads that reference a Secret with usage evidence
from the system the credential belongs to, and publishes an advisory verdict on a
`CredentialRotation` object.

!!! warning "Advisory only in v0.x"
    Lastseen gives advice. It never revokes, deletes or changes a provider
    credential, and it never modifies your workloads or Secrets. The API is
    `v1alpha1` and may still change with an ADR. See the
    [threat model](security/threat-model.md) for what Lastseen cannot prove.

## Where to start

| You want to | Go to |
|---|---|
| See it work on a throwaway cluster | [Quickstart](quickstart.md) |
| Understand how the pieces fit | [Architecture](concepts/architecture.md) |
| Understand what a verdict means | [The verdict model](concepts/verdict-model.md) |
| Give Lastseen read-only access to PostgreSQL | [Create a PostgreSQL audit role](how-to/postgresql-audit-role.md) |
| Run it with Argo CD, Flux or notifications | [GitOps and notifications](how-to/gitops-and-notifications.md) |
| Look up a field or a command | [CredentialRotation](reference/credentialrotation.md), [ProviderConfig](reference/providerconfig.md), [CLI](reference/cli.md) |
| Review the security posture | [Security](security/threat-model.md) |
| See upcoming milestones and non-goals | [Roadmap](../ROADMAP.md) |
| Contribute or join the community | [Contributing](contributing/index.md), [Community](COMMUNITY.md) |

## How this site is organised

The pages follow the [Diataxis](https://diataxis.fr/) framework. The quickstart is
a tutorial, concepts explain, how-to pages solve one task, and reference pages
list facts. The two resource reference pages are generated from the CRDs in
`config/crd/bases`, and CI fails if they drift.

## Related documents

- [Comparison with other approaches](COMPARISON.md)
- [Benchmark results](benchmarks/RESULTS.md), including the cases where Lastseen is known to be wrong
- [Reason codes](REASON_CODES.md)
- [Runbook](RUNBOOK.md)
- [Decision records](adr/README.md)
- [Roadmap](../ROADMAP.md) and [Adopters](../ADOPTERS.md)
