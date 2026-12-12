# External Secrets Operator

| Item | Status |
| --- | --- |
| ExternalSecret that targets the Secret blocks the verdict, and removing it lifts the block | [VERIFIED IN KIND] with a stand-in `ExternalSecret` CRD that has no controller |
| The real External Secrets Operator syncing from a real store | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

## How the two fit together

External Secrets Operator (ESO) writes a Kubernetes Secret from an external store
and refreshes it on a schedule. Lastseen watches a rotation of the credential in
that Secret. They meet at one point: if ESO still owns the Secret, a rotated value
can be overwritten on the next refresh, and some consumers of the old value may
live outside this cluster.

Lastseen therefore treats an ExternalSecret as a **producer**, not a consumer. It
never edits it.

## What Lastseen does

For each rotation, Lastseen lists the `ExternalSecret` objects in the rotation's
namespace. An ExternalSecret counts when its `spec.target.name` equals the
rotation's `targetSecretRef.name`, or, when `spec.target.name` is empty, when its
`metadata.name` does. Lastseen does not read `ownerReferences`, and it never reads
the Secret's data.

If one matches:

- the condition `SecretExternallyManaged` is `True` with reason `ExternalSecretFound`;
- the verdict is `Blocked` with reason code `LS-EXTERNALLY-MANAGED` (shown in
  status as `ExternallyManaged`);
- `Stalled` is `True` with reason `ExternallyManaged`, and `Reconciling` is `False`.

If the ExternalSecret API is not installed, Lastseen skips this check and the
condition says no ExternalSecret was found. ESO is optional.

[VERIFIED IN KIND] These status values are asserted by `scripts/test-integrations.sh`.

## Example

An ExternalSecret that owns the Secret. This is ESO's resource, not Lastseen's.

[NOT TESTED IN CI - EXTERNAL CONTROLLER] The Kind test applies a minimal stand-in
object that has only `spec.target.name` and `spec.refreshInterval`. Check the full
shape against the ESO documentation for your version.

```yaml lastseen-not-a-resource
apiVersion: external-secrets.io/v1
kind: ExternalSecret
metadata:
  name: db-creds
  namespace: payments
spec:
  refreshInterval: 1h
  secretStoreRef:
    name: payments-store
    kind: SecretStore
  target:
    name: db-creds
  data:
    - secretKey: DB_PASSWORD
      remoteRef:
        key: payments/db
        property: password
```

The rotation that watches the same Secret:

[VERIFIED IN KIND] The Kind test applies a rotation of this shape.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: rotate-db-creds
  namespace: payments
spec:
  targetSecretRef:
    name: db-creds
  keyMapping:
    oldKeyField: DB_PASSWORD_PREVIOUS
    newKeyField: DB_PASSWORD
  providerRef:
    name: postgres-main
  target:
    identity: payments_app
  revocationPolicy:
    minObservationWindow: 10m
```

## What you will see

```text
Stalled              True   ExternallyManaged
SecretExternallyManaged  True   ExternalSecretFound
decision             Blocked
reason               ExternallyManaged
```

## How to get unblocked

Lastseen has no override for this block, and the API has no field for one. The block
lifts when no ExternalSecret targets the Secret any more. In practice:

1. Make the new credential the value in the external store, so that ESO and the
   cluster agree.
2. Ask the owner of the store to confirm that nothing outside the cluster still
   uses the old credential. Lastseen cannot see that.
3. If you intend to stop ESO managing this Secret, change the ExternalSecret in Git.

Read this as a limit: while ESO manages a Secret, Lastseen will keep saying
`Blocked`. It prefers a false block to a false go-ahead.

## Limits

- The check looks at one namespace and at ExternalSecret objects only. It does not
  see a ClusterExternalSecret or a push-based setup that writes the Secret by
  another route.
- It does not verify that ESO has synced the new value.
