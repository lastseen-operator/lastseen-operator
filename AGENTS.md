# AGENTS.md

Guidance for AI coding agents and new contributors. Keep changes small and honest.

## What this project is

lastseen-operator is a Kubernetes operator (Go, kubebuilder v4, controller-runtime) that advises whether an old credential is safe to revoke. In versions 0.x it is advisory only.

## Read first

1. docs/adr/ (decisions; start with 001, 002, 003)
2. docs/PROJECT_VARS.md (names, group, module)
3. api/v1alpha1/*_types.go and PROJECT
4. docs/VERIFICATION_RESULTS.md (what is confirmed and what is not)
5. docs/ARCHITECTURE.md and docs/THREAT_MODEL.md (components and honest limits)

## Hard rules

- Zero secrets. No secret value in custom resources, status, logs, Events, errors, test output or docs. Names and non-secret key identifiers only.
- Advisory only. No code path may revoke, delete or alter a provider credential. The operator never mutates workloads or Secrets. Phases Revocable and Revoked stay unreachable until an ADR approves revocation, and a test asserts this.
- Never read application Secrets. The only Secret the operator reads is the provider audit credential, in its own namespace (docs/adr/001 and 003).
- API stability. v1alpha1 is frozen. A schema change needs an ADR first. If you need a missing field, stop and propose it.
- Scope. Do only the task requested. No speculative features.
- Truthfulness. Never claim a command passed unless you ran it. Show the last lines of each gate.
- Honest limits. What cannot be proven goes in docs/THREAT_MODEL.md.

## Code conventions

- Reconcilers are thin: they fetch, call pure functions in internal/ packages, and write status. Logic lives in testable functions.
- Follow Kubernetes API conventions: conditions, observedGeneration, status subresource.
- Inject the clock. Never call time.Now() in logic that tests cover.
- Messages written to status or Events come from fixed templates, never from provider output.
- Error messages say what happened and what to do, and link to docs for specialist terms.

## Redaction and providers

- Log through a sink wrapped by internal/redact (NewLogSink). Write Event messages and status text with Registry.Message, which redacts before it clips.
- Register every secret value the process holds. If Register returns ErrTooShort, ErrLowEntropy or ErrCollidesWithMarker, stop using that credential and report CredentialNotRedactable. Never carry on without redaction.
- A provider is read-only and returns zero Evidence on any error. NotUsed proves non-use only with Full coverage. Every provider must pass internal/provider/conformance.
- YAML in docs/*.md needs a lastseen-* tag (see CONTRIBUTING.md). docs/docs_test.go checks it against the real CRDs.

## Generated files

Never hand-edit zz_generated.*, config/crd/bases/*, config/rbac/role.yaml. Change the markers, then run:

    make manifests generate

## Commands

    make manifests generate   # regenerate
    make test                 # unit and envtest tests
    make lint                 # golangci-lint (pinned version in the Makefile)
    hack/check-rbac.sh        # fails if RBAC contains a wildcard

## Tests

- Negative tests change exactly one thing from a proven-valid baseline, and assert the error type and a message substring, never only err != nil.
- CEL validation is enforced by the kube-apiserver that envtest runs (ENVTEST_K8S_VERSION in the Makefile), not by the k8s.io/api version in go.mod.

## Commits

Conventional Commits, one logical change per commit, signed off (git commit -s).

## Before you finish

Run the commands above, confirm git status is clean, and report anything incomplete. Never half-finish silently.
