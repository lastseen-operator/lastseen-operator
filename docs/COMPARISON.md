# Comparison with related tools

**Dated snapshot, 2026-12-04.** Based on one or two documentation pages per tool, plus ESO's CRD bundle. Statements that a tool does not do something are absence claims and are **unverified**: they mean "not found in the pages read", not "does not exist". Corrections are welcome.

## The gap

Several tools create, rotate, distribute and expire credentials. In the documentation read, none decides whether an old credential is safe to revoke based on observed evidence that nothing still uses it. lastseen-operator is an advisory tool that tries to answer exactly that question.

## Table

| Tool | What it does | Overlap with lastseen-operator | Where it is better | Source |
|------|--------------|--------------------------------|--------------------|--------|
| Vault dynamic secrets | Issues leased credentials; revokes at lease expiry or on demand | Revocation timing; lease renewal is a signal that a consumer still holds a credential | Issuing and revoking credentials at the source, with leases | developer.hashicorp.com/vault/docs/concepts/lease |
| External Secrets Operator | Syncs external secrets into Kubernetes Secrets. Its CRD bundle also ships generators (for example Vault dynamic secrets, GitHub access tokens, ECR tokens) and push resources | Reads the same Secrets that consumers use | Syncing from many providers; generating short-lived credentials | external-secrets.io, deploy/crds/bundle.yaml in its repository |
| Stakater Reloader | Restarts workloads when a Secret or ConfigMap changes | Consumer-side rollout after a change | Getting workloads onto new values | github.com/stakater/Reloader |
| cert-manager | Issues and renews certificates before they expire | Renewal timing for certificates | Certificate lifecycle | cert-manager.io/docs/usage/certificate/ |
| Secrets Store CSI Driver | Mounts external secrets into pods and records per-pod mounted state | Its per-pod status could be one more evidence source for consumers | Mounting secrets as volumes | github.com/kubernetes-sigs/secrets-store-csi-driver |
| SPIFFE and SPIRE | Short-lived workload identities, rotated automatically | Short lifetimes reduce the need to revoke | Workload identity | github.com/spiffe/spire |

## How lastseen-operator differs

- It only advises. It never rotates, distributes, restarts or revokes.
- Its main evidence is the provider's own usage record, with an explicit statement of how complete that record is.
- It reports confidence as ordinal tiers and, in 0.x, only emits `SafeToRevoke` at the highest tier (docs/adr/006).
- It states what it cannot see (docs/THREAT_MODEL.md).

## Non-goals

lastseen-operator does not rotate secrets, does not restart workloads, and does not replace Vault or External Secrets Operator.
