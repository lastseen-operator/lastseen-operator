# Contributing

Thank you for helping. This page is the short version. The full rules are in
[CONTRIBUTING.md](../../CONTRIBUTING.md), and the project follows its
[code of conduct](../../CODE_OF_CONDUCT.md).

## Before you start

Three rules shape every change:

1. **Zero secrets.** No secret value in a custom resource, status, log, Event, error, test output or document.
2. **Advisory only.** No code path may revoke, delete or alter a provider credential, and the operator never mutates workloads or Secrets.
3. **API stability.** `v1alpha1` is frozen. A schema change needs an ADR first. If you need a field that does not exist, open an issue and propose it.

Read the [decision records](../adr/README.md), starting with ADR-000 to ADR-003.
[AGENTS.md](../../AGENTS.md) describes the same rules for AI coding agents and
for people.

## Make a change

```bash
make test
make lint
```

On a machine with little memory, limit Go's parallelism:

```bash
GOFLAGS=-p=1 make test
GOFLAGS=-p=1 make lint
```

| Command | What it checks |
|---|---|
| `make test` | Regenerates manifests and code, runs unit and envtest tests, and checks that RBAC is no wider than ADR-001 allows. |
| `make lint` | Runs `golangci-lint`. |
| `make bench-smoke` | A fast benchmark gate that fails on a false-safe result outside the documented weaknesses. |
| `make sync-docs` | Regenerates the CRD reference pages from `config/crd/bases`. |
| `make docs-build` | Checks that the reference pages are current, then builds the site with `mkdocs build --strict`. |
| `make quickstart-test` | Runs the commands in the [quickstart](../quickstart.md) on a throwaway Kind cluster. |

Never edit generated files by hand (`zz_generated.*`, `config/crd/bases`,
`config/rbac/role.yaml`). Change the markers in the Go types and run
`make manifests generate`.

## Commits

Use [Conventional Commits](https://www.conventionalcommits.org/), one logical
change per commit, and sign off every commit for the Developer Certificate of
Origin:

```bash
git commit -s -m "docs: explain observation windows"
```

## Write documentation

Documentation is part of the product. Say what happened and what to do, and link
to a page for any specialist term.

Every YAML block under `docs/` is checked against the real CRDs by a test, and
must carry one of these tags after `yaml`:

| Tag | Use it for |
|---|---|
| `lastseen-example` | A valid resource. The test sends it to a real API server as a dry run. Do not use the words revoke, delete or safe inside these blocks. |
| `lastseen-example-rejected` | A resource the API must reject. The first line must be `# expect: <text from the error>`. |
| `lastseen-status-example` | A resource whose `status` section is valid. |
| `lastseen-not-a-resource` | Any other YAML. |

The generated pages under `reference/` are the only exception to hand-written
documentation: change the CRD markers instead and run `make sync-docs`.

## Get in touch

- [Governance](../../GOVERNANCE.md) and [maintainers](../../MAINTAINERS.md)
- [Security policy](../../SECURITY.md) for vulnerabilities
