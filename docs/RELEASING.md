# Releasing

## Versioning

Releases use [Semantic Versioning](https://semver.org). Git tags are `vX.Y.Z`; the chart and image versions drop the `v`.

- `0.x.y`: the project is pre-alpha. A minor release may contain breaking changes, listed under "Breaking changes"
  in the release notes. A patch release does not.
- `1.0.0` and later: breaking changes need a new major version.

`v1.0.0` is cut only when the CRD API has a stable version and an upgrade path from `v1alpha1` is tested.

## API stability and deprecation

`security.lastseen-operator.github.io/v1alpha1` may change. These rules apply:

- Any CRD schema change needs an ADR.
- A change that stored objects would not survive needs a new API version. Before two versions are served,
  the release must ship conversion (a conversion webhook, or identical schemas with no conversion) and a tested
  storage migration procedure.
- A deprecated API version is marked deprecated in the CRD and stays served for at least one minor release
  and at least three months before removal.

Helm does not upgrade CRDs. See the [chart README](../charts/lastseen/README.md).

## One-time repository setup

1. Protect `main` with a repository ruleset: require pull requests and the CI checks.
2. Add a tag ruleset for `v*` that restricts who can create, move or delete release tags.
3. After the first release, set both GHCR packages (`lastseen-operator` and `charts/lastseen`) to public.
   New packages are private, and anonymous verification and installs fail until you change this.

The repository must be public for artifact attestations on a free plan and for the public Scorecard badge.

## Cut a release

1. Set `version` and `appVersion` in `charts/lastseen/Chart.yaml`, merge to `main`, and wait for CI to pass.
2. Tag that commit and push the tag. `git tag -s` needs a GPG or SSH signing key configured in git.

   ```sh
   git switch main && git pull --ff-only
   git tag -s v0.1.0 -m "v0.1.0"
   git tag -v v0.1.0
   git push origin v0.1.0
   ```

3. Watch the `Release` workflow. It verifies the commit, publishes the image, then the chart, then the GitHub Release.
4. Run the verification commands below against the published release.

If a job fails, fix the cause and use "Re-run failed jobs". If the fix needs a new commit, release a new patch
version. Do not move a published tag.

## Verify a release

You need [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) v3, the
[GitHub CLI](https://cli.github.com), Docker with buildx, and `jq`.

```sh
VERSION=0.1.0
REPO=lastseen-operator/lastseen-operator
IMAGE=ghcr.io/${REPO}
IDENTITY="^https://github\.com/${REPO}/\.github/workflows/release\.yml@refs/tags/v${VERSION//./\\.}$"
ISSUER=https://token.actions.githubusercontent.com
```

Image signature and build provenance:

```sh
cosign verify "${IMAGE}:${VERSION}" \
  --certificate-identity-regexp "${IDENTITY}" --certificate-oidc-issuer "${ISSUER}"
gh attestation verify "oci://${IMAGE}:${VERSION}" --repo "${REPO}" \
  --signer-workflow "${REPO}/.github/workflows/release.yml"
```

SBOM attestation. SBOMs are attached to each platform image, not to the multi-platform index:

```sh
DIGEST=$(docker buildx imagetools inspect --raw "${IMAGE}:${VERSION}" |
  jq -er '.manifests[] | select(.platform.architecture == "amd64") | .digest')
cosign verify-attestation "${IMAGE}@${DIGEST}" --type spdxjson \
  --certificate-identity-regexp "${IDENTITY}" --certificate-oidc-issuer "${ISSUER}" >/dev/null
```

Chart signature:

```sh
cosign verify "ghcr.io/lastseen-operator/charts/lastseen:${VERSION}" \
  --certificate-identity-regexp "${IDENTITY}" --certificate-oidc-issuer "${ISSUER}"
```

Release files:

```sh
gh release download "v${VERSION}" --repo "${REPO}" --dir "lastseen-${VERSION}"
cd "lastseen-${VERSION}"
sha256sum -c SHA256SUMS
for f in kubectl-lastseen-* install.yaml sbom*.spdx.json; do
  gh attestation verify "$f" --repo "${REPO}" \
    --signer-workflow "${REPO}/.github/workflows/release.yml"
done
```

A checksum alone proves nothing about who built a file. The attestation check does.

## What this does and does not claim

The provenance comes from the same workflow that builds the artifacts. GitHub describes artifact attestations
on their own as SLSA v1.0 Build Level 2. Build Level 3 also needs the build to run in an isolated reusable
workflow, which this project does not do yet.
