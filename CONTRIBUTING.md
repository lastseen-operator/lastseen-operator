# Contributing

Thank you for helping. Please read this page and CODE_OF_CONDUCT.md first.

## Sign your commits (DCO)

Every commit needs a sign-off. It is a statement that you have the right to submit the change.

    git commit -s -m "feat: describe the change"

The sign-off line must use the same email as the commit author. A check runs on every pull request.

Commit messages follow Conventional Commits (feat, fix, docs, test, build, ci, chore, refactor). One logical change per commit.

## Build and test

    make manifests generate   # regenerate CRDs and deepcopy code
    make test                 # unit and envtest tests
    make lint                 # linters

You need Go (the version in go.mod), make, and Docker for end-to-end tests. A development container is provided in .devcontainer.

Never edit generated files by hand (zz_generated.*, config/crd/bases, config/rbac/role.yaml). Change the Go markers and regenerate.

## Run the operator

There are two ways to run it. They answer different questions.

### make dev: fast local loop (does not verify RBAC)

    make dev

This creates (or reuses) a Kind cluster named lastseen-dev, installs the CRDs, creates the lastseen-system namespace, and runs the manager on your own machine with POD_NAMESPACE=lastseen-system and --shadow-mode=true. It needs Docker, Kind and kubectl.

Read this before trusting a green run: the manager runs **outside the cluster with your kubeconfig credentials**, which on a Kind cluster are cluster-admin. It does not use the operator's ServiceAccount, Role or ClusterRole. A missing or too-narrow RBAC rule will not show up here, and a rule that is too wide will not either. Use make dev to work on logic, not to check permissions.

It switches your current kubectl context to kind-lastseen-dev. Stop it with Ctrl-C. Remove the cluster with:

    kind delete cluster --name lastseen-dev

### make kind-smoke: in-cluster check (verifies RBAC)

    make kind-smoke

This builds the manager image, deploys it into a throwaway single-node Kind cluster named lastseen-smoke with the real manifests and ServiceAccount, and checks the result from inside the cluster: the permissions the ServiceAccount actually has (kubectl auth can-i), that no workload or Secret was changed by the manager, and that no credential value appears in logs or status. Credentials used by the test are generated at run time and thrown away with the cluster. Nothing is hardcoded or committed.

Run make kind-smoke before any change to RBAC markers, config/rbac or config/manager. The cluster is deleted when the script exits, also on failure.


## Rules that every change must respect

1. Zero secrets: no secret value may appear in custom resources, status, logs, Events, errors, test output or documentation. Names and non-secret key identifiers only.
2. Advisory only (versions 0.x): no code path may revoke, delete or alter a provider credential, or change workloads or Secrets.
3. API stability: after the v1alpha1 types are merged, a schema change needs an ADR.
4. Honest limits: what the project cannot prove belongs in docs/THREAT_MODEL.md, not in implied claims.
5. Errors and messages are read by users. Write them clearly and link to documentation for any specialist term.

## How decisions are made

Significant decisions are recorded as architecture decision records in docs/adr (index: docs/adr/README.md). To propose one, open a pull request adding the next numbered file with Context, Decision, Consequences and Alternatives. See GOVERNANCE.md for how it is decided.

## Where to start

- Issues labelled "good first issue" and "help wanted".
- To add support for a new credential provider, open a "provider request" issue first.
- Questions and ideas: GitHub Discussions.

## Reporting security problems

Do not use public issues. See SECURITY.md.

## Documentation examples

Every YAML block in docs/*.md must carry one of these tags after the word yaml. A test (docs/docs_test.go) checks them against the real CRDs:

- lastseen-example: must be accepted by the API server.
- lastseen-example-rejected: must be rejected. The first line is a comment of the form "# expect: some text" that the rejection message must contain.
- lastseen-status-example: a whole object including status, which must be accepted.
- lastseen-not-a-resource: any other YAML, not checked.

Never put a secret value in an example, not even a fake one that looks real.
