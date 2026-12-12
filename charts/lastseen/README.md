# lastseen Helm chart

Installs the advisory-only lastseen operator. It never revokes, deletes or alters a credential,
and never changes workloads or Secrets.

## Install

Released versions are published to `oci://ghcr.io/lastseen-operator/charts/lastseen`
(see [docs/RELEASING.md](../../docs/RELEASING.md)):

```sh
helm install lastseen oci://ghcr.io/lastseen-operator/charts/lastseen --version <version> \
  -n lastseen-system --create-namespace
```

To run unreleased code, build the image yourself and point the chart at it:

```sh
helm install lastseen charts/lastseen -n lastseen-system --create-namespace \
  --set image.repository=<your-registry>/lastseen-operator --set image.tag=<your-tag>
```

Install once per cluster. The CRDs and ClusterRoles are cluster-wide.

## Upgrading CRDs: Helm does not do this for you

Helm v3 and v4 install the files in `crds/` only when the CRD does not exist yet.
`helm upgrade` does **not** update them, and `helm uninstall` does **not** delete them.

Before every `helm upgrade`, apply the CRDs from the chart version you are upgrading to:

```sh
# 1. Get the CRDs: use a checkout of the new version, or
#    helm pull oci://ghcr.io/lastseen-operator/charts/lastseen --version <version> --untar
#    and use lastseen/crds/ below. Then review what would change.
kubectl diff --server-side --force-conflicts -f charts/lastseen/crds/
# 2. Apply.
kubectl apply --server-side --force-conflicts -f charts/lastseen/crds/
# 3. Wait until the API server serves them.
kubectl wait --for=condition=Established --timeout=60s -f charts/lastseen/crds/
# 4. Upgrade the release.
helm upgrade lastseen charts/lastseen -n lastseen-system --reset-then-reuse-values
```

`--force-conflicts` is needed because Helm created the CRDs, so it owns their fields.
It overwrites manual edits to these CRDs, which is why you run the diff first.
`kubectl diff` exits 1 when there are differences. `--reset-then-reuse-values` needs Helm 3.14 or later.

Do not delete a CRD to upgrade it: deleting it deletes every object of that kind.

## Permissions

| Object | Scope | Grants |
| --- | --- | --- |
| `*-manager-role` ClusterRole | cluster | read workloads and lastseen resources, update lastseen status, create events. No Secrets. |
| `*-manager-secrets-role` Role | release namespace | `get` on Secrets |
| `*-leader-election-role` Role | release namespace | Leases and events |
| `*-metrics-auth-role` ClusterRole | cluster | create TokenReviews and SubjectAccessReviews (only with secure metrics) |

Put audit credential Secrets in the release namespace.

## watchNamespaces

`watchNamespaces` limits which `CredentialRotation` objects are reconciled. Objects in other
namespaces are ignored and get no status. It is **not** a security boundary: the ClusterRole
stays cluster-wide. `ProviderConfig` is cluster-scoped and unaffected.

## Metrics

Metrics are served on HTTPS port 8443. A scraper needs the `*-metrics-reader` ClusterRole bound to its
ServiceAccount. The chart does not create that binding.

## Not supported by the chart yet

Notification webhook flags are not exposed as values.
