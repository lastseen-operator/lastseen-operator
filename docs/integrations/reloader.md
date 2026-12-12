# Stakater Reloader

| Item | Status |
| --- | --- |
| A Reloader-style annotation rollout on a Deployment does not change the rotation's `.spec`, and the rotation stays observed | [VERIFIED IN KIND] with a hand-made annotation patch, not the real Reloader |
| The real Reloader reacting to a Secret change | [NOT TESTED IN CI - EXTERNAL CONTROLLER] |

## How the two fit together

Reloader restarts workloads when a Secret or ConfigMap they use changes. It
answers "did the workload pick up the new value?" by restarting it.

Lastseen answers a different question: "after the new value was distributed, did
everything stop authenticating with the old credential?" It checks two kinds of
evidence:

1. **Rollout.** Every workload that references the Secret has pods that started
   after `spec.distributedAt`. Lastseen finds consumers by reading pod specs, so it
   does not matter whether a workload carries a Reloader annotation.
2. **Database sessions.** The provider shows no session still using the old
   identity, for the whole observation window.

A restart is not proof of either. A CronJob that Reloader does not restart still
starts a new pod on its next schedule, and that pod may read an old key. That is
the gap Lastseen is built to watch. See [the blog draft](../blog/draft-revoking-is-the-riskiest-step.md).

Lastseen does not restart anything and does not read Reloader's annotations.

## Using them together

Reloader is configured on the workload, with annotations such as
`reloader.stakater.com/auto` or `secret.reloader.stakater.com/reload`. Check the
Reloader documentation for your version, including which workload kinds it
supports. Do not assume it handles CronJobs.

[NOT TESTED IN CI - EXTERNAL CONTROLLER] A Deployment configured for Reloader:

```yaml lastseen-not-a-resource
apiVersion: apps/v1
kind: Deployment
metadata:
  name: payments-api
  namespace: payments
  annotations:
    secret.reloader.stakater.com/reload: "db-creds"
spec:
  replicas: 2
  selector:
    matchLabels:
      app: payments-api
  template:
    metadata:
      labels:
        app: payments-api
    spec:
      containers:
        - name: api
          image: registry.example/payments-api:1.4.2
          env:
            - name: DB_PASSWORD
              valueFrom:
                secretKeyRef:
                  name: db-creds
                  key: DB_PASSWORD
```

[VERIFIED IN KIND] The rotation that watches the same Secret. Set `distributedAt`
to the moment the new value went into the Secret:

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
    scheduleSlackPercent: 150
  distributedAt: "2026-12-12T10:00:00Z"
```

## What the Kind test does

`scripts/test-integrations.sh` patches a pod template annotation on
`Deployment/payments-api`, with the field manager `reloader-simulation`, and waits
for the rollout. It then checks that the rotation's generation and `.spec` did not
move, that `status.rolledAt` is still set, and that the manager owns no `.spec`
field. It proves that a rollout caused by a tool like Reloader does not disturb the
rotation. It does not prove anything about the real Reloader.

## Limits

- The observation window runs from `rolledAt`, which is set when all consumers
  have rolled. A later restart does not move it. See [REASON_CODES.md](../REASON_CODES.md)
  for `LS-WINDOW-NOT-ELAPSED`.
- A CronJob with no running pod is linked to the Secret by inference. Lastseen blocks
  with `LS-CONSUMER-INFERRED-UNVERIFIED` between its runs. The benchmark measured
  how often that blocks a verdict that would have been fine. See
  [../benchmarks/RESULTS.md](../benchmarks/RESULTS.md).
