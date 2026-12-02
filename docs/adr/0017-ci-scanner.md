# 0017 — A command-line scanner for CI with SARIF output

Status: accepted

## Context

USIE's checks run on a server after a repository is added. Teams want the
same checks in their CI pipelines without running a server, and they want
results where they already look: the pull request and GitHub's code
scanning view. The evaluation (RQ1, RQ2) also needs a way to run USIE on a
directory and get its findings as a file.

## Decision

- **`usie`, a Go command-line program**, reuses the services' code: file
  classification and limits from ingestion, the engine client, the secret and
  duplication rules, the OSV dependency check and the rule catalog. It needs
  the `usie-engine` binary next to it or on `PATH`.
- **`usie scan [path]`** analyses a directory locally: no server, no
  database, no account. The repository's code is parsed, never executed.
  Output is text for people, JSON, or **SARIF 2.1.0** (rules with their CWE
  tags, results with stable fingerprints) for GitHub code scanning and other
  tools.
- **Exit codes**: 0 when no bug or vulnerability is at or above the
  `--fail-on` severity (default `critical`), 1 when there is one, 2 for usage
  errors and 3 when the scan itself fails. Hotspots and code smells never
  fail a build: they are code to review, not defects.
- **The dependency check is on by default** and sends package names and
  versions to OSV, as the server does; `--offline` turns it off.
- **`usie analyze`** (server mode) uploads the directory to an existing USIE
  repository with an API token, waits for the analysis and exits with the
  repository's quality gate, so teams that run a server keep history, new
  code tracking and reviews.
- **A GitHub Action** runs the scanner image and uploads the SARIF file.

## Consequences

- The CI result and the server result come from the same rules and engine.
  Cross-version features (new code, reviews, the gate) need the server.
- The scanner image contains the engine and the CLI only, no services.
