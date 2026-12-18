# Create a PostgreSQL audit role

Lastseen reads usage evidence from PostgreSQL with a dedicated, read-only role.
This page shows how to create that role, store its credential for the operator,
and connect a `ProviderConfig` to it.

You need:

- A PostgreSQL server that Lastseen can reach, with TLS enabled.
- Permission to create roles on that server.
- `kubectl` access to the namespace where the operator runs. This page assumes `lastseen-system`.

## 1. Create the role

Run this as a role that may create roles. Replace `lastseen_audit` if you prefer
another name.

```sql
CREATE ROLE lastseen_audit LOGIN;
GRANT pg_read_all_stats TO lastseen_audit;
ALTER ROLE lastseen_audit SET default_transaction_read_only = on;
ALTER ROLE lastseen_audit SET statement_timeout = '3s';
ALTER ROLE lastseen_audit CONNECTION LIMIT 5;
```

Then set the password interactively so it never appears in a script or in shell
history:

```sql
\password lastseen_audit
```

Grant the role `pg_read_all_stats` and nothing else. The adapter checks for that
membership before it reads anything, and it fails closed (the verdict is
`Blocked`) if the membership is missing.

## 2. Store the credential for the operator

The operator reads the audit credential from a Secret in its own namespace. The
`ProviderConfig` holds only the Secret's name and the key names, never a value.

```bash
read -rsp 'Audit role password: ' LASTSEEN_AUDIT_PW; echo
kubectl -n lastseen-system create secret generic lastseen-audit \
  --from-literal=username=lastseen_audit \
  --from-file=password=<(printf '%s' "${LASTSEEN_AUDIT_PW}")
unset LASTSEEN_AUDIT_PW
```

## 3. Create the ProviderConfig

`allowedNamespaces` limits which namespaces may use this configuration. Use
`sslMode: verify-full` unless you have a reason not to. The API server rejects
`disable` and `allow`.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: ProviderConfig
metadata:
  name: orders-postgres
spec:
  type: postgresql
  allowedNamespaces:
    - orders
  adminSecretRef:
    name: lastseen-audit
    usernameKey: username
    passwordKey: password
  postgresql:
    host: orders-db.example.internal
    port: 5432
    database: orders
    sslMode: verify-full
```

The `host` must be a DNS name or an IPv4 address. A connection string is
rejected, and so are IPv6 literals in `v1alpha1`. The full list of rules is in the
[ProviderConfig reference](../reference/providerconfig.md).

## 4. Point a CredentialRotation at it

`spec.target.identity` is the database role your application connects as. It is
a name, never a password.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: orders-db-rotation
  namespace: orders
spec:
  providerRef:
    name: orders-postgres
  target:
    identity: orders_app
  targetSecretRef:
    name: orders-db-v1
  keyMapping:
    oldKeyField: password-v1
    newKeyField: password-v2
```

## 5. Check that it works

```bash
kubectl get providerconfig orders-postgres \
  -o jsonpath='{range .status.conditions[*]}{.type}={.status} {.reason}{"\n"}{end}'
kubectl -n orders get credentialrotations
```

If the `ProviderConfig` does not report `Ready=True`, the operator cannot read
evidence and every rotation that uses it stays `Blocked`. The condition's
message and the [reason codes](../REASON_CODES.md) say what to fix.

## What this evidence can and cannot show

PostgreSQL reports the sessions that exist at the moment it is asked. Lastseen
samples them over the observation window, so a connection that opens and closes
between two samples can be missed. That limit is part of why a `SafeToRevoke`
verdict is advice, not proof. See the [threat model](../security/threat-model.md).
