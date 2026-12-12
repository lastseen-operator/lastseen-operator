# Safety checklist for a pilot

Lastseen cannot revoke anything, but a pilot can still go wrong in two ways: you
could trust a verdict more than its evidence deserves, or you could give the
operator more access than it needs. Work through the stages in order. Do not
skip a stage, and do not move on while a box is unchecked.

A verdict is evidence, not proof. In every stage, a human decides about revocation.

## Stage 1: read-only CLI scan (no operator installed)

Nothing is installed in the cluster. The CLI reads workload specs only.

- [ ] Build the CLI: `make build-cli`. It writes `bin/kubectl-lastseen`.
- [ ] Use a kubeconfig context with read access to workloads in one namespace.
- [ ] Run a scan for one Secret:

```bash
bin/kubectl-lastseen scan --namespace payments --secret db-creds --check-keys
```

- [ ] Read the exit code. 0 means no known references remain in the scanned scope; 2
      means consumers were found or nothing could be assessed; 1 is an error.
- [ ] For every consumer listed, check it by hand: is it the one you expected?
- [ ] List the consumers the scan **cannot** see (runtime reads of the Kubernetes API,
      other namespaces, other clusters, laptops, scripts) and write down who owns them.
- [ ] Note that the scan does not look at database sessions at all.

Exit criterion: you know every workload that references the old Secret, and you have
an owner for every consumer that the scan cannot see.

## Stage 2: non-production cluster, monitoring-only role, shadow mode

- [ ] The cluster is not production. Nothing in it matters if a verdict is wrong.
- [ ] Create a database role for the operator that can **only** read statistics:

      grant `pg_read_all_stats` to it, and nothing else. It must not own objects and
      must not be the role being rotated.
- [ ] Store that role's credential in a Secret **in the operator's own namespace**.
      The operator reads only that one Secret and has no access to Secrets elsewhere.
- [ ] Use TLS to the database (`sslMode: require` or stronger).
- [ ] Install the operator with `--shadow-mode=true`. This is the default. In
      shadow mode a verdict is recorded as an observation and nothing else happens.
- [ ] Confirm the manager's RBAC has no write verb on Secrets or workloads. Run
      `hack/check-rbac.sh`, and `make kind-smoke` on a scratch cluster if you can.
- [ ] Create one `ProviderConfig` and wait for `Ready`. Restrict it with
      `allowedNamespaces` to the namespace you test.
- [ ] Rotate a **test** credential and create a `CredentialRotation` with a realistic
      `minObservationWindow`. Do not shorten the window to get a result sooner.
- [ ] Read `kubectl describe credentialrotation NAME` for the conditions, reason codes
      and evidence. Learn what each code means ([../REASON_CODES.md](../REASON_CODES.md)).
- [ ] Break it on purpose: leave an old client connected, then watch the verdict stay
      `Blocked`. Open and close a connection faster than 15 seconds and see that the
      tool can miss it.
- [ ] Check that no Secret value appears in logs, status or Events. Never run
      `kubectl get secret -o yaml`.

Exit criterion: for at least a few rotations, you have compared the verdict with what
you know to be true, and you have written down every disagreement.

## Stage 3: production, advisory only

- [ ] Stage 2 produced no unexplained disagreement.
- [ ] The operator is still in `--shadow-mode=true`. Nothing in this stage changes that.
- [ ] The rotation's `ProviderConfig` points at the production database with the same
      monitoring-only role, scoped by `allowedNamespaces`.
- [ ] You have an owner for every consumer that cannot be seen from the cluster, and
      each has confirmed in writing that nothing of theirs uses the old credential.
- [ ] Before any revocation, run the report and keep its output:

```bash
bin/kubectl-lastseen report --namespace payments --output json
```

- [ ] The decision is `SafeToRevoke`, the confidence is the one you require, `firstEligibleAt`
      has passed, and **no** reason code is listed.
- [ ] You have read the blind spots again, and you know which of them apply to this
      database (short connections, idle connections, a workload that runs less often than
      the window).
- [ ] Revoke by hand, through your own change process, with a way back.
- [ ] Afterwards, check what broke, if anything, and report it with
      [FEEDBACK_TEMPLATE.md](FEEDBACK_TEMPLATE.md). A false go-ahead is the most useful
      report you can send.

## Stop conditions

Stop and report if any of these happens:

- the verdict says `SafeToRevoke` and a consumer then fails;
- a credential or connection string appears in logs, status or Events;
- the operator asks for more RBAC than the manifests grant;
- you are tempted to shorten the observation window.
