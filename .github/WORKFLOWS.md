# GitHub Actions

| Workflow | Runs on | Does |
|---|---|---|
| `ci.yml` | pull requests; pushes to `main`, `beta`, `alpha` | `verify` (build, vet, lint, race tests, coverage, deployment checks), `security` (govulncheck on both modules, short fuzz of the protocol decoders), `distributions` (`make distro-test` on amd64 and arm64: each provider applied twice on Debian 12/13, Ubuntu 24.04/26.04 and Rocky 9; image digests are bumped by hand in `scripts/test-distributions.sh`), then `orchestrate-release` on the three branches and `publish-image` (every `main` push; a release on `beta`/`alpha`). A push whose commit is `chore(<branch>): release …` skips the checks (the release pull request ran them) and only releases. A pull request that changes only untested files skips them too (see "Skipped pull requests") |
| `release.yml` | called by `ci.yml` after the checks pass, or directly on a release merge | Release Please for the branch's channel; on a new release builds the Linux archives and bare static binaries, uploads them with `checksums.txt` and attests them |
| `docker.yml` | pull requests touching the image; called by `ci.yml` | builds and checks the image (PRs); publishes, scans and signs it (see "Container image") |

Every action is pinned by commit SHA (the tag is in a comment); Dependabot
proposes bumps. golangci-lint includes the gosec rules, so there is no
separate gosec step.

## Skipped pull requests

The `changes` job skips `verify`, `security` and `distributions` when every
changed file is in this list: the Markdown files in the repository root, under
`docs/` and under `.github/`, `.github/ISSUE_TEMPLATE/`,
`.github/release-please/manifest.*.json` (so a Release Please pull request)
and `.github/workflows/release.yml`. `docs/deployment/systemd.md` is not: the
release archives ship it. Pushes always run everything. Before adding a path,
check that no test, build or packaging step reads it.

## Container image

`ci.yml` calls `docker.yml` only after `verify`, `security`, `distributions`
and the release job succeed (on a release merge the first three are skipped); pushing a tag by hand publishes nothing. It pushes
`linux/amd64` and `linux/arm64` with an SBOM and build provenance, scans that
digest with Trivy (a CRITICAL or HIGH finding with a fix fails the run; unfixed
ones are neither reported nor blocking), then signs it with Cosign (keyless). A `main` push without a release gets `sha-…`; a release gets its
version and `sha-…`, and a stable one also moves `latest`.

The scan runs after the push, as in machinarchy: an image that fails it stays
in the registry, with its tags, but unsigned. Verify before use:

```bash
cosign verify ghcr.io/machinarchy/machinarchy-agent:<tag> \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --certificate-identity-regexp '^https://github\.com/machinarchy/machinarchy-agent/\.github/workflows/docker\.yml@refs/heads/(main|beta|alpha)$'
```

## Required repository secrets

Releases act as a GitHub App: Release Please opens and updates release PRs and
creates tags, and `gh` uploads the archives. GitHub signs the commits an App
makes through the API.

1. Create a GitHub App in the organization, without a webhook, with repository
   permissions Contents, Issues and Pull requests: Read and write.
2. Install it on this repository.
3. Add the Actions secrets `RELEASE_APP_CLIENT_ID` (the App's client ID) and
   `RELEASE_APP_PRIVATE_KEY` (a private key generated for the App, whole PEM
   file).

Without both secrets the release job fails. No personal access token is used.

## Release channels

The branch you merge into decides what is released:

| Branch | Channel | Version | GitHub Release | Image tags |
|---|---|---|---|---|
| `main` | stable | `v0.0.1` | latest release | `0.0.1`, `latest` |
| `beta` | beta | `v0.0.1-beta.1`, `-beta.2` … | pre-release | `0.0.1-beta.1` |
| `alpha` | alpha | `v0.0.1-alpha.1`, `-alpha.2` … | pre-release | `0.0.1-alpha.1` |

Release Please computes the next version from Conventional Commits on the
branch (`feat:` minor, `fix:` patch, `!` major; below 1.0 a breaking change
raises the minor) and adds the `-beta.N` / `-alpha.N` suffix on the
pre-release branches. Nobody types a version or a tag. The first release of
each channel is `0.0.1` (`initial-version`; the manifests start empty).

1. Merge feature PRs (squash, Conventional Commit title) into `alpha`.
2. Release Please opens "chore(alpha): release 0.0.1-alpha.1". Merging it
   creates the tag and the pre-release; the workflow adds the `linux/amd64`
   and `linux/arm64` archives, checksums and attestations, then publishes the
   image.
3. Promote with merge commits: `alpha` into `beta`, then `beta` into `main`.
4. Fixes found in a beta go to `beta` and are merged back to `alpha`.

Per channel, `.github/release-please/config.<channel>.json` and
`manifest.<channel>.json` (the last released version) are separate, so
merging one branch into the next never conflicts. `CHANGELOG.md` is written by
hand (`skip-changelog`); the notes on the GitHub Release come from the commits.

**Enforced:** the release job refuses a tag whose suffix does not match its
branch; a pre-release never gets `latest`; the CI run of a push is never
cancelled (only pull request runs are), so a release is not cut off.

**Set up once:** create `beta` and `alpha` from `main`, protect all three
(one required, up-to-date check, `ci-gate`, which needs `changes`, `verify`,
`security` and `distributions`; no force pushes; release merges rely on it). Never require a job
that runs only on a push (release, image publish, scan, sign) or only on some pull
requests (the image check is path-filtered): it would never report and block every
pull request. A job added to the pull request checks goes into `needs` of `ci-gate`. The `protocol`
module is tagged by hand as `protocol/v0.1.0` (the `v*` triggers do not match
it).

Not yet exercised: the workflows have never run on GitHub, so watch the first
release of each channel.

## Protocol tags

`protocol-tag.yml` runs on pushes to `main` that change `protocol/` (and on manual dispatch). It runs the protocol tests, then creates the next patch tag `protocol/vX.Y.Z` on that commit (the first one is `protocol/v0.1.0`; a commit that already has a tag is skipped). machinarchy builds against the newest `protocol/v*` tag, not `main` (audit F-22). Minor and major bumps are a manual tag push by the owner. Tags are created with the workflow `GITHUB_TOKEN`, so a tag-protection rule on `protocol/*` must allow it.
