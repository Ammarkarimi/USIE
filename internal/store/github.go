package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// GitHubInstallation is an installation of the GitHub App linked to an
// organization.
type GitHubInstallation struct {
	ID           int64      `json:"id"`
	AccountLogin string     `json:"account_login"`
	AccountType  string     `json:"account_type"`
	LinkedAt     time.Time  `json:"linked_at"`
	SuspendedAt  *time.Time `json:"suspended_at"`
	Repositories int        `json:"repositories"`
}

// ErrInstallationTaken is returned when an installation is already linked
// to another organization.
var ErrInstallationTaken = errors.New("store: this GitHub installation is linked to another organization")

// LinkInstallation links an installation to an organization, or refreshes
// the account details of an existing link of the same organization.
func (s *Store) LinkInstallation(ctx context.Context, orgID, userID string, in GitHubInstallation) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var owner string
		err := tx.QueryRow(ctx, `SELECT organization_id FROM github_installations WHERE id = $1 FOR UPDATE`, in.ID).Scan(&owner)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			_, err = tx.Exec(ctx, `INSERT INTO github_installations (id, organization_id, account_login, account_type, linked_by, suspended_at)
				VALUES ($1, $2, $3, $4, $5, $6)`, in.ID, orgID, in.AccountLogin, in.AccountType, userID, in.SuspendedAt)
			return err
		case err != nil:
			return err
		case owner != orgID:
			return ErrInstallationTaken
		}
		_, err = tx.Exec(ctx, `UPDATE github_installations SET account_login = $2, account_type = $3, suspended_at = $4 WHERE id = $1`,
			in.ID, in.AccountLogin, in.AccountType, in.SuspendedAt)
		return err
	})
}

