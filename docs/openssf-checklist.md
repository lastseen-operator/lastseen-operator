# OpenSSF checklist

Where each [Scorecard check](https://github.com/ossf/scorecard/blob/main/docs/checks.md) and related practice
stands. "In repo" means the file exists, not that Scorecard has scored it. This is not an OpenSSF Best Practices
badge: that needs a separate self-assessment at [bestpractices.dev](https://www.bestpractices.dev).

| Criterion | Status | Evidence or TODO |
| --- | --- | --- |
| Token-Permissions | In repo | `ci.yml`, `release.yml`, `scorecard.yml` default to `contents: read`. |
| Pinned-Dependencies | Partial | Actions are pinned by commit SHA. TODO: pin `Dockerfile` base images by digest; `go install` tools in the `Makefile` are pinned by version only; Kind node image and `postgres:17-alpine` are not pinned by digest. |
| Binary-Artifacts | To check | No binaries should be committed. `git ls-files --eol` marks binary files with `i/-text`. |
| Code-Review | Gap | One maintainer cannot review their own changes. Needs a second reviewer. |
| Branch-Protection | TODO | Add the rulesets described in [RELEASING.md](RELEASING.md). |
| CI-Tests | In repo | `ci.yml` runs tests, lint, chart checks and a Kind install on pull requests. |
| SAST | TODO | `golangci-lint` runs in CI, but no SAST tool that Scorecard detects. Add CodeQL. |
| Fuzzing / falsification benchmark | Partial | `bench/` is a falsification benchmark (`make bench-smoke`). It is not fuzzing. TODO: Go fuzz tests for parsers. |
| Dependency-Update-Tool | TODO | Add `.github/dependabot.yml` for `gomod`, `github-actions` and `docker`. |
| Vulnerabilities | In repo | `make vuln` (govulncheck) in CI and before release. |
| Signed-Releases | In repo, unexercised | `release.yml` signs the image and chart and attaches provenance. Needs a first tag. |
| SBOM | In repo, unexercised | SPDX SBOM per image platform, attested and attached to the release. |
| Security-Policy | In repo | [SECURITY.md](../SECURITY.md) |
| License | In repo | [LICENSE](../LICENSE), Apache-2.0 |
| DCO | Partial | [CONTRIBUTING.md](../CONTRIBUTING.md) requires `git commit -s`. TODO: enforce it with a required check. |

Other Scorecard checks (Dangerous-Workflow, Maintained, Contributors, Packaging, CII-Best-Practices, Webhooks)
are not tracked here.
