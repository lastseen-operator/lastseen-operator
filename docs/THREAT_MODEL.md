# Threat model and honest limits

Status: draft for version 0.x. Revisit at every milestone. This page lists what the project
does not and cannot prove. Anything not listed as enforced should be assumed unverified.

## What lastseen-operator is

An advisory-only Kubernetes operator. It reads provider usage records and cluster state and reports
whether revoking an old credential looks safe. In versions 0.x it never revokes, deletes or alters a
credential, never restarts workloads, and never reads application Secrets (docs/adr/001).

## Enforced mechanically

- The controller's ClusterRole has no write access to Secrets, workloads or providers. The generated
  role is checked by hack/check-rbac.sh, which fails on wildcards and on delete, deletecollection,
  escalate, bind, impersonate and secrets. A full allow-list test of write verbs is planned.
- Phases Revocable and Revoked exist in the API but are unreachable. A test for this is planned
  with the reconciler.
- Validation limits (list sizes, string lengths, immutable fields) are enforced by the API server and
  covered by envtest admission tests.

## Known limits

1. Provider records can be late, partial or short-lived. "No use seen" is not evidence of non-use
   unless coverage is complete for the whole window. The provider interface reports coverage and
   lag, and incomplete evidence must be reported as unknown (docs/adr/004).
2. The audit credential is the most sensitive item. The operator reads one Secret, in its own
   namespace, holding a read-only audit credential. The operator cannot verify that the credential
   really is read-only at the provider. Users must create it that way (docs/adr/001, 003).
3. Kubernetes RBAC cannot limit a Secret read to its metadata. For that reason the operator has no
   access to application Secrets at all (docs/adr/001).
4. Without reading Secrets, the operator cannot tell whether a Secret key was changed, or when.
5. Workloads that use envFrom or mount a whole Secret expose no key names. For them, distribution
   is a claim made by the user in spec.distributedAt, and rollout is judged from container start
   times. The claim cannot be verified (docs/adr/002).
6. A wrongly entered spec.distributedAt cannot be corrected in place. The object must be recreated.
7. Applications that reload mounted Secret files without restarting are not recognised as rolled.
   Mounts that use subPath are not updated by the kubelet.
8. Consumers outside the cluster are visible only through provider telemetry.
9. At most 50 consumers are listed in status. Larger sets are marked as truncated.
10. The allowed-namespaces check on ProviderConfig is enforced by the reconciler, not by admission.
    A reconciler bug could bypass it.
11. Status text comes from fixed templates, never from provider output. This is a design rule that
    tests must keep enforcing; it is not yet proven by a test.
12. The scaffolded admin, editor and viewer roles in config/rbac are meant for human users. The admin
    role grants all verbs on the project's own resources. They are not bound to the controller.

## Out of scope in 0.x

Revoking credentials, rotating secrets, restarting workloads, and any action on a provider.
