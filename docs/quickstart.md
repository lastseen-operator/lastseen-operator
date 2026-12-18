# Quickstart

In about ten minutes you will run Lastseen on a throwaway Kind cluster and watch
it refuse to bless retiring an old credential, and say why. A nightly CronJob
still uses the old credential, and nothing can show who else does. The verdict is
`Blocked`.

Nothing is revoked, deleted or changed. In v0.x Lastseen only gives advice.

!!! note "This page is a test"
    The commands in steps 2 to 7 are fenced as `bash quickstart-run`.
    `scripts/test-quickstart.sh` extracts exactly those commands from this file,
    runs them on a fresh Kind cluster and checks the result. CI runs it, and fails
    if the commands take longer than ten minutes. If this page and the software
    disagree, CI fails. You can run the same check yourself with
    `make quickstart-test`.

## What you need

| Tool | Notes |
|---|---|
| Docker | Running, with room for one image build. |
| [Kind](https://kind.sigs.k8s.io/) | The tested version is v0.33.0. |
| `kubectl` | Any version close to the cluster's. |
| Go and `make` | To build the CLI and install the operator from this repository. |

Run every command from the root of a checkout of this repository.

## 1. Create a cluster and load the operator image

These commands set up the cluster. They are not part of the ten-minute budget, and
the test runs the same steps itself with a throwaway kubeconfig.

```bash
export LASTSEEN_IMAGE=lastseen-operator:quickstart
kind create cluster --name lastseen-quickstart
docker build --platform linux/amd64 --provenance=false -t "${LASTSEEN_IMAGE}" .
kind load docker-image "${LASTSEEN_IMAGE}" --name lastseen-quickstart
```

`--platform linux/amd64` matches a typical Kind node. Drop it on an Arm machine.
`--provenance=false` keeps the image loadable into Kind.

## 2. Install the operator

```bash quickstart-run
make deploy IMG="${LASTSEEN_IMAGE}"
kubectl -n lastseen-system rollout status deployment/lastseen-controller-manager --timeout="${SMOKE_WAIT:-180s}"
```

This installs the two CRDs and the operator in the `lastseen-system` namespace.

## 3. Create a workload that still uses the old credential

The demo story: the Secret `db-creds-v1` is being retired. An API Deployment
already moved to `db-creds-v2`, but a nightly CronJob still reads `db-creds-v1`.

The Secret values are random and are never printed.

```bash quickstart-run
make build-cli
kubectl apply -f demo/3am-cronjob/namespace.yaml
token() { local t; t="$(head -c 48 /dev/urandom | base64 | tr -dc 'A-Za-z0-9')"; printf '%s' "${t:0:24}"; }
kubectl -n lastseen-demo create secret generic db-creds-v1 --from-file=password=<(token)
kubectl -n lastseen-demo create secret generic db-creds-v2 --from-file=password=<(token)
kubectl -n lastseen-demo apply -f demo/3am-cronjob/deployment-api.yaml
kubectl -n lastseen-demo apply -f demo/3am-cronjob/cronjob-nightly.yaml
```

## 4. Ask Lastseen for advice

A `CredentialRotation` says which Secret you plan to retire and which provider
holds the usage records. This quickstart points at a database that does not
exist on purpose: with no way to see who uses the old credential, Lastseen must
not call it unused.

```bash quickstart-run
kubectl -n lastseen-system create secret generic lastseen-quickstart-audit \
  --from-literal=username=lastseen_audit \
  --from-file=password=<(token)
kubectl apply -f - <<'EOF'
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: ProviderConfig
metadata:
  name: quickstart-no-database
spec:
  type: postgresql
  allowedNamespaces:
    - lastseen-demo
  adminSecretRef:
    name: lastseen-quickstart-audit
    usernameKey: username
    passwordKey: password
  postgresql:
    host: postgres.invalid
    port: 5432
    database: postgres
    sslMode: verify-full
EOF
kubectl apply -f - <<'EOF'
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: quickstart
  namespace: lastseen-demo
spec:
  providerRef:
    name: quickstart-no-database
  target:
    identity: app_user
  targetSecretRef:
    name: db-creds-v1
EOF
```

## 5. Wait for the first verdict

```bash quickstart-run
kubectl -n lastseen-demo wait credentialrotation/quickstart \
  --for=jsonpath='{.status.gateVerdict.decision}'=Blocked --timeout="${SMOKE_WAIT:-180s}"
```

## 6. Read the explanation

First, which consumers Lastseen found. The CLI exits with code 2 when it finds
consumers, which is the expected result here.

```bash quickstart-run
echo "Consumers found for Secret db-creds-v1:"
./bin/kubectl-lastseen scan -n lastseen-demo --secret db-creds-v1 --check-keys || test $? -eq 2
echo
echo "Why the verdict is Blocked (reasons and missing evidence):"
kubectl -n lastseen-demo get credentialrotation quickstart \
  -o jsonpath='{range .status.gateVerdict.reasons[*]}{.code}: {.message}{"\n"}{end}'
echo
```

## 7. See the verdict

```bash quickstart-run
kubectl -n lastseen-demo get credentialrotations
```

The `Verdict` column shows `Blocked`.

## What you just saw

- **Consumers.** Lastseen found the CronJob that still references `db-creds-v1`. Retiring that credential would break the job at its next run.
- **Missing evidence.** No database was reachable, so Lastseen could not rule out other users. It reports that as a reason and blocks. Missing evidence is never read as "unused".
- **No action.** Lastseen changed nothing in the cluster or at any provider.

To get a real verdict, connect a real database with
[Create a PostgreSQL audit role](how-to/postgresql-audit-role.md). To understand
the fields you just read, see [The verdict model](concepts/verdict-model.md).

## Clean up

```bash
kind delete cluster --name lastseen-quickstart
```

## If something goes wrong

Look at the operator's log, then the object's status:

```bash
kubectl -n lastseen-system logs deployment/lastseen-controller-manager --tail=50
kubectl -n lastseen-demo get credentialrotation quickstart -o yaml
```

The [runbook](RUNBOOK.md) lists common problems and the [reason codes](REASON_CODES.md)
explain each message.
