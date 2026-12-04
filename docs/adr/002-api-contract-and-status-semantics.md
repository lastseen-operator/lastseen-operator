# 002. API contract and status semantics

- Status: Accepted
- Date: 2026-12-03
- Deciders: Varun Nair (sole maintainer)

## Context
Day 1 freezes the v1alpha1 schema. Afterwards, changes need an ADR. The operator never reads application Secrets (ADR 001), so some facts cannot be observed directly: when a new key was written, and whether a workload uses a key when it mounts a whole Secret. The state machine also needs a persisted moment from which the observation window starts.

## Decision
1. Kinds: CredentialRotation (namespaced) and ProviderConfig (cluster-scoped), group security.lastseen-operator.github.io, version v1alpha1. Status is a subresource. Conditions, observedGeneration and list bounds follow Kubernetes conventions.
2. One CredentialRotation represents one rotation. These fields are immutable after create: targetSecretRef, providerRef, target.identity, keyMapping. To rotate again, create a new object.
3. keyMapping.oldKeyField and keyMapping.newKeyField are optional, non-secret Secret key names, matched against secretKeyRef.key and volume items in workload specs. Workloads that use envFrom or mount a whole Secret expose no key names, so key matching cannot apply to them. When both are set they must differ.
4. spec.distributedAt is an optional timestamp asserted by the user: when the new credential was made available. It is set-once: it may be added after creation, and then it cannot change or be removed. Validation of "not in the future" is done by the reconciler, not by admission; a future-dated value is ignored and reported through a condition with reason DistributedAtInFuture.
5. Phase transitions:
   - Staged to Distributed: status.distributedAt is set from one of two bases, recorded in the Distributed condition's reason: (a) observed, a workload spec explicitly references the new key; (b) asserted, spec.distributedAt is set. A rollout or restart alone never triggers Distributed.
   - Distributed to Rolled: every discovered consumer has containers that started at or after status.distributedAt. Generation counters alone are not accepted as proof, because they do not show ordering relative to distribution. status.rolledAt records the moment this first held.
   - Rolled to Observing: the observation window starts at status.rolledAt and must last at least revocationPolicy.minObservationWindow.
   - With no signal for Distributed, the phase stays Staged.
6. gateVerdict.reasons and assumptions are lists of GateReason (code, message), keyed by code, with code matching ^[A-Z][A-Za-z0-9]+$ and a bounded message. Messages come from fixed templates inside the operator and never include provider-returned text.
7. Phases Revocable and Revoked exist but are unreachable in 0.x (ADR 001).
8. No finalizer is defined in 0.x. The operator holds no external state that needs cleanup. A finalizer is added only by a later ADR.
9. The group registration uses controller-runtime's scheme.Builder in api/v1alpha1/groupversion_info.go, replacing the file kubebuilder scaffolded, because the types register themselves with SchemeBuilder.Register.

## Consequences
- The state machine can stall in Staged for whole-secret consumers until the user asserts distribution. This is deliberate.
- Optional key fields reduce what the operator can verify for single-Secret rotations.
- spec.distributedAt is a user claim and is documented as such in docs/THREAT_MODEL.md. A wrongly entered value cannot be corrected in place; the object must be recreated.
- Consumers that reload Secret files without restarting are not recognised as rolled. This is a known limit (ADR 001).
- Machine-readable reason codes support filtering and automation.
- The schema gains two fields beyond the original Day 1 contract: spec.distributedAt and status.rolledAt.
- groupversion_info.go is hand-maintained and may need care if kubebuilder re-scaffolds the group.

## Alternatives
- Infer distribution from restarts: rejected. It produces false positives in a safety gate.
- Annotation instead of a spec field: rejected. It cannot be validated and becomes an undocumented API.
- Mutable spec.distributedAt: rejected. It would let one object carry several rotations and corrupt the audit trail.
- Admission-time future-date check with now(): rejected. CRD validation rules are not believed to offer the current time (to be confirmed in tests).
- Rolled from generation counters: rejected. They do not establish ordering relative to distribution.
- Optional usernameKey for future token providers: rejected as speculative. Relaxing a required field later is backward compatible and needs an ADR.
- Free-text reasons: rejected. They are unfilterable and risk leaking provider output.
- A finalizer constant now: rejected as speculative.

## Amendment (Day 2): the two terminal phases
- Failed: the operator cannot evaluate the rotation and a human must act. Causes are an invalid or unreachable ProviderConfig that will not recover, a permanent provider error, or a credential that cannot be redacted safely (ADR 005). Failed is terminal for the object; fix the cause and create a new CredentialRotation.
- RolledBack: after Distributed, the operator observes a consumer that had rolled referencing the old key again. It is detectable only for consumers that expose key names. The verdict is Blocked. RolledBack is terminal; start a new rotation.
- Neither phase can lead to Revocable or Revoked (ADR 001).