func (s *Store) ListInstallations(ctx context.Context, orgID string) ([]GitHubInstallation, error) {
	rows, err := s.Pool.Query(ctx, `SELECT i.id, i.account_login, i.account_type, i.linked_at, i.suspended_at,
			(SELECT count(*) FROM repositories r WHERE r.organization_id = i.organization_id AND r.github_installation_id = i.id)
		FROM github_installations i WHERE i.organization_id = $1 ORDER BY i.account_login`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GitHubInstallation{}
	for rows.Next() {
		var in GitHubInstallation
		if err := rows.Scan(&in.ID, &in.AccountLogin, &in.AccountType, &in.LinkedAt, &in.SuspendedAt, &in.Repositories); err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// InstallationOfOrg returns an installation linked to the organization.
func (s *Store) InstallationOfOrg(ctx context.Context, orgID string, id int64) (GitHubInstallation, error) {
	var in GitHubInstallation
	err := s.Pool.QueryRow(ctx, `SELECT id, account_login, account_type, linked_at, suspended_at FROM github_installations
		WHERE organization_id = $1 AND id = $2`, orgID, id).Scan(&in.ID, &in.AccountLogin, &in.AccountType, &in.LinkedAt, &in.SuspendedAt)
	return in, mapErr(err)
}

// UnlinkInstallation removes the link; repositories keep their history
// and lose access to new analyses until the installation is linked again.
func (s *Store) UnlinkInstallation(ctx context.Context, orgID string, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM github_installations WHERE organization_id = $1 AND id = $2`, orgID, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// InstallationRemoved handles an uninstalled app (from a webhook).
func (s *Store) InstallationRemoved(ctx context.Context, id int64) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM github_installations WHERE id = $1`, id)
	return err
}

// InstallationSuspended records a suspension or its end (nil).
func (s *Store) InstallationSuspended(ctx context.Context, id int64, at *time.Time) error {
	_, err := s.Pool.Exec(ctx, `UPDATE github_installations SET suspended_at = $2 WHERE id = $1`, id, at)
	return err
}

// LinkedRepository is a repository linked to a GitHub repository, with
// its organization.
type LinkedRepository struct {
	OrgID string
	Repository
}

// RepositoriesForGitHub returns the repositories, in any organization,
// that are linked to a GitHub repository through an installation that is
// linked and not suspended.
func (s *Store) RepositoriesForGitHub(ctx context.Context, installationID, githubRepoID int64) ([]LinkedRepository, error) {
	rows, err := s.Pool.Query(ctx, `SELECT r.organization_id, r.id, r.name, r.source_location, r.default_ref, r.analyze_on_push, r.pull_request_checks
		FROM repositories r JOIN github_installations i ON i.organization_id = r.organization_id AND i.id = r.github_installation_id
		WHERE r.github_installation_id = $1 AND r.github_repository_id = $2 AND i.suspended_at IS NULL`, installationID, githubRepoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LinkedRepository
	for rows.Next() {
		var lr LinkedRepository
		if err := rows.Scan(&lr.OrgID, &lr.ID, &lr.Name, &lr.SourceLocation, &lr.DefaultRef, &lr.AnalyzeOnPush, &lr.PullRequestChecks); err != nil {
			return nil, err
		}
		out = append(out, lr)
	}
	return out, rows.Err()
}

// RecordDelivery returns false for a webhook delivery seen before. Rows
// older than a week are pruned.
func (s *Store) RecordDelivery(ctx context.Context, id, event string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `INSERT INTO github_deliveries (id, event) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, event)
	if err != nil {
		return false, err
	}
	_, _ = s.Pool.Exec(ctx, `DELETE FROM github_deliveries WHERE received_at < now() - interval '7 days'`)
	return tag.RowsAffected() == 1, nil
}

// ForgetDelivery removes a delivery whose processing failed, so that a
// redelivery is processed again.
func (s *Store) ForgetDelivery(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM github_deliveries WHERE id = $1`, id)
	return err
}

// SetRepositoryCredential stores (or, with "", removes) the sealed access
// token of a repository.
func (s *Store) SetRepositoryCredential(ctx context.Context, orgID, repoID, sealed string) error {
	var v any
	if sealed != "" {
		v = sealed
	}
	tag, err := s.Pool.Exec(ctx, `UPDATE repositories SET credential = $3 WHERE organization_id = $1 AND id = $2`, orgID, repoID, v)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// RepositoryCredential returns the sealed access token, or "".
func (s *Store) RepositoryCredential(ctx context.Context, orgID, repoID string) (string, error) {
	var sealed *string
	err := s.Pool.QueryRow(ctx, `SELECT credential FROM repositories WHERE organization_id = $1 AND id = $2`, orgID, repoID).Scan(&sealed)
	if err != nil || sealed == nil {
		return "", mapErr(err)
	}
	return *sealed, nil
}

// RepositorySettings are the automation settings of a repository.
type RepositorySettings struct {
	AnalysisSchedule  string `json:"analysis_schedule"`
	AnalyzeOnPush     bool   `json:"analyze_on_push"`
	PullRequestChecks bool   `json:"pull_request_checks"`
}

func scheduleInterval(schedule string) string {
	if schedule == "weekly" {
		return "7 days"
	}
	return "1 day"
}

// SetRepositorySettings updates the settings; a new schedule first runs
// one interval from now.
func (s *Store) SetRepositorySettings(ctx context.Context, orgID, repoID string, set RepositorySettings) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE repositories SET analyze_on_push = $3, pull_request_checks = $4,
			next_scheduled_at = CASE WHEN $5 = 'none' THEN NULL
				WHEN analysis_schedule = $5 AND next_scheduled_at IS NOT NULL THEN next_scheduled_at
				ELSE now() + $6::interval END,
			analysis_schedule = $5
		WHERE organization_id = $1 AND id = $2`, orgID, repoID, set.AnalyzeOnPush, set.PullRequestChecks, set.AnalysisSchedule, scheduleInterval(set.AnalysisSchedule))
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// DueSchedule is a repository whose scheduled analysis is due.
type DueSchedule struct {
	OrgID, RepoID, DefaultRef string
}

// ClaimDueSchedules moves the next run of due repositories forward and
// returns them; concurrent workers never claim the same repository. A
// repository with an analysis already pending is skipped this time.
func (s *Store) ClaimDueSchedules(ctx context.Context, limit int) ([]DueSchedule, error) {
	rows, err := s.Pool.Query(ctx, `
		WITH due AS (
			SELECT id FROM repositories
			WHERE analysis_schedule <> 'none' AND next_scheduled_at <= now()
			ORDER BY next_scheduled_at FOR UPDATE SKIP LOCKED LIMIT $1)
		UPDATE repositories r SET next_scheduled_at = now() + CASE WHEN r.analysis_schedule = 'weekly' THEN interval '7 days' ELSE interval '1 day' END
		FROM due WHERE r.id = due.id
		RETURNING r.organization_id, r.id, r.default_ref,
			EXISTS (SELECT 1 FROM repository_versions v WHERE v.repository_id = r.id AND v.status IN ('pending', 'analyzing'))`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DueSchedule
	for rows.Next() {
		var d DueSchedule
		var busy bool
		if err := rows.Scan(&d.OrgID, &d.RepoID, &d.DefaultRef, &busy); err != nil {
			return nil, err
		}
		if !busy {
			out = append(out, d)
		}
	}
	return out, rows.Err()
}

// LatestReadyOnBranch returns the newest analyzed version of a branch.
func (s *Store) LatestReadyOnBranch(ctx context.Context, orgID, repoID, branch string) (*string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id FROM repository_versions WHERE organization_id = $1 AND repository_id = $2
		AND status = 'ready' AND (branch = $3 OR requested_ref = $3) ORDER BY sequence DESC LIMIT 1`, orgID, repoID, branch).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// PullRequestReport tracks what was posted to GitHub for a pull request
// analysis.
type PullRequestReport struct {
	VersionID      string
	OrgID          string
	RepositoryID   string
	InstallationID int64
	RepoFullName   string
	PRNumber       int
	HeadSHA        string
	CheckRunID     *int64
	CommentID      *int64
	Status         string
	Error          string
}

func (s *Store) CreatePullRequestReport(ctx context.Context, r PullRequestReport) error {
	_, err := s.Pool.Exec(ctx, `INSERT INTO pull_request_reports (version_id, organization_id, repository_id, installation_id, repo_full_name, pr_number, head_sha, check_run_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, r.VersionID, r.OrgID, r.RepositoryID, r.InstallationID, r.RepoFullName, r.PRNumber, r.HeadSHA, r.CheckRunID)
	return err
}

func (s *Store) GetPullRequestReport(ctx context.Context, versionID string) (PullRequestReport, error) {
	var r PullRequestReport
	err := s.Pool.QueryRow(ctx, `SELECT version_id, organization_id, repository_id, installation_id, repo_full_name, pr_number, head_sha,
			check_run_id, comment_id, status, error FROM pull_request_reports WHERE version_id = $1`, versionID).
		Scan(&r.VersionID, &r.OrgID, &r.RepositoryID, &r.InstallationID, &r.RepoFullName, &r.PRNumber, &r.HeadSHA, &r.CheckRunID, &r.CommentID, &r.Status, &r.Error)
	return r, mapErr(err)
}

func (s *Store) UpdatePullRequestReport(ctx context.Context, r PullRequestReport) error {
	_, err := s.Pool.Exec(ctx, `UPDATE pull_request_reports SET check_run_id = $2, comment_id = $3, status = $4, error = $5, updated_at = now()
		WHERE version_id = $1`, r.VersionID, r.CheckRunID, r.CommentID, r.Status, r.Error)
	return err
}

// PreviousCommentID returns the comment posted for an earlier analysis of
// the same pull request, so it is edited instead of duplicated.
func (s *Store) PreviousCommentID(ctx context.Context, repoID string, prNumber int) (*int64, error) {
	var id *int64
	err := s.Pool.QueryRow(ctx, `SELECT comment_id FROM pull_request_reports WHERE repository_id = $1 AND pr_number = $2
		AND comment_id IS NOT NULL ORDER BY updated_at DESC LIMIT 1`, repoID, prNumber).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return id, err
}
