# llamavm

> A version manager for [llama.cpp](https://github.com/ggml-org/llama.cpp) on Apple Silicon. Like `nvm` or `pyenv`, but for `llama-cli`.

## Why this exists

llama.cpp ships fast — multiple releases per week — and individual builds occasionally regress performance or change behavior. There is no asdf/mise plugin and Homebrew installs only one version at a time. llamavm builds versioned releases from source into `~/.llamavm/versions/<tag>/`, switches the active version via shims on PATH, supports per-project pinning via `.llama-version`, and benchmarks installed versions against a model so you can quickly tell which build is fastest on your hardware.

## Requirements

- Apple Silicon Mac running macOS 14 (Sonoma) or later
- Xcode Command Line Tools (`xcode-select --install`)
- `cmake` (`brew install cmake`)

Run `llamavm doctor` at any time to verify your environment.

## Install

```bash
brew install gregmundy/tap/llamavm
```

Then add the shims directory to your PATH (one-time, in your shell rc):

```bash
export PATH="$HOME/.llamavm/shims:$PATH"
```

## Quickstart

```bash
# Install the latest llama.cpp release
llamavm install latest

# Confirm everything is wired correctly (8/8 ✓ when ready)
llamavm doctor

# List installed versions; the active one is marked with *
llamavm list

# Install another version and compare side-by-side
llamavm install b9009
llamavm use latest          # switches active to the newest installed tag

# Pin a specific version for the current project
cd ~/myproject
llamavm pin b9009           # writes .llama-version here
```

`llama-cli`, `llama-server`, and `llama-quantize` are now on your PATH and dispatch to the active version automatically. Per-directory pinning takes precedence over the global `current` file.

### The unified `llama` command

Newer llama.cpp releases also build a single `llama` executable with subcommands (`llama serve`, `llama cli`, `llama version`, ...). When the installed version has it, llamavm shims it like the other tools and passes your arguments through unchanged:

```bash
llama serve -m ~/models/model.gguf --port 8080
```

Older releases ship only the `llama-*` tools. If the active (or pinned) version has no `llama`, the shim exits with status 127 and says so; it never runs a `llama-*` tool in its place. The `llama-*` tools keep working in every version, so scripts that must run against both old and new releases should call those. `llamavm info` shows whether a version has `llama`.

Versions installed with an older llamavm built `llama` but didn't link it. Run `llamavm install <tag>` on that tag to link and shim it without rebuilding.

## Release channels

```bash
llamavm list-remote --channel all --limit 10
llamavm list-remote --channel stable
llamavm list-remote --channel nightly --all

llamavm install latest --channel stable
llamavm use latest --channel stable
llamavm install latest --channel nightly
llamavm use latest --channel nightly
```

`install latest` still uses GitHub’s designated stable release. Explicit `stable` takes the first non-prerelease in GitHub’s release list. Explicit `nightly` compares the 100 most recent `b<digits>` prereleases (usually one API request) and picks the most recently published, breaking ties by build number. Drafts are excluded.

`list-remote` shows both channels by default and labels each release using GitHub’s prerelease flag. `--limit` counts matching releases (default 30). `--all` removes the limit within the selected channel.

`use latest` works offline. By default it ranks `vX.Y.Z` above `b<digits>` above other names. With a channel it compares only installed semver tags for stable or numeric build tags for nightly, so `b10000` beats `b9999`. A missing match gives an error. For an exact tag, omit the channel flag, as in `llamavm install b9009`.

## Diagnostics

`llamavm info` is the one-screen view of what's running and why:

```
$ llamavm info
Tag:    b9010
Source: from /Users/greg/.llamavm/current
Build:  d05fe1d (llama.cpp git SHA)
Path:   /Users/greg/.llamavm/versions/b9010
Built:  2026-05-02 20:50 EDT
Tools:  49 llama-* tools (no unified llama)
```

In a directory with a pin file, `Source:` will show `pinned at <path>` instead, so you always know where the resolved tag came from. `Tools:` says whether the version has the unified `llama` executable; a newer release shows something like `llama (unified) + 46 llama-* tools`. The `Build:` SHA is what `llama-cli --version` reports — handy for cross-referencing bug reports against upstream commits.

For a quick scriptable check:

```bash
llamavm current             # → b9010 (just the tag)
llamavm current -v          # → b9010 (from /Users/greg/.llamavm/current)
```

## Capability manifest

`llamavm manifest [<tag>]` describes what an installed version can do: which executables it ships, whether to launch its server as `llama-server` or `llama serve-child` (the unified executable), which server options it accepts, and its version output. Without a tag it describes the active version.

```
$ llamavm manifest b13718
Tag:          b13718
Path:         /Users/greg/.llamavm/versions/b13718
Commit:       5595b90 (source tree)
Version:      1.2.0-dev (build 1, commit 5595b90)
Built with:   AppleClang 21.0.0.21000503 for Darwin arm64
Executables:  46 (unified llama: absent)
Server:       legacy: /Users/greg/.llamavm/versions/b13718/bin/llama-server (help: ok)
Server flags:
  --ple                 present
  --load-mode           present
  ...
```

The manifest is computed from the version directory every time you run the command, and nothing is cached, so it can't go stale when binaries are replaced. It works on installs made by any llamavm version. Detection runs only `--help` and `--version`, each with a time limit (`--timeout`, default 10s), stdin closed, `LLAMA_ARG_OFFLINE=1` set, and output capped. It never loads a model, uses the network or runs inference. If a probe fails, the command still prints the manifest and exits 0.

### JSON for tools (`--json`)

`llamavm manifest [<tag>] --json` prints one JSON object. llamactl and other tools should use this form rather than parsing the text output.

```json
{
  "schema_version": 1,
  "tag": "b13718",
  "version_dir": "/Users/greg/.llamavm/versions/b13718",
  "generated_at": "2026-12-26T10:00:00Z",
  "source_commit": "5595b90",
  "executables": {
    "names": ["llama-bench", "llama-cli", "llama-server"],
    "unified": "absent",
    "legacy_server": "present"
  },
  "version": {
    "probe": {"command": [".../bin/llama-server", "--version"], "status": "ok", "exit_code": 0},
    "info": {"version": "1.2.0-dev", "build": "1", "commit": "5595b90",
             "compiler": "AppleClang 21.0.0.21000503", "target": "Darwin arm64"},
    "output": "version: 1.2.0-dev (build 1, commit 5595b90)\nbuilt with AppleClang 21.0.0.21000503 for Darwin arm64"
  },
  "unified": {"probe": null, "subcommands": null, "serve": "absent", "serve_child": "absent"},
  "server": {
    "entrypoint": "legacy",
    "command": [".../bin/llama-server"],
    "probe": {"command": [".../bin/llama-server", "--help"], "status": "ok", "exit_code": 0},
    "flags": {"--ple": "present", "--load-mode": "present", "--mmproj": "present", "...": "..."},
    "options": ["--alias", "--api-key", "...", "--port", "..."]
  },
  "probes": [ {"command": ["..."], "status": "ok", "exit_code": 0} ]
}
```

| Field | Meaning |
| --- | --- |
| `schema_version` | `1`. Incremented only for incompatible changes; new fields may be added without a bump. |
| `source_commit` | `git rev-parse --short HEAD` of the preserved source tree, or `null`. |
| `executables.names` | Runnable `llama` and `llama-*` entries in `<version>/bin`, sorted. Dangling symlinks are left out. |
| `executables.unified`, `executables.legacy_server` | Whether `bin/llama` and `bin/llama-server` exist: `present` or `absent`. |
| `version.info` | Parsed from `--version` output (asked of `llama`, then `llama-server`, then `llama-cli`), or `null` when it couldn't be parsed. `version.output` keeps the raw text. |
| `unified.subcommands` | Commands listed by `llama help all` (which includes hidden ones), or `null` unless that probe is `ok`. `unified.serve` and `unified.serve_child` say whether `llama serve` and `llama serve-child` exist. |
| `server.entrypoint` | `legacy` (`llama-server`), `unified` (`llama serve-child`) or `none` (neither is installed). |
| `server.command` | The argv to launch the server with; append your own flags. Empty when `entrypoint` is `none`. |
| `server.flags` | Each tracked flag: `--ple`, `--shard`, `--ctx-size-draft`, `--flash-attn`, `--api-key-file`, `--moe-cache-fit`, `--load-mode`, `--lazy-mode`, `--mmproj`, `--models-dir`, `--models-preset`, `--models-max`, `--jinja`, `--embedding`, `--rerank`, `--sleep-idle-seconds`. |
| `server.options` | Every long option in the server's `--help`. |
| `probes` | Every command run, in order, including fallbacks that weren't chosen. |

Every probe has a `status`:

- `ok`: exited 0 and the output was understood.
- `unrecognized`: exited 0, but the output wasn't in a recognized format.
- `failed`: couldn't start, or exited non-zero or abnormally. `error` holds the first stderr line, such as a dyld "Library not loaded" message.
- `timeout`: killed after `--timeout`.

`exit_code` is `null` when the process didn't exit normally.

Capabilities are tri-state:

- `present`: the option appears on an option line of the help output.
- `absent`: the help probe is `ok` and the option isn't listed, or no server executable is installed.
- `unknown`: the help probe failed, timed out or was unrecognized. Treat this as "not known", not as "unsupported".

`server.options` is complete only when `server.probe.status` is `ok`. Apply the same rule to any flag that isn't tracked: if it's listed, it's present; if it's missing and the probe is `ok`, it's absent; otherwise it's unknown.

The server entrypoint is chosen in the same order llamactl uses. If `bin/llama-server` exists, llamavm probes `llama-server --help`. If that probe isn't `ok`, `bin/llama` exists and `llama help all` doesn't rule out `serve-child`, it probes `llama serve-child --help`. The first `ok` probe wins. If none is `ok`, the first candidate is reported along with its failed probe, and its flags are `unknown`.

`llama serve` is never reported as the server entrypoint. Since b13446 it hands the model to llama.cpp's shared background router (`llama service`), which keeps running after the process that started it exits, so a supervisor such as launchd can't stop it. `llama serve-child` arrived in the same change and runs a standalone server like `llama-server`; it is an upstream internal subcommand, which is why `llama-server` comes first. Builds before b13446, including stable v1.2.0, have no `serve-child`, but they always ship `llama-server`.

## Benchmarking

Compare every installed version against a model:

```
$ llamavm bench all --model ~/models/gemma-4-E4B-it-Q4_K_M.gguf
Version   Tokens/sec   Total Time   Status
b9009     38.0 t/s     5.0s         +5.6% vs current
b9010     36.0 t/s     5.1s         current
b8500     35.9 t/s     5.2s         ≈ current

Best: b9009 (38.0 t/s)
```

Differences below 0.5% are reported as `≈ current` rather than a small signed delta — single-run benchmarks can't distinguish that signal from run-to-run jitter. If the best version is also within noise of the current one, the `Best:` line reads `current (within noise)` instead of crowning a non-winner.

Single-version run:

```bash
llamavm bench b9010 --model ~/models/gemma-4-E4B-it-Q4_K_M.gguf
```

Internally this drives `llama-bench` with `-p 256 -n 128 -ngl 99 -r 1` against your model and records the token-generation throughput (`tg<N>` row). Results are cached by `(version, model-fingerprint)` under `~/.llamavm/benchmarks/`; pass `--no-cache` to force a re-run.

## Commands

| Command | What it does |
| --- | --- |
| `llamavm install <tag>` | Build the given llama.cpp release tag and install it |
| `llamavm install latest` | Install GitHub’s designated stable release |
| `llamavm uninstall <tag>` | Remove a previously installed version |
| `llamavm list` | Show installed versions; active one marked with `*` |
| `llamavm list-remote` | Show the most recent llama.cpp releases on GitHub |
| `llamavm use <tag>` | Set the global active version (`<tag>` may be `latest`) |
| `llamavm current [-v]` | Print the active version (respects `.llama-version`); `-v` shows resolution source |
| `llamavm pin <tag>` | Write `.llama-version` in the current directory |
| `llamavm info [<tag>]` | Show tag, source, git SHA, install path, and install time |
| `llamavm manifest [<tag>] [--json]` | Report executables, server entrypoint and server flags (present, absent or unknown) |
| `llamavm bench <tag> --model <path>` | Benchmark a single version |
| `llamavm bench all --model <path>` | Benchmark every installed version |
| `llamavm doctor` | Diagnose installation and PATH configuration |

Run any subcommand with `--help` for full options.

## How it works

`llamavm install <tag>` clones llama.cpp at the given tag into a staging directory, runs the standard cmake build with Metal enabled, and atomically renames the result into `~/.llamavm/versions/<tag>/`. Failed builds leave no trace in `llamavm list`. The first install becomes the active version, and so does any install made while `~/.llamavm/current` names a version that isn't installed; otherwise the active version is left alone.

After the build completes, llamavm scans `<version>/source/build/bin/` for executable files named `llama` or matching `llama-*` and drops a small Go shim binary into `~/.llamavm/shims/` for each one — typically ~50 tools per current llama.cpp release (`llama-cli`, `llama-server`, `llama-bench`, `llama-embedding`, `llama-tokenize`, `llama-perplexity`, `llama-mtmd-cli`, ...). Future llama.cpp releases that ship new tools get shimmed automatically with no llamavm change. When invoked, each shim walks up from the current directory looking for `.llama-version`, then falls back to `~/.llamavm/current`, then `exec`s the corresponding binary inside the resolved version's directory. Shim overhead is under 50ms.

`llamavm install` and `llamavm uninstall` both garbage-collect shims that no installed version provides (tools dropped upstream). A shim still backed by any installed version is kept, so `llamavm use <older tag>` keeps working. `install` also replaces existing shims that differ from the current `llamavm-shim` binary, so shim fixes from a llamavm upgrade arrive the next time you run `install`. `llamavm doctor` fails on orphan shims and names them; a shim that only a non-active version provides is reported as a note.

Installing a tag that is already installed doesn't rebuild it, but it does repair the setup around it: a `llama` executable that was built but not linked is linked, missing or outdated shims for that version are rewritten, orphan shims are pruned, and the tag becomes active if `~/.llamavm/current` names a version that isn't installed. `llamavm install <installed tag>` is the fix for most `llamavm doctor` shim failures.

## Uninstall

```bash
brew uninstall llamavm
rm -rf ~/.llamavm
```

## License

MIT
