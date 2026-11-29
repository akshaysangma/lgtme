<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/brand/lockup-dark.svg">
    <img alt="LGTMe" src="assets/brand/lockup-light.svg" height="48">
  </picture>
</h1>

LGTMe reviews GitHub pull requests on your machine with the AI coding agent you
already use: Claude Code today, with OpenCode and other ACP agents coming next.
LGTMe runs locally, uses your existing agent and GitHub logins, and ships as a
single static binary.

## See it in action

Select the lines you're reading, ask your own agent about them, and turn what
it finds into review comments. Nothing is posted until you submit.

![Ask about selected lines, read the answer, add the finding to your drafts, submit the review](docs/demo/review.gif)

When the agent wants to run something, such as the PR's tests, it asks first and
shows exactly what will run:

![The agent asks to run the PR's tests; the full command is shown; allow once](docs/demo/permission.gif)

These are real recordings of LGTMe with Claude Code and GitHub (sped up). More
screenshots are in [`docs/demo/`](docs/demo/).

## Install

macOS and Linux, amd64 and arm64:

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
```

Release candidates, or one exact version:

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh -s -- --channel rc
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh -s -- --version v0.2.0
```

- **Where it goes:** `~/.local/bin/lgtme`. Choose another directory with
  `--dir <path>` (or `LGTME_INSTALL_DIR`). The installer creates the directory
  if needed, never uses `sudo`, and prints the line to add to your shell
  config if the directory isn't on your `PATH`. `--help` lists every option.
- **Verification:** the installer checks the archive's SHA-256 against the
  release's `checksums.txt`, and the `checksums.txt` ed25519 signature against
  the LGTMe key embedded in the script. Signature checks need OpenSSL 3. If
  your `openssl` can't check ed25519 signatures (macOS ships LibreSSL), the
  installer says so and relies on the checksum alone. After that, `lgtme
  update` always checks signatures. If any check fails, nothing is installed.
- **Updates:** run `lgtme update` (see [Updating](#updating)).
- **Uninstall:** `rm ~/.local/bin/lgtme`, and `rm -rf ~/.lgtme` to delete
  LGTMe's data too.

**While the repository is private,** anonymous downloads get a 404, so you
need GitHub access: run `gh auth login` first (or set `GH_TOKEN`). The
installer uses `GH_TOKEN`/`GITHUB_TOKEN` or `gh auth token`, and never prints
the token. To fetch the script itself, use `gh`:

```sh
gh release download --repo akshaysangma/lgtme --pattern install.sh --output - | sh
# Until the first stable release exists, take the script from develop:
gh api -H 'Accept: application/vnd.github.raw' 'repos/akshaysangma/lgtme/contents/scripts/install.sh?ref=develop' | sh -s -- --channel rc
```

**Manually from a release:** download
`lgtme_<version>_<os>_<arch>.tar.gz` from
[Releases](https://github.com/akshaysangma/lgtme/releases), then:

```sh
tar -xzf lgtme_*_*.tar.gz lgtme
mv lgtme ~/.local/bin/           # or anywhere on your PATH
xattr -d com.apple.quarantine ~/.local/bin/lgtme   # macOS, first manual download only
lgtme doctor
```

The binaries aren't notarized, so Gatekeeper blocks a file the browser
downloaded until you remove the quarantine attribute. `lgtme update` doesn't
set that attribute, so you only need this the first time.

**With Go:**

```sh
go install github.com/akshaysangma/lgtme/cmd/lgtme@latest
```

## Commands

| Command        | What it does                                              |
| -------------- | --------------------------------------------------------- |
| `lgtme doctor` | Checks git and a GitHub token (`GH_TOKEN`/`GITHUB_TOKEN` or `gh auth login`) |
| `lgtme version`| Prints version, commit, build date and platform           |
| `lgtme update` | Updates the binary in place                               |

## Updating

```sh
lgtme update                  # ask, then install the latest release on your channel
lgtme update --check          # only report
lgtme update --channel rc     # opt in to release candidates
lgtme update --yes            # no prompt (needed when not on a terminal)
lgtme update --rollback       # put the previous binary back
```

- **Channels:** `stable` gets releases from `main`. `rc` gets release
  candidates from `develop`, and stable releases too when they are newer. An rc
  build stays on `rc` by default.
- **Verification:** every release has a `checksums.txt` signed with the
  project's ed25519 key, and the public key is compiled into `lgtme`. An update
  checks the signature first, then the archive's SHA-256, then runs the new
  binary's `version` command, and only then swaps it in atomically. If any step
  fails, nothing changes.
- **Rollback:** the replaced binary is kept as `<path>.old`. `--rollback` swaps
  the two.
- **Homebrew:** if Homebrew installed lgtme, use `brew upgrade lgtme` instead.
- **Update notice:** after a command, lgtme checks for a new release at most
  once a day and prints a one-line notice. The check gives up after about 3
  seconds and never shows errors. Set `LGTME_NO_UPDATE_CHECK=1` to turn it off.

## Branches and releases

| Branch    | On every push                         | Result                                 |
| --------- | ------------------------------------- | -------------------------------------- |
| PR (any)  | tests (Linux + macOS)                 | nothing published                      |
| `develop` | tests, then release                   | tag `vX.Y.Z-rc.N` + GitHub pre-release |
| `main`    | tests, then release                   | tag `vX.Y.Z` + GitHub release (latest) |

Work is squash-merged into `develop`, with the PR title (a Conventional
Commit) as the commit message. A bot keeps a `release: vX.Y.Z` PR from
`develop` to `main` up to date; to ship, merge it with a merge commit. After
each release, an upgrade test updates the previous release to the new one on
Linux and macOS. Broken releases can be yanked so `lgtme update` skips them.
See [CONTRIBUTING.md](CONTRIBUTING.md) for the details. A push to a
commit that is already tagged is skipped: on `main`, when a stable tag points
at it; on `develop`, when any `v*` tag does. Releases are built with
GoReleaser for darwin/linux × amd64/arm64 (`CGO_ENABLED=0`).

## Conventional Commits

The version is worked out from commit subjects since the last stable tag
(`-rc` tags are ignored):

| Commit                                           | Bump                                |
| ------------------------------------------------ | ----------------------------------- |
| `type!: …` or a `BREAKING CHANGE:` footer        | major (minor while still on `0.x`)  |
| `feat: …` / `feat(scope): …`                     | minor                               |
| anything else (`fix:`, `chore:`, `docs:`, …)     | patch                               |

The first release starts from `0.0.0`, so a first `chore:` gives `v0.0.1` and a
first `feat:` gives `v0.1.0`. On `develop`, the rc number is one more than the
highest existing `vX.Y.Z-rc.N` for that version. Check what's next with
`scripts/next-version.sh [stable|rc]`.

## Security

Every PR and every release build runs a `security` CI job alongside the tests:

| Check | What it catches |
| --- | --- |
| `govulncheck` | Known vulnerabilities in reachable Go code and the standard library |
| `staticcheck` | Bugs and suspicious code |
| `gosec` | Insecure patterns; fails on medium severity and up. Each `#nosec` carries a justification |
| `gitleaks` | Secrets in the full git history (pinned release binary, checksum-verified) |
| `zizmor` | Insecure GitHub Actions workflows and Dependabot config |
| Go fuzzing (nightly) | Panics and broken invariants in version parsing, PR references and agent stream decoding |

All tool versions are pinned. Third-party actions are pinned to full commit
SHAs, and checkouts don't keep credentials, except in the release job, which
pushes the tag. Workflow token permissions are read-only, except for
`contents: write` in the release job and `pull-requests: write` in the job
that maintains the release PR. Dependabot opens weekly grouped update
PRs against `develop`. Each release ships an SPDX SBOM per archive
(`*.sbom.json`), listed in the signed `checksums.txt`.

When the repository becomes public, also turn on GitHub secret scanning with
push protection, CodeQL code scanning, Dependabot alerts, and branch
protection (or rulesets) for `main` and `develop` that require the CI checks.
Consider moving `LGTME_SIGNING_KEY` into a protected `release` environment at
the same time.

## Development

```sh
make check                    # gofmt, go mod tidy, go vet, tests
make lint                     # staticcheck, gosec, govulncheck (CI's pinned versions)
make hooks                    # gofmt + gitleaks pre-commit, Conventional Commit messages
make live                     # tests tagged `live` hit real services and are opt-in
goreleaser check
```

Run `make` for all targets, and see [CONTRIBUTING.md](CONTRIBUTING.md) for the
branch model, commit types and the release flow.

## License

LGTMe is open source under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE).
Contributions are accepted under the same licence, with a [DCO](https://developercertificate.org/) sign-off (`git commit -s`).
