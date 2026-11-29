# Installing and updating LGTMe

The one-line install in the [README](../README.md) is all most people need:

```sh
curl -fsSL https://github.com/akshaysangma/lgtme/releases/latest/download/install.sh | sh
```

LGTMe runs on Linux and macOS, on amd64 and arm64 (the releases ship a binary
for each of the four).

## Install options

The installer puts `lgtme` in `~/.local/bin`, never uses `sudo`, and tells you the
line to add if that folder isn't on your `PATH`. It takes a few options, the same
whichever way you fetch it (`curl … | sh -s -- <options>`):

| Option | Installs |
| --- | --- |
| `--channel rc` | release candidates |
| `--version v0.1.0-rc.7` | one exact version |
| `--dir ~/bin` | somewhere else |

Run in a terminal, it then asks which of your installed agents LGTMe uses and
its permission mode (see [docs/agents.md](agents.md)). From a script it asks
nothing; these options answer instead:

| Option | Sets |
| --- | --- |
| `--agent claude` | the agent: `claude`, `opencode` or `codex` |
| `--mode auto` | its permission mode, or `settings` for the CLI's own (needs `--agent`) |
| `--yes` | don't ask |

Or with Go: `go install github.com/akshaysangma/lgtme/cmd/lgtme@latest`.

The installer checks the download against the release's checksums, and verifies
the checksums' signature when OpenSSL 3 is available. Without it (macOS ships
LibreSSL; some systems have no `openssl` at all) it warns and relies on the
checksum alone. `lgtme update` always verifies signatures. If any check fails,
nothing is installed.

**By hand:** download `lgtme_<version>_<os>_<arch>.tar.gz` from
[Releases](https://github.com/akshaysangma/lgtme/releases), then:

```sh
tar -xzf lgtme_*_*.tar.gz lgtme
mv lgtme ~/.local/bin/
```

On macOS, the first time, also run
`xattr -d com.apple.quarantine ~/.local/bin/lgtme`: the binaries aren't
notarized yet, so macOS blocks a file your browser downloaded until you remove
the quarantine flag. Updates don't need this.

## Updating

| Command | What it does |
| --- | --- |
| `lgtme update` | Asks, then installs the latest release on your channel |
| `lgtme update --check` | Just tells you |
| `lgtme update --channel rc` | Follows release candidates |
| `lgtme update --rollback` | Puts the previous version back |

Every release is signed. An update checks the signature, then the checksum, then
runs the new binary once, and only then swaps it in, so a failed update changes
nothing. The previous binary is kept for `--rollback`. Once a day, after a
command, LGTMe mentions a newer release if there is one; `LGTME_NO_UPDATE_CHECK=1`
turns that off.

## Uninstall

`rm ~/.local/bin/lgtme ~/.local/bin/lgtme.old`. To remove your data too:
`rm -rf ~/.lgtme` and the update-check cache (`~/.cache/lgtme` on Linux,
`~/Library/Caches/lgtme` on macOS).
