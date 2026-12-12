# HashiCorp Vault and Vault Secrets Operator

| Item | Status |
| --- | --- |
| Everything on this page | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

No part of this page is exercised by `scripts/test-integrations.sh`. Vault and the
Vault Secrets Operator are not installed in the Kind test. Lastseen has **no Vault
provider** and never talks to Vault. Treat this page as guidance on how to use a
verdict next to a Vault workflow, and check every Vault detail against the Vault
documentation for your version.

## Where Lastseen can help

Lastseen needs two things from a rotation: a Kubernetes Secret that holds the old
and new credential, and a PostgreSQL role name (`spec.target.identity`) whose
sessions it can watch through `pg_stat_activity`.

| Vault pattern | Fit | Why |
| --- | --- | --- |
| Static role, Vault rotates the password in place | Poor | The old password stops working when Vault changes it. There is no window in which both credentials live, so there is nothing to gate. |
| Dynamic credentials, short TTL, applications renew or re-fetch | Limited | Each lease creates its own role name. Short leases expire on their own. |
| A long-lived credential that you plan to revoke early, by hand or from a pipeline | Good | You choose the moment of revocation, so a verdict can inform it. |
| A dual-account scheme you built, where the old role is kept until you retire it | Good | This is the pattern Lastseen is designed for. |

The useful case is the one where **a person or a pipeline decides when to revoke**.

## Using a verdict to gate a revocation

1. Distribute the new credential into the Kubernetes Secret, by whatever means you
   use (Vault Secrets Operator, a pipeline, or by hand), keeping the old value under
   the key named in `keyMapping.oldKeyField`.
2. Create a `CredentialRotation` that names the Secret and the old PostgreSQL role.
3. Read the verdict before you act:

```bash
kubectl lastseen report --namespace payments --output json
```

The JSON document has the schema `lastseen.verdict/v1`. A pipeline can read
`decision`, `confidence`, `firstEligibleAt`, `reasons` and `advisoryOnly`. The command
exits with code 0 when every rotation has no known blockers, 2 when it found blockers
or no rotation, and 1 on an error. Use the exit code to stop a pipeline step.

[NOT TESTED IN CI - EXTERNAL CONTROLLER] A rotation for a long-lived role that you
intend to retire:

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: retire-payments-role-v1
  namespace: payments
spec:
  targetSecretRef:
    name: payments-db-creds
  keyMapping:
    oldKeyField: password-v1
    newKeyField: password-v2
  providerRef:
    name: postgres-main
  target:
    identity: payments_app_v1
  revocationPolicy:
    minObservationWindow: 30m
    scheduleSlackPercent: 150
```

Lastseen does not run any Vault command. Whether you then revoke a lease, a role or
a policy, and how, is up to you and your own change process. An exit code of 0 is
not permission; it only means Lastseen knows of no blocker. See the blind spots in
[REASON_CODES.md](../REASON_CODES.md).

## Things to watch

- **Lease TTLs against the observation window.** If a lease expires sooner than the
  window, the credential ends by itself and a window of its own length adds nothing.
  If a consumer renews leases, an active session keeps the old role visible in
  `pg_stat_activity`, and Lastseen blocks, correctly.
- **Role names.** Dynamic leases produce generated role names. Lastseen takes one
  exact name per rotation.
- **An ExternalSecret-like producer.** If the Vault Secrets Operator or another
  controller keeps writing the Secret, the new value may be overwritten. Lastseen only
  detects External Secrets Operator producers today ([external-secrets.md](external-secrets.md)).
  It does not detect the Vault Secrets Operator.

## Limits

- PostgreSQL is the only provider. A Vault provider, a MySQL provider and AWS RDS IAM
  are open requests. See [../design-partners/FEEDBACK_TEMPLATE.md](../design-partners/FEEDBACK_TEMPLATE.md).
- Lastseen does not see a Vault audit log. It sees database sessions only.
