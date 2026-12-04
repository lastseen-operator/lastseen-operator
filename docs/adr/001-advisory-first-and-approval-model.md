# 001. Advisory-first operation and the approval model

- Status: Accepted
- Date: 2026-12-02
- Deciders: Varun Nair (sole maintainer)

## Context
lastseen-operator answers one question: is it safe to revoke an old credential now? Acting on a wrong answer can cause an outage, and an operator that can revoke credentials is itself a high-value target. Evidence quality is not yet proven, so versions 0.x must only advise.

The API will already contain the phases Revocable and Revoked, so the API does not need to change when revocation is eventually approved. Until then those phases must be unreachable.

A survey of six related tools found none that gates revocation on observed evidence of non-use (see docs/COMPARISON.md; this is an unverified absence claim). There is no established pattern to copy.

Kubernetes RBAC cannot restrict access to part of an object. A get, list or watch grant on Secrets exposes the full data of every Secret it covers to anyone holding the controller's token, whatever the controller's code does, and whether or not its cache stores values. Broad Secret read permission across application namespaces is a high-value target and is routinely rejected by security reviewers.

## Decision

### 1. Advisory-only invariant (versions 0.x)
No code path may revoke, delete or alter a provider credential. The operator never mutates workloads or Secrets.

Allowed writes, and nothing else:
- the status subresource of lastseen-operator's own custom resources
- Kubernetes Events (which never contain secret values)
- its leader-election Lease
- its own metrics and logs

### 2. Three-layer enforcement
1. Cluster permissions: the generated roles grant read access (get, list, watch) on the non-Secret resources it observes, update on its own resources' status, and create on events and leases. They grant no create, update, patch or delete on Secrets, Pods, workload controllers or provider resources. The Kubernetes API server enforces this even if the code has a bug.
2. Code: version 0.x contains no implementation of the optional Revoker interface (see ADR 004). The reconciler's phase logic cannot return Revocable or Revoked.
3. Tests: automated tests assert all of the following.
   - the generated role files contain no write verb outside the allowed list
   - no rule grants any access to Secrets outside the operator's own namespace, and the one namespaced rule allows get only
   - a recording client sees no mutating call to Secrets, workloads or providers across all reconcile scenarios
   - no input makes the reconciler return Revocable or Revoked

### 3. Secret access and the RBAC boundary
1. Admin Secret isolation. The controller needs get on Secrets only inside its own namespace (lastseen-system by default), to read the credential that the provider configuration references (field: ProviderConfig.spec.adminSecretRef) for querying provider audit records. This is a namespaced Role, not a ClusterRole. The Secret is read with an uncached reader so that no list or watch permission is needed. In advisory mode that credential must be a read-only audit credential at the provider. The operator cannot verify the credential's scope at the provider, so this is documented and listed in docs/THREAT_MODEL.md.
2. No application Secret access. In versions 0.x the operator does not request get, list or watch on Secrets in any other namespace. Evidence comes from two sources:
   - provider telemetry (primary): whether the old credential's upstream identity (field: spec.target.identity) was used recently according to the provider's own records
   - cluster signals (supporting): workload rollout state (status observedGeneration at least generation, updated and available replica counts, the Progressing condition), pod start times, and a rotation reference time to be defined on Day 1 (candidates: External Secrets Operator status, or a rotation time declared in the custom resource)
3. Limits, recorded in docs/THREAT_MODEL.md:
   - the operator cannot check whether a Secret key was actually changed before a rollout
   - restart evidence cannot detect applications that reload mounted Secret files without restarting, and subPath mounts are not updated by the kubelet
   - consumers outside the cluster are visible only through provider telemetry

Field names above are as currently planned. Final names are fixed by the end of Day 1.

### 4. The --enable-revocation flag
The manager has a flag --enable-revocation, default false. In versions 0.x, setting it to true makes the manager exit at startup with a non-zero status and a message that says revocation is not implemented and points to this ADR. It is never silently ignored. The flag is not exposed in the Helm chart values in 0.x. A startup test asserts the exit and the message.

### 5. Future approval model (sketch only, not added to the API)
Revocation will require explicit, per-credential, expiring human approval. Options considered:
- Approval annotation on the existing resource: simple, but anyone who can edit the resource can approve.
- Separate approval resource with its own RBAC, an expiry, and a binding to a digest of the evidence it approves: separates approvers from the operator and gives an audit trail.
- Approval outside the cluster (pull request, ticket, webhook): strongest separation, highest friction.

Leaning: the separate approval resource, with revocation running in a separately deployed component under its own ServiceAccount, so the advisory component never holds revoke permissions. Nothing is added to the custom resource definitions now. Any change requires a new ADR.

### 6. Conditions for lifting the invariant
A new ADR must approve the revocation milestone. It must cover the approval mechanism, an updated threat model, evidence-quality criteria, the provider conformance suite (ADR 004), rollback procedure, and a defined period of advisory-only use. Phases Revocable and Revoked stay unreachable until that ADR is accepted.

## Consequences
- Installing the operator is low risk: it cannot revoke or change anything, and it has no access to application Secrets.
- The only Secret values it reads are in its own namespace, and that credential is the most sensitive item in the design.
- Evidence is weaker on the cluster side: it cannot confirm that a Secret changed or that a hot-reloading application picked up the new value. The provider's own records carry the main weight.
- Users get recommendations, not automation, so the value is limited until the revocation milestone.
- The guarantee is mechanical (API server permissions plus tests), not a review convention.
- The startup failure on --enable-revocation may surprise users who expect the flag to do something. The error message must explain why.
- Tests depend on the generated role files, so permission changes will fail CI by design. The role files are produced by changing markers and running the generators, never by hand.

## Alternatives
- Revocation-capable from the start with a dry-run default: rejected. The blast radius is large and evidence quality is unproven.
- Silently ignore --enable-revocation until implemented: rejected. A safety flag that does nothing creates false confidence.
- Metadata-only watches of application Secrets: rejected. The permission still allows reading values, so the exposure remains.
- Broad cluster-wide Secret read access: rejected. It creates a privilege-escalation target.
- Rely on code review alone: rejected. It gives no mechanical guarantee.
- Approval by annotation only: rejected for the future model because it does not separate approvers from editors.

## Open questions (resolved in ADR 002 and ADR 003)
- What is the rotation reference time, and where does it come from?
- If application Secrets are never read, what are the planned fields oldKeyField and newKeyField used for? Keep them only if they are non-secret identifiers.
- Which exact RBAC marker form produces a namespaced Role, and does a get-only uncached read work as expected (see row 1l in docs/VERIFICATION_RESULTS.md)?
