# Data model

Schema: `database/migrations/0001_init.sql` (forward-only, applied by both
services at startup under an advisory lock).

## Tenant isolation

Every tenant-owned table carries `organization_id`. Foreign keys between
tenant tables are composite `(organization_id, id)`, so a row cannot reference
another organization's row even through a bug in application code. Every
query in `internal/store`, `services/knowledge-graph` and
`services/execution-orchestrator` filters on the caller's organization; there
is no lookup by id alone. Resources of other organizations are reported as
`404`, not `403`, so their existence is not disclosed. The API tests
(`TestTenantIsolationAndAnalysisFlow`) and the graph conformance suite check
this. PostgreSQL row-level security is a planned second layer.

## Entities

| Entity (spec name) | Table | Status |
|---|---|---|
| Organization | `organizations` | implemented |
| User | `users` (argon2id hashes) | implemented |
| — membership & role | `memberships` (`owner`, `admin`, `member`, `viewer`) | implemented; managed through `/members` |
| — invitations | `invitations` (SHA-256 of the token; one open invitation per address and organization) | implemented |
| — password resets | `password_resets` (SHA-256 of the token; single use; a newer link voids older ones) | implemented |
| — sessions, API tokens | `sessions`, `api_tokens` (SHA-256 of secrets only) | implemented |
| Workspace | `workspaces` | implemented |
| Repository | `repositories` | implemented |
| RepositoryVersion | `repository_versions` | implemented; one immutable analyzed state |
| Commit | `commits` | implemented (git sources, bounded history) |
| Branch | `branches` | implemented (git sources) |
| SourceFile | `source_files` | implemented |
| — parse cache | `file_analyses` | implemented; also caches the file's rule matches and function metrics (migration 0005) |
| Symbol | `symbols` view over `graph_nodes` | implemented |
| SymbolReference | `symbol_references` | implemented, including unresolved references |
| Dependency | `dependencies` | implemented (declared in manifests) |
| GraphNode | `graph_nodes` | implemented |
| GraphRelationship | `graph_relationships` | implemented, with confidence and provenance |
| AnalysisJob | `analysis_jobs` | implemented |
| ExecutionWorker | `workers` | implemented |
| AuditEvent | `audit_events` | implemented |
| AnalysisResult | `repository_versions.stats` | implemented as measured statistics per version |
| AIConversation | `ai_conversations`, `ai_messages` | implemented (migration 0002); each answer stores the evidence sent, the validated answer, model and token usage |
| AIRecommendation | — | planned; answers carry suggested follow-up questions, not stored recommendations |
| CodeTransformation | `code_changes` | implemented (migration 0003): request, validated edits, resulting files, diff, impact, model usage; never written to the repository. Fixes of findings also store the finding and the re-check result (`finding`, `finding_check`, migration 0007) |
| VerificationRun, TestResult | `verification_runs` | implemented: profile, status, per-step exit codes, clipped output and test counts for the baseline and the change |
| Finding | `findings` | implemented (migration 0005): rule, category, severity, location, message, fingerprint, new since the baseline, in test code |
| — finding reviews | `finding_reviews` | implemented: one decision per repository and fingerprint (accepted, false_positive, safe), with comment, reviewer and time |
| — quality gate | `repositories.quality_gate` | implemented: JSON conditions; NULL means the default gate |
| GitHub installation | `github_installations` | implemented (migration 0008): one organization per installation; account, suspension |
| — repository automation | `repositories` columns | GitHub link, encrypted `credential`, `analysis_schedule`, `analyze_on_push`, `pull_request_checks` |
| — analysis trigger | `repository_versions.trigger`, `baseline_version_id` | manual, push, schedule or pull request; pull requests compare with the latest analysis of the base branch |
| — webhook deliveries | `github_deliveries` | processed delivery ids, kept 7 days |
| — pull request reports | `pull_request_reports` | check run and comment posted for a pull request analysis |
| — subscription | `organizations` columns (migration 0009) | `plan` (free, team, business), Stripe customer and subscription ids, `subscription_status`, `current_period_end`, `cancel_at_period_end`; only set by verified Stripe webhooks |
| — Stripe events | `stripe_events` | processed event ids, kept 30 days |
| BuildArtifact | — | not stored: sandbox work trees are deleted after each run |

## Graph tables

`graph_nodes` has a composite primary key `(version_id, id)` where `id` is a
dense integer local to the snapshot, plus a unique stable `key`.
`graph_relationships` references nodes by `(version_id, src)` and
`(version_id, dst)`, unique per `(version_id, src, dst, kind)`, and stores
`confidence`, `rule`, `evidence_path`, `evidence_line` and `occurrences`.
Integer ids keep relationship rows small; stable keys make snapshots
comparable across versions (`Store.Diff`).

## Indexes worth knowing

- `analysis_jobs_claim_idx` — partial index used by `Claim`.
- `graph_relationships_dst_idx` — reverse traversal (callers, dependents).
- `graph_nodes_name_idx` — prefix search on lower-cased names.
- `source_files_hash_idx` — finding files by content hash.
- `findings_fingerprint_idx` — reviews and baselines by `(organization_id, repository_id, fingerprint)`.

## Audit events

Recorded: registration, login (success and failure), logout, token creation
and revocation, workspace and repository creation and deletion, analysis
requests, job cancellation, authorization denials, checkouts started, and
subscription changes applied from Stripe (actor kind `stripe`). Events are only ever
inserted. Audit write failures are logged as errors and do not undo the
action that was being audited.
