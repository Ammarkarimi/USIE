# Scanning in CI

`usie scan` runs USIE's rules on a directory without a server: the
syntax-tree rules, Python's data-flow rules, secrets, duplicated code and the
dependency check ([ADR 0017](../adr/0017-ci-scanner.md)). It reads the code
and never runs it.

## GitHub Actions

```yaml
name: USIE
on: [push, pull_request]

permissions:
  contents: read
  security-events: write   # for the SARIF upload

jobs:
  usie:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: ammarkarimi/usie@v1
        with:
          fail-on: critical    # blocker, critical, major, minor, info or none
      - uses: github/codeql-action/upload-sarif@v3
        if: always()           # upload the report even when the scan fails the job
        with:
          sarif_file: usie.sarif
          category: usie
```

The action writes `usie.sarif`, prints a summary, and adds annotations on
the lines of bugs, vulnerabilities and security hotspots. The job fails when
a bug or vulnerability is at or above `fail-on`. Hotspots and code smells
never fail it: they are code to review.

| Input | Default | Meaning |
|---|---|---|
| `path` | `.` | Directory to scan, relative to the repository root |
| `fail-on` | `critical` | Severity that fails the job, or `none` |
| `sarif` | `usie.sarif` | Where to write the SARIF report |
| `offline` | `false` | `true` skips the dependency check, which sends package names and versions (never code) to the OSV database |

Uploading SARIF to code scanning needs GitHub Advanced Security on private
repositories; without it, keep the report as a build artifact instead.

The action runs the image `ghcr.io/ammarkarimi/usie/scanner`, which
`.github/workflows/scanner-image.yml` publishes when a `v*` tag is pushed
(or when the workflow is started by hand). Until the first image is
published, the action cannot run; use the CLI as below.

## Any CI system

With Docker:

```sh
docker run --rm -v "$PWD:/src" -w /src ghcr.io/ammarkarimi/usie/scanner \
  scan . --format sarif --output usie.sarif
```

From source (Rust and Go): `make build`, then `bin/usie scan .`. The
`usie` binary looks for `usie-engine` next to itself, then on `PATH`;
`--engine` or `USIE_ENGINE_BIN` override that.

## Flags and exit codes

| Flag | Meaning |
|---|---|
| `--format text\|json\|sarif` | Report format (default `text`) |
| `--output FILE` | Write the report to a file; the summary still goes to standard error |
| `--fail-on SEVERITY` | Exit with 1 when a bug or vulnerability has this severity or worse (default `critical`; `none` never fails) |
| `--annotations` | Also print GitHub Actions annotations |
| `--offline` | Skip the dependency check |
| `--no-dataflow` | Syntactic rules only, without Python data-flow analysis |
| `--max-file-bytes N`, `--parse-timeout D` | Per-file limits (defaults 2 MiB and 10 s) |

| Exit code | Meaning |
|---|---|
| 0 | No bug or vulnerability at or above `--fail-on` |
| 1 | At least one |
| 2 | Usage error |
| 3 | The scan could not run (for example, the engine is missing) |

`usie rules` prints the rule catalog with each rule's category, severity
and CWE numbers (`--format json` for scripts).

## With a USIE server

`usie scan` compares nothing: every finding is reported. A server keeps
history, marks findings new since the previous version, applies reviews
(accepted, false positive) and evaluates the quality gate on new code.
`usie analyze` uses it from any CI system:

```sh
export USIE_TOKEN=...   # an API token with the member role (Settings → API tokens)
usie analyze --server https://usie.example.com --repository REPOSITORY_ID --sarif usie.sarif .
```

It uploads the directory (without `.git` and dependency caches) to a
repository whose source is "ZIP archive upload", waits for the analysis,
prints the gate's conditions and exits with 0 when the gate passes, 1 when
it fails, 2 for usage errors and 3 when the analysis could not run.
`--sarif` also writes the open findings (reviewed ones excluded) as SARIF.
`USIE_SERVER` and `USIE_REPOSITORY` can replace the flags.

On GitHub, the server's GitHub App does this without CI changes: it
analyses every push and reports on pull requests.
