# Releasing chunk

Releases are cut from a tag by `.github/workflows/release.yml`, which runs
GoReleaser once per tag. One tag produces:

- cross-compiled binaries for Linux and macOS (amd64, arm64) in the GitHub
  release, plus `checksums.txt`;
- an updated `Formula/chunk.rb` in the `hangarbay/homebrew.repo` tap;
- a `chunk` RPM attached to the release, which the shared HangarBay RPM
  repository picks up when the workflow triggers its rebuild.

## One-time setup

The workflow needs two repository secrets on `hangarbay/chunk`. Both are
already used by the other HangarBay release pipelines, so copy them from an
existing project if they are not set here yet.

1. `HOMEBREW_TAP_GITHUB_TOKEN` — a fine-grained personal access token with
   **Contents: Read and write** on `hangarbay/homebrew.repo`. GoReleaser uses
   it to commit `Formula/chunk.rb`.
2. `RPM_REPO_GITHUB_TOKEN` — a token with **Actions: Read and write** on
   `hangarbay/rpm.repo`. The last workflow step dispatches
   `publish-rpms.yml` there, which scans public HangarBay releases for
   `.rpm` assets and republishes the yum repository.

```bash
gh secret set HOMEBREW_TAP_GITHUB_TOKEN --repo hangarbay/chunk
gh secret set RPM_REPO_GITHUB_TOKEN --repo hangarbay/chunk
```

`GITHUB_TOKEN` is provided by Actions automatically and needs no setup.

## Cutting a release

```bash
make publish
```

`make publish` refuses a dirty working tree, tests, vets, and validates the
`ascii/` specs, then bumps the latest `v*` tag to the next minor version
(`v0.1.0` becomes `v0.2.0`) and pushes it. Cutting the tag by hand is
equivalent when the next version is already decided:

```bash
git tag v0.2.0
git push origin v0.2.0
```

The tag pipeline tests, vets, validates the `ascii/` specs, builds, publishes
the release, updates the tap, and triggers the RPM rebuild. A local dry run
that publishes nothing:

```bash
make snapshot            # goreleaser release --snapshot --clean
```

## Homebrew

The tap repository is named `hangarbay/homebrew.repo`; because that does not
use the conventional `homebrew-` prefix, the tap name spells the repository
out in full:

```bash
brew tap hangarbay/homebrew.repo https://github.com/hangarbay/homebrew.repo.git
brew install hangarbay/homebrew.repo/chunk
brew upgrade hangarbay/homebrew.repo/chunk
```

The formula pins versioned URLs and checksums, so `brew upgrade` picks up each
new tag automatically. `ascii` and `hunk-mcp` install from the same tap.

## Yum / DNF

`hangarbay/rpm.repo` rebuilds a flat repository from every public HangarBay
release and serves it from GitHub Pages:

```ini
[hangarbay]
name=HangarBay
baseurl=https://hangarbay.github.io/rpm.repo/
enabled=1
gpgcheck=0
```

Save as `/etc/yum.repos.d/hangarbay.repo`, then:

```bash
sudo dnf install chunk
sudo dnf upgrade chunk
```

`gpgcheck=0` is a deliberate starting point: packages and repodata are not
signed yet. To enable signing later, sign the RPMs in GoReleaser, teach
`publish-rpms.yml` to sign repodata, and publish the public key on the
`rpm.repo` Pages site.

## Go module

The module path is `github.com/hangarbay/chunk`, so `go install
github.com/hangarbay/chunk/cmd/chunk@latest` resolves through the Go proxy on
each tag. No extra publishing step is needed for that path.

## Adding more tools

Every HangarBay project follows the same shape: a GoReleaser config that
builds the binary, `brews` for a formula in the shared tap, and `nfpms` for
the RPM. The RPM repository is centralized, so a project only attaches the
package to its release and dispatches the rebuild.
