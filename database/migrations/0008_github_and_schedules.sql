-- Private repositories through a GitHub App or an access token, analysis on
-- push and on a schedule, and pull request reports.

-- A GitHub App installation belongs to exactly one organization. It is
-- linked only after GitHub confirms, through OAuth, that the person linking
-- it can access the installation.
CREATE TABLE github_installations (
    id               bigint PRIMARY KEY,
    organization_id  uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    account_login    text NOT NULL,
    account_type     text NOT NULL,
    linked_by        uuid REFERENCES users(id) ON DELETE SET NULL,
    linked_at        timestamptz NOT NULL DEFAULT now(),
    suspended_at     timestamptz,
    UNIQUE (organization_id, id)
);

ALTER TABLE repositories DROP CONSTRAINT repositories_source_kind_check;
ALTER TABLE repositories ADD CONSTRAINT repositories_source_kind_check
    CHECK (source_kind IN ('git', 'local', 'upload', 'github'));

ALTER TABLE repositories
    ADD COLUMN github_installation_id bigint,
    ADD COLUMN github_repository_id   bigint,
    -- Encrypted {"username", "token"} for a private git repository on any
    -- host (secretbox, bound to the repository id). Never returned.
    ADD COLUMN credential             text,
    ADD COLUMN analysis_schedule      text NOT NULL DEFAULT 'none'
        CHECK (analysis_schedule IN ('none', 'daily', 'weekly')),
    ADD COLUMN next_scheduled_at      timestamptz,
    ADD COLUMN analyze_on_push        boolean NOT NULL DEFAULT true,
    ADD COLUMN pull_request_checks    boolean NOT NULL DEFAULT true,
    ADD CONSTRAINT repositories_github_installation_fkey FOREIGN KEY (organization_id, github_installation_id)
        REFERENCES github_installations (organization_id, id) ON DELETE SET NULL (github_installation_id);
CREATE INDEX repositories_github_idx ON repositories (github_repository_id) WHERE github_repository_id IS NOT NULL;
CREATE INDEX repositories_schedule_idx ON repositories (next_scheduled_at) WHERE analysis_schedule <> 'none';

-- What started an analysis, and for pull requests the version new findings
-- are compared with (the latest analysis of the base branch).
ALTER TABLE repository_versions
    ADD COLUMN trigger             jsonb NOT NULL DEFAULT '{"kind": "manual"}',
    ADD COLUMN baseline_version_id uuid REFERENCES repository_versions(id) ON DELETE SET NULL;

-- Webhook deliveries already processed (GitHub may redeliver).
CREATE TABLE github_deliveries (
    id           text PRIMARY KEY,
    event        text NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now()
);

-- The check run and comment of a pull request analysis.
CREATE TABLE pull_request_reports (
    version_id       uuid PRIMARY KEY,
    organization_id  uuid NOT NULL,
    repository_id    uuid NOT NULL,
    installation_id  bigint NOT NULL,
    repo_full_name   text NOT NULL,
    pr_number        integer NOT NULL,
    head_sha         text NOT NULL,
    check_run_id     bigint,
    comment_id       bigint,
    status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'posted', 'failed')),
    error            text NOT NULL DEFAULT '',
    updated_at       timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (organization_id, version_id) REFERENCES repository_versions (organization_id, id) ON DELETE CASCADE
);

ALTER TABLE analysis_jobs DROP CONSTRAINT analysis_jobs_kind_check;
ALTER TABLE analysis_jobs ADD CONSTRAINT analysis_jobs_kind_check
    CHECK (kind IN ('analyze_version', 'verify_change', 'report_pull_request'));
