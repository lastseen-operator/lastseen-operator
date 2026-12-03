# Comparison with related tools (draft, as of 2026-12-02)

Based on documentation pages read on 2026-12-02. Statements about what a tool does not do are unverified absence claims.

| Tool | What it does | Overlap with lastseen-operator | Where it is better | Source |
|------|--------------|--------------------------------|--------------------|--------|
| Vault dynamic secrets | Issues leased credentials, revokes at expiry or on demand | Revocation timing; lease renewal is a consumer signal | Issuing and revoking credentials at the source | developer.hashicorp.com/vault/docs/concepts/lease |
| External Secrets Operator | Syncs external secrets into Kubernetes Secrets | Reads the same Secrets lastseen-operator watches | Syncing from many providers | external-secrets.io/latest/api/externalsecret/ |
| Stakater Reloader | Restarts workloads when a Secret or ConfigMap changes | Consumer-side rollout after a change | Getting workloads onto new values | github.com/stakater/Reloader |
| cert-manager | Issues and renews certificates before expiry | Renewal timing for certificate credentials | Certificate lifecycle | cert-manager.io/docs/usage/certificate/ |
| Secrets Store CSI Driver | Mounts external secrets into pods and tracks mounted state | SecretProviderClassPodStatus is a possible evidence input | Mounting secrets as volumes | github.com/kubernetes-sigs/secrets-store-csi-driver |
| SPIFFE/SPIRE | Short-lived workload identities rotated automatically | Short TTLs reduce the need for revocation | Workload identity | github.com/spiffe/spire/issues/1934 |

## Non-goals
lastseen-operator does not rotate secrets, does not restart workloads, and does not replace Vault or External Secrets Operator.
