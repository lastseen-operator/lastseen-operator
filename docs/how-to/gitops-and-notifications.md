# GitOps and notifications

`CredentialRotation` and `ProviderConfig` are ordinary Kubernetes resources, so
you can keep them in Git and apply them with Argo CD, Flux or `kubectl apply`.
This page covers what belongs in Git and where to find the integration details.
The full guide is [GitOps](../GITOPS.md).

## What to keep in Git

Commit the `spec`. Do not commit `status`: the operator writes it through the
status subresource, and a copy in Git would only drift.

```yaml lastseen-example
apiVersion: security.lastseen-operator.github.io/v1alpha1
kind: CredentialRotation
metadata:
  name: billing-db-rotation
  namespace: billing
spec:
  providerRef:
    name: billing-postgres
  target:
    identity: billing_app
  targetSecretRef:
    name: billing-db-v1
  keyMapping:
    oldKeyField: password-v1
    newKeyField: password-v2
  distributedAt: "2026-12-17T09:00:00Z"
```

`distributedAt` is your assertion that the new credential was made available.
Committing it is how you tell Lastseen that distribution happened. It can be set
once and cannot be changed or removed afterwards.

## Fields that cannot change

The API server rejects changes to `providerRef`, `target.identity`,
`targetSecretRef` and `keyMapping` after creation. To rotate a different
credential, create a new `CredentialRotation` with a new name instead of editing
the old one. A GitOps tool that tries to change one of these fields will report a
sync error; that is the API working as designed.

## Integrations

Each of these pages covers one tool and what to configure:

- [Argo CD](../integrations/argocd.md)
- [Flux](../integrations/flux.md)
- [External Secrets Operator](../integrations/external-secrets.md)
- [Reloader](../integrations/reloader.md)
- [HashiCorp Vault](../integrations/vault.md)

The [integrations overview](../integrations/README.md) describes how each tool
interacts with Lastseen.

## Notifications

Lastseen can send verdict changes to a webhook or Slack. Notifications and shadow
mode are defined in [ADR-010](../adr/010-notifications-and-shadow.md), and the
[GitOps guide](../GITOPS.md) lists the options for turning them on. The manager
runs in shadow mode by default.

The zero-secret rule applies to notifications as it does everywhere else: no
secret value appears in them.
