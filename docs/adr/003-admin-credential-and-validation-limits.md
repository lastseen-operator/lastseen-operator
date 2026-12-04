# 003. Admin credential reference and validation limits

- Status: Accepted
- Date: 2026-12-03
- Deciders: Varun Nair (sole maintainer)

## Context
ProviderConfig references a credential that the operator uses to read provider usage records. ADR 001 limits Secret access to the operator's own namespace. The install namespace must not be fixed in the API, because it differs between install methods.

## Decision
1. adminSecretRef is a local struct with name, usernameKey and passwordKey, all bounded and pattern-checked, and no namespace field.
2. The operator reads its own namespace from the POD_NAMESPACE environment variable, set through the downward API. The guarantee that it cannot read Secrets elsewhere comes from the namespaced Role (ADR 001), not from the absence of the field.
3. The credential must be a read-only audit credential at the provider (ADR 001). The operator cannot verify its scope.
4. allowedNamespaces is a confused-deputy guard enforced by the reconciler, because CEL cannot check other objects.
5. postgresql.host must not contain @, / or :. This rejects DSN-style values and also IPv6 literals. Users must give a DNS hostname or an IPv4 address.
6. Every string has MaxLength and every list has MaxItems, so CEL cost limits are met. Every CEL rule has a message and a reason.
7. For the aws-iam type, usernameKey and passwordKey hold the access key ID and the secret access key. The names are inherited from the contract and are documented in the CRD field comments.
8. PostgreSQL sslMode accepts only require, verify-ca and verify-full. The modes disable, allow and prefer are not permitted, because they allow unencrypted or unauthenticated connections to a database that holds credentials.
9. The aws-iam block contains only region in v1alpha1. Any further non-secret field needs an ADR.
10. The PostgreSQL port is required and has no default, so behaviour is never hidden.
11. The adminSecretRef usernameKey is required. Relaxing a required field later is backward compatible, so a token-only provider can be supported by a later ADR.
12. Bounded status text (evidenceSummary items) is free text limited to 256 characters. It is filled only from fixed templates in the operator and never from provider output.

## Consequences
- The install namespace is not baked into the API.
- Manifests must set POD_NAMESPACE (Day 3 task).
- IPv6-only databases are unsupported in v1alpha1.
- The aws-iam key naming is slightly confusing and needs clear documentation.
- Databases that only offer unencrypted connections cannot be configured.

## Alternatives
- corev1.SecretKeySelector: rejected. It holds one key, adds an unbounded optional field, and has no length or pattern constraints.
- Hard-coded namespace in a CEL rule: rejected. It breaks installs into other namespaces and cannot be changed without an API change.
- Keeping a namespace field: rejected. It adds a field that must always equal the operator's namespace.
- Allowing sslMode disable for local development: rejected. Use a TLS-enabled test database instead.
