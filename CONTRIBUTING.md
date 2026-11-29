# Contributing to LGTMe

## Branches

| Branch      | Role                                                                   |
| ----------- | ---------------------------------------------------------------------- |
| `develop`   | Default branch. Every PR targets it; every push publishes `vX.Y.Z-rc.N` |
| `main`      | Stable. Only release PRs from `develop` merge here; every push publishes `vX.Y.Z` |
| `<topic>`   | Your work, branched from `develop` (e.g. `feat/yanking`, `fix/empty-body`) |

## Pull requests

**Feature PRs into `develop` are squash-merged, and the PR title becomes the
commit message.** The commit message decides the next version, so the PR title
must be a [Conventional Commit](https://www.conventionalcommits.org/). The
`PR title` workflow checks it on every PR:

```
<type>[(scope)][!]: <description>
```

- **type:** one of the types below.
- **scope:** optional; lowercase letters, digits and `. _ / -`, e.g. `feat(update): …`.
- **`!`:** marks a breaking change. A `BREAKING CHANGE:` footer in the commit
  body does the same.

The individual commits on your branch don't affect the version, because the
squash replaces them, but the `commit-msg` hook asks for the same format
anyway.

### Commit types and version bumps

The version is worked out by `scripts/next-version.sh` from the commit subjects
since the last stable tag (`-rc` tags are ignored):

| Type                                          | Use for                                   | Bump |
| --------------------------------------------- | ----------------------------------------- | ---- |
| `feat`                                        | New user-visible functionality            | minor |
| `fix`                                         | Bug fixes                                  | patch |
| `perf`                                        | Performance improvements                   | patch |
| `refactor`                                    | Code changes that don't change behaviour   | patch |
| `docs`                                        | Documentation only                         | patch |
| `test`                                        | Tests only                                 | patch |
| `build`                                       | Build system, GoReleaser, Makefile         | patch |
| `ci`                                          | Workflows and CI config                    | patch |
| `chore`                                       | Maintenance, dependency bumps              | patch |
| `revert`                                      | Reverting an earlier change                | patch |
| any type with `!`, or a `BREAKING CHANGE:` footer | Breaking changes                       | major (minor while on `0.x`) |

The highest bump among all commits since the last stable release wins.
Check what's next with `scripts/next-version.sh stable` (or `rc`).

## Releases

1. Every push to `develop` publishes a release candidate `vX.Y.Z-rc.N`
   (pre-release) and runs the `Release PR` workflow.
2. The `Release PR` workflow keeps a single open PR from `develop` to `main`
   titled `release: vX.Y.Z`. Its body is the changelog since the last stable
   release, grouped into Features, Fixes and Other, with short SHAs. It is
   refreshed on every push to `develop` (manual edits are overwritten); run it
   by hand from the Actions tab with "Run workflow". If `develop` has no
   commits beyond `main`, it does nothing.
3. To ship, **merge the release PR with a merge commit** (not squash). `main`
   then contains exactly the commits of `develop`, so the version worked out on
   `main` matches the PR title, and later release candidates on `develop` count
   only new commits. The push to `main` runs the full test suite, publishes
   `vX.Y.Z`, and then runs the upgrade test (below).

Every release also carries `install.sh`, the one-line installer from
`scripts/install.sh`, which is listed in the signed `checksums.txt`. The
installer embeds the release public key. If you rotate the signing key,
update both `internal/update/pubkey.go` and `scripts/install.sh`
(`TestInstallScriptPublicKey` fails until they match). The installer's tests
in `internal/release/install_test.go` run it against a fake GitHub. Lint it
with `shellcheck -s sh scripts/install.sh`.

The release PR is opened with the workflow's `GITHUB_TOKEN`, and GitHub
doesn't start other workflows for events caused by that token. So CI and the
PR-title check don't run on the release PR. That's fine: everything in it was
already tested on `develop`, and the release workflow on `main` runs the full
test suite again before it publishes anything. (For the workflow to open PRs
at all, the repository setting *Settings → Actions → General → Allow GitHub
Actions to create and approve pull requests* must be on.)

### Upgrade test

After each release, `release.yml` downloads the previous release of the same
channel (the previous stable release for `main`; the newest older release of
any kind for `develop`), runs `lgtme update --channel <stable|rc> --yes` on
Linux and macOS, checks that the binary now reports the new tag, and then
checks `lgtme update --rollback`. With no earlier release it skips. Yanked
releases are never used as the starting point.

## Yanking a release

If a release is broken, yank it so `lgtme update`, `lgtme update --check` and
the background update notice stop offering it:

```sh
scripts/yank.sh v0.3.0 "corrupts the cache on upgrade"
```

`scripts/unyank.sh v0.3.0` undoes it.

`yank.sh` prepends a visible `⚠ Yanked: <reason>` line and the marker
`<!-- lgtme:yanked -->` to the release notes (with `gh release edit`). The
release, tag and assets stay, so existing links keep working. The updater skips
any release whose notes contain the marker, so users get the newest release
that isn't yanked. A user already on the yanked version isn't downgraded:
ship a fixed release (a `fix:` PR, then the release PR) so they can move on.
The background notice caches its answer for up to 24 hours, so it may mention
a just-yanked release until then; `lgtme update` itself always checks live.
Both scripts use `gh` in the current checkout's repository (set
`GH_REPO=owner/repo` to change that).

## Local development

| Command | What it does |
| --- | --- |
| `make` | Lists the targets |
| `make check` | gofmt check, go mod tidy check, go vet, tests (what CI's quick checks do) |
| `make lint` | go vet + staticcheck, gosec, govulncheck (same pinned versions as CI) |
| `make race` | Tests with the race detector (needs cgo) |
| `make live` | Live tests against real services (needs gh and agent logins) |
| `make snapshot` | Local GoReleaser build in `dist/`, signed with a throwaway key |
| `make hooks` | Installs the git hooks |

### Git hooks

`make hooks` points git at `scripts/hooks/` (`git config core.hooksPath
scripts/hooks`):

- **pre-commit:** fails if a staged `.go` file isn't gofmt-formatted (the
  staged content is checked, not your working copy), then runs `gitleaks
  protect --staged` if [gitleaks](https://github.com/gitleaks/gitleaks) is
  installed, and prints a notice if not.
- **commit-msg:** the subject must be a Conventional Commit, as above. `Merge …`,
  `Revert …`, `fixup! …`, `squash! …` and `amend! …` are also allowed.

Skip them once with `git commit --no-verify`; remove them with
`git config --unset core.hooksPath`. The hooks and scripts work with macOS's
bash 3.2 and BSD tools.

### What CI checks

On every PR (and before every release): tests with the race detector and
coverage on Linux and macOS (total coverage in the job summary, profile as an
artifact); `gofmt -l`, `go mod tidy -diff` and `go generate ./...` with no
resulting diff; govulncheck, staticcheck, gosec, gitleaks and zizmor; and the
PR title. Nightly, the `Fuzz` workflow runs each native Go fuzz test for two
minutes and uploads any failing input. To keep a failing input as a regression
test, commit the file from `testdata/fuzz/<FuzzTarget>/` in that package.

## License and sign-off

LGTMe is licensed under [Apache-2.0](LICENSE). By contributing you agree your
contribution is licensed under the same terms, and you certify the
[Developer Certificate of Origin](https://developercertificate.org/) by signing off
each commit (`git commit -s`, which adds a `Signed-off-by:` line).
