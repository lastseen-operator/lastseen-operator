# Launch Checklist & Post-v0.1 Milestones

This document tracks the pre-launch gates for publishing `lastseen-operator`, the announcement plan, and how the project maps honestly to future CNCF Sandbox criteria.

## 1. Pre-Launch Gates

Complete every item before announcing publicly:

- [ ] **Clean-clone quickstart on a fresh machine:** Clone into a fresh directory on a clean VM or runner and pass `make quickstart-test` plus a manual walkthrough of [docs/quickstart.md](quickstart.md) without prior caches.
- [ ] **External security review of the threat model:** Have at least one external reviewer (outside the sole maintainer) review [docs/THREAT_MODEL.md](THREAT_MODEL.md) and confirm blind spots, RBAC bounds, and PostgreSQL audit-role assumptions are accurately stated.
- [ ] **Create the 12 seed issues:** Run `./scripts/seed-issues.sh --create-labels` (after verifying with `--dry-run`) to populate the issues defined in [docs/issues-seed.md](issues-seed.md).
- [ ] **Enable GitHub Discussions:** Turn on GitHub Discussions and create the 5 categories listed in [docs/COMMUNITY.md](COMMUNITY.md) (`Announcements`, `Q&A / Help`, `Provider Adapters`, `Ideas & Roadmap`, `Show & Tell`).
- [ ] **Branch protection and tag protection:** Protect `main` and `v*` release tags with required CI checks (`verify-generated`, `test`, `lint`, `vuln`, `integration-pg`, `verify-release`, `helm-kind`, `docs-build`, `quickstart-kind`, and DCO).
- [ ] **OpenSSF Scorecard baseline:** Confirm `scorecard.yml` has completed at least one run on `main` so the Scorecard badge in `README.md` displays a live score.
- [ ] **Demo recording:** Run `./scripts/record-demo.sh` on a real cluster to generate `docs/assets/quickstart.cast` and verify playback with `asciinema play`.

## 2. Announcement Plan

Once all pre-launch gates pass:

1. **Publish the launch blog post:** Complete human editorial review of `docs/blog/draft-revoking-is-the-riskiest-step.md`, move it out of draft status, and publish.
2. **CNCF Slack:** Post a concise, honest summary (advisory-only v0.x, threat model link, 10-minute Kind quickstart) in:
   - `#kubernetes-operators`
   - `#sig-security`
   - `#contribex` (highlighting `good first issue` seed issues)
3. **Relevant SIG channels & Kubernetes forums:** Share in Kubernetes Discuss (`discuss.kubernetes.io`) and relevant SIG Security / SIG Apps mailing lists or office hours where appropriate.
4. **GitHub Discussions:** Post the v0.1 announcement in the **Announcements** category linking to [ROADMAP.md](../ROADMAP.md) and [ADOPTERS.md](../ADOPTERS.md).

## 3. CNCF Sandbox Readiness (Later Milestone)

CNCF Sandbox is a **post-v0.1 / post-v0.2 milestone**, not a Day 1 target. The table below maps CNCF Sandbox criteria honestly to current status:

| CNCF Sandbox Criterion | Current Status | Gap to Close Before Applying |
| --- | --- | --- |
| **Apache-2.0 license & DCO** | Met (`LICENSE`, `dco.yml`) | Maintain on all contributions. |
| **Code of Conduct & Governance** | Met (`CODE_OF_CONDUCT.md`, [GOVERNANCE.md](../GOVERNANCE.md)) | Keep updated as maintainers join. |
| **Security policy & threat model** | Met ([SECURITY.md](../SECURITY.md), [docs/THREAT_MODEL.md](THREAT_MODEL.md)) | Complete external security review and address findings. |
| **OpenSSF Best Practices / Scorecard** | In progress ([docs/openssf-checklist.md](openssf-checklist.md)) | Run `scorecard.yml` on `main` and complete OpenSSF Best Practices passing badge. |
| **Public releases & signed artifacts** | Pipeline ready (`release.yml`) | Cut and verify `v0.1.0` and `v0.2.0` releases. |
| **Independent maintainers (2+ orgs)** | Not yet met (sole maintainer) | Onboard at least one additional maintainer from a different organization. |
| **External adopters** | Not yet met ([ADOPTERS.md](../ADOPTERS.md) is empty) | Document real staging/production evaluations from external adopters. |
| **Trademark / name clearance** | Not yet met (see [docs/PROJECT_VARS.md](PROJECT_VARS.md)) | Complete trademark check before CNCF application. |
