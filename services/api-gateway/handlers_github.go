package api

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ammarkarimi/usie/internal/pipeline"
	"github.com/ammarkarimi/usie/internal/store"
	githubapp "github.com/ammarkarimi/usie/services/github"
)

const (
	setupStateTTL   = 30 * time.Minute
	maxWebhookBytes = 10 << 20
)

var (
	fullNamePattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})/[A-Za-z0-9._-]{1,100}$`)
	deliveryPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,100}$`)
	tokenUser       = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,100}$`)
	tokenValue      = regexp.MustCompile(`^[\x21-\x7e]{1,1000}$`)
	shaPattern      = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func (s *Server) requireGitHub() error {
	if s.GitHub == nil {
		return &apiError{http.StatusServiceUnavailable, "github_not_configured", "the GitHub App is not configured on this installation (USIE_GITHUB_*)"}
	}
	if s.Secrets == nil {
		return &apiError{http.StatusServiceUnavailable, "secret_key_missing", "USIE_SECRET_KEY must be configured to connect GitHub"}
	}
	return nil
}

func (s *Server) githubStatus(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	installs, err := s.Store.ListInstallations(r.Context(), p.OrgID)
	if err != nil {
		return err
	}
	out := map[string]any{"configured": s.GitHub != nil && s.Secrets != nil, "installations": installs}
	if s.GitHub != nil {
		out["app_slug"] = s.GitHub.Config().Slug
		out["app_url"] = s.GitHub.Config().WebURL + "/apps/" + s.GitHub.Config().Slug
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// setupState signs who started the installation, so the redirect from
// GitHub can only complete it for the same person and organization.
func (s *Server) setupState(orgID, userID string) (string, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	payload := orgID + "|" + userID + "|" + strconv.FormatInt(time.Now().Add(setupStateTTL).Unix(), 10) + "|" + hex.EncodeToString(nonce)
	mac := s.Secrets.MAC("github-setup", payload)
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func (s *Server) checkSetupState(state, orgID, userID string) bool {
	enc, sig, ok := strings.Cut(state, ".")
	if !ok {
		return false
	}
	payload, err1 := base64.RawURLEncoding.DecodeString(enc)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if err1 != nil || err2 != nil || !hmac.Equal(mac, s.Secrets.MAC("github-setup", string(payload))) {
		return false
	}
	parts := strings.Split(string(payload), "|")
	if len(parts) != 4 || parts[0] != orgID || parts[1] != userID {
		return false
	}
	exp, err := strconv.ParseInt(parts[2], 10, 64)
	return err == nil && time.Now().Unix() < exp
}

func (s *Server) githubConnect(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireGitHub(); err != nil {
		return err
	}
	if p.Kind != "session" {
		return &apiError{http.StatusForbidden, "session_required", "connecting GitHub must be done from a browser session"}
	}
	state, err := s.setupState(p.OrgID, p.UserID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": s.GitHub.InstallURL(state)})
	return nil
}

// githubLink completes an installation. GitHub's redirect carries the
// installation id, which anyone could edit, so the installation is linked
// only if the OAuth code proves the signed-in person's GitHub account can
// access it.
func (s *Server) githubLink(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireGitHub(); err != nil {
		return err
	}
	var in struct {
		InstallationID int64  `json:"installation_id"`
		Code           string `json:"code"`
		State          string `json:"state"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.InstallationID <= 0 || in.Code == "" || len(in.Code) > 200 || len(in.State) > 500 {
		return errBadRequest("installation_id, code and state are required")
	}
	if !s.checkSetupState(in.State, p.OrgID, p.UserID) {
		return &apiError{http.StatusForbidden, "invalid_state", "this setup link was not started by you in this organization, or it expired; start again from Settings → Integrations"}
	}
	ids, err := s.GitHub.UserInstallationIDs(r.Context(), in.Code)
	if err != nil {
		s.Log.Warn("GitHub OAuth verification failed", "error", err.Error())
		return &apiError{http.StatusBadGateway, "github_error", "GitHub did not confirm the installation: " + err.Error()}
	}
	if !ids[in.InstallationID] {
		s.audit(r, p, "github.link", "github_installation", strconv.FormatInt(in.InstallationID, 10), "denied", nil)
		return &apiError{http.StatusForbidden, "installation_not_accessible", "your GitHub account cannot access this installation"}
	}
	inst, err := s.GitHub.Installation(r.Context(), in.InstallationID)
	if err != nil {
		return &apiError{http.StatusBadGateway, "github_error", "reading the installation failed: " + err.Error()}
	}
	err = s.Store.LinkInstallation(r.Context(), p.OrgID, p.UserID, store.GitHubInstallation{
		ID: inst.ID, AccountLogin: inst.Account.Login, AccountType: inst.Account.Type, SuspendedAt: inst.SuspendedAt,
	})
	if errors.Is(err, store.ErrInstallationTaken) {
		return &apiError{http.StatusConflict, "installation_taken", "this GitHub installation is already connected to another USIE organization"}
	}
	if err != nil {
		return err
	}
	s.audit(r, p, "github.link", "github_installation", strconv.FormatInt(inst.ID, 10), "success", map[string]any{"account": inst.Account.Login})
	writeJSON(w, http.StatusOK, map[string]any{"installation_id": inst.ID, "account_login": inst.Account.Login})
	return nil
}

func installationParam(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("installation_id"), 10, 64)
	if err != nil || id <= 0 {
		return 0, errBadRequest("invalid installation id")
	}
	return id, nil
}

func (s *Server) githubUnlink(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	id, err := installationParam(r)
	if err != nil {
		return err
	}
	if err := s.Store.UnlinkInstallation(r.Context(), p.OrgID, id); err != nil {
		return err
	}
	s.audit(r, p, "github.unlink", "github_installation", strconv.FormatInt(id, 10), "success", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) githubRepositories(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireGitHub(); err != nil {
		return err
	}
	id, err := installationParam(r)
	if err != nil {
		return err
	}
	inst, err := s.Store.InstallationOfOrg(r.Context(), p.OrgID, id)
	if err != nil {
		return err
	}
	if inst.SuspendedAt != nil {
		return &apiError{http.StatusConflict, "installation_suspended", "this GitHub installation is suspended"}
	}
	repos, err := s.GitHub.Repositories(r.Context(), id)
	if err != nil {
		return &apiError{http.StatusBadGateway, "github_error", "listing repositories failed: " + err.Error()}
	}
	existing, err := s.Store.ListRepositories(r.Context(), p.OrgID)
	if err != nil {
		return err
	}
	added := map[int64]string{}
	for _, e := range existing {
		if e.GitHub != nil {
			added[e.GitHub.RepositoryID] = e.ID
		}
	}
	type item struct {
		githubapp.Repository
		RepositoryID string `json:"usie_repository_id,omitempty"`
	}
	out := make([]item, 0, len(repos))
	for _, repo := range repos {
		out = append(out, item{repo, added[repo.ID]})
	}
	writeJSON(w, http.StatusOK, map[string]any{"repositories": out})
	return nil
}

// createGitHubRepository adds a repository visible to a linked
// installation and starts its first analysis.
func (s *Server) createGitHubRepository(r *http.Request, p *store.Principal, workspaceID, name string, installationID int64, fullName string) (store.Repository, error) {
	if err := s.requireGitHub(); err != nil {
		return store.Repository{}, err
	}
	if !fullNamePattern.MatchString(fullName) {
		return store.Repository{}, errBadRequest("github.full_name must be owner/name")
	}
	inst, err := s.Store.InstallationOfOrg(r.Context(), p.OrgID, installationID)
	if err != nil {
		return store.Repository{}, err
	}
	if inst.SuspendedAt != nil {
		return store.Repository{}, &apiError{http.StatusConflict, "installation_suspended", "this GitHub installation is suspended"}
	}
	gh, err := s.GitHub.Repository(r.Context(), installationID, fullName)
	if errors.Is(err, githubapp.ErrNotFound) {
		return store.Repository{}, errBadRequest("the GitHub App installation cannot access %s", fullName)
	}
	if err != nil {
		return store.Repository{}, &apiError{http.StatusBadGateway, "github_error", "reading the repository failed: " + err.Error()}
	}
	if name == "" {
		name = gh.FullName
	}
	repo, err := s.Store.CreateRepository(r.Context(), p.OrgID, p.UserID, store.Repository{
		WorkspaceID: workspaceID, Name: name, SourceKind: "github", SourceLocation: gh.FullName, DefaultRef: gh.DefaultBranch,
		GitHub: &store.GitHubLink{InstallationID: &installationID, RepositoryID: gh.ID},
	})
	return repo, err
}

// credentialInput is a username and access token for a private repository.
type credentialInput struct {
	Username string `json:"username"`
	Token    string `json:"token"`
}

func (s *Server) sealCredential(repoID string, in credentialInput) (string, error) {
	if s.Secrets == nil {
		return "", &apiError{http.StatusServiceUnavailable, "secret_key_missing", "USIE_SECRET_KEY must be configured to store access tokens"}
	}
	if in.Username == "" {
		in.Username = "x-access-token"
	}
	// Both end up in an HTTP header: no spaces, control characters or line breaks.
	if !tokenUser.MatchString(in.Username) || !tokenValue.MatchString(in.Token) {
		return "", errBadRequest("credential.username and credential.token must be non-empty and contain no spaces or control characters")
	}
	raw, err := json.Marshal(pipeline.GitCredential{Username: in.Username, Token: in.Token})
	if err != nil {
		return "", err
	}
	return s.Secrets.Seal(string(raw), pipeline.CredentialAD(repoID))
}

func (s *Server) setCredential(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	repo, err := s.Store.GetRepository(r.Context(), p.OrgID, id)
	if err != nil {
		return err
	}
	if repo.SourceKind != "git" {
		return errBadRequest("access tokens are used for git URL repositories; GitHub App repositories use the installation")
	}
	var in credentialInput
	if err := decode(r, &in); err != nil {
		return err
	}
	sealed, err := s.sealCredential(id, in)
	if err != nil {
		return err
	}
	if err := s.Store.SetRepositoryCredential(r.Context(), p.OrgID, id, sealed); err != nil {
		return err
	}
	s.audit(r, p, "repository.credential_set", "repository", id, "success", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) deleteCredential(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	if err := s.Store.SetRepositoryCredential(r.Context(), p.OrgID, id, ""); err != nil {
		return err
	}
	s.audit(r, p, "repository.credential_removed", "repository", id, "success", nil)
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) updateRepositorySettings(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	id, err := pathID(r, "id")
	if err != nil {
		return err
	}
	var in store.RepositorySettings
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.AnalysisSchedule != "none" && in.AnalysisSchedule != "daily" && in.AnalysisSchedule != "weekly" {
		return errBadRequest("analysis_schedule must be none, daily or weekly")
	}
	if in.PullRequestChecks {
		if allowed, err := s.Billing.PullRequestChecks(r.Context(), p.OrgID); err != nil {
			return err
		} else if !allowed {
			plan, _, _ := s.Billing.Plan(r.Context(), p.OrgID)
			return &apiError{http.StatusPaymentRequired, "plan_limit", "The " + plan.Name + " plan does not include pull request checks. An owner can upgrade in Settings → Billing."}
		}
	}
	if err := s.Store.SetRepositorySettings(r.Context(), p.OrgID, id, in); err != nil {
		return err
	}
	s.audit(r, p, "repository.settings_updated", "repository", id, "success", map[string]any{
		"analysis_schedule": in.AnalysisSchedule, "analyze_on_push": in.AnalyzeOnPush, "pull_request_checks": in.PullRequestChecks})
	repo, err := s.Store.GetRepository(r.Context(), p.OrgID, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, repo)
	return nil
}

// githubWebhook receives events from GitHub. It is public; every request
// must carry a valid signature of the raw body with the webhook secret.
func (s *Server) githubWebhook(w http.ResponseWriter, r *http.Request, _ *store.Principal) error {
	if s.GitHub == nil {
		return store.ErrNotFound
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxWebhookBytes {
		return &apiError{http.StatusRequestEntityTooLarge, "too_large", "payload too large"}
	}
	if !s.GitHub.VerifySignature(body, r.Header.Get("X-Hub-Signature-256")) {
		s.Log.Warn("GitHub webhook with an invalid signature", "remote", s.clientIP(r))
		return &apiError{http.StatusUnauthorized, "invalid_signature", "invalid signature"}
	}
	event, delivery := r.Header.Get("X-GitHub-Event"), r.Header.Get("X-GitHub-Delivery")
	if !deliveryPattern.MatchString(delivery) {
		return errBadRequest("missing delivery id")
	}
	fresh, err := s.Store.RecordDelivery(r.Context(), delivery, event)
	if err != nil {
		return err
	}
	if !fresh {
		writeJSON(w, http.StatusOK, map[string]string{"status": "duplicate delivery"})
		return nil
	}
	result, err := s.handleGitHubEvent(r.Context(), event, body)
	if err != nil {
		s.Log.Error("GitHub webhook failed", "event", event, "delivery", delivery, "error", err.Error())
		if ferr := s.Store.ForgetDelivery(context.WithoutCancel(r.Context()), delivery); ferr != nil {
			s.Log.Warn("could not forget a failed delivery", "delivery", delivery, "error", ferr.Error())
		}
		return err
	}
	s.Log.Info("GitHub webhook", "event", event, "delivery", delivery, "result", result)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": result})
	return nil
}

type ghEvent struct {
	Action       string `json:"action"`
	Ref          string `json:"ref"`
	After        string `json:"after"`
	Deleted      bool   `json:"deleted"`
	Installation struct {
		ID          int64      `json:"id"`
		SuspendedAt *time.Time `json:"suspended_at"`
	} `json:"installation"`
	Repository struct {
		ID            int64  `json:"id"`
		FullName      string `json:"full_name"`
		DefaultBranch string `json:"default_branch"`
	} `json:"repository"`
	PullRequest *struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		HTMLURL string `json:"html_url"`
		Head    struct {
			SHA string `json:"sha"`
			Ref string `json:"ref"`
		} `json:"head"`
		Base struct {
			Ref string `json:"ref"`
		} `json:"base"`
	} `json:"pull_request"`
}

func (s *Server) handleGitHubEvent(ctx context.Context, event string, body []byte) (string, error) {
	var e ghEvent
	if err := json.Unmarshal(body, &e); err != nil {
		return "", errBadRequest("unreadable payload")
	}
	switch event {
	case "ping":
		return "pong", nil
	case "installation":
		switch e.Action {
		case "deleted":
			return "installation removed", s.Store.InstallationRemoved(ctx, e.Installation.ID)
		case "suspend":
			now := time.Now()
			return "installation suspended", s.Store.InstallationSuspended(ctx, e.Installation.ID, &now)
		case "unsuspend":
			return "installation resumed", s.Store.InstallationSuspended(ctx, e.Installation.ID, nil)
		}
		return "ignored", nil
	case "push":
		branch, isBranch := strings.CutPrefix(e.Ref, "refs/heads/")
		if !isBranch || e.Deleted || !shaPattern.MatchString(e.After) {
			return "ignored", nil
		}
		repos, err := s.Store.RepositoriesForGitHub(ctx, e.Installation.ID, e.Repository.ID)
		if err != nil {
			return "", err
		}
		started := 0
		for _, repo := range repos {
			tracked := repo.DefaultRef
			if tracked == "" {
				tracked = e.Repository.DefaultBranch
			}
			if !repo.AnalyzeOnPush || branch != tracked {
				continue
			}
			if _, _, err := s.Store.CreateVersionAndJobFor(ctx, repo.OrgID, "", repo.ID, e.After, "",
				store.Trigger{Kind: "push", Branch: branch, SHA: e.After}, nil); err != nil {
				return "", err
			}
			started++
		}
		return fmt.Sprintf("%d analyses started", started), nil
	case "pull_request":
		pr := e.PullRequest
		switch e.Action {
		case "opened", "synchronize", "reopened", "ready_for_review":
		default:
			return "ignored", nil
		}
		if pr == nil || !shaPattern.MatchString(pr.Head.SHA) {
			return "ignored", nil
		}
		repos, err := s.Store.RepositoriesForGitHub(ctx, e.Installation.ID, e.Repository.ID)
		if err != nil {
			return "", err
		}
		started := 0
		for _, repo := range repos {
			if !repo.PullRequestChecks {
				continue
			}
			if allowed, err := s.Billing.PullRequestChecks(ctx, repo.OrgID); err != nil {
				return "", err
			} else if !allowed {
				continue // not part of the organization's plan
			}
			if err := s.startPullRequestAnalysis(ctx, repo, e); err != nil {
				return "", err
			}
			started++
		}
		return fmt.Sprintf("%d pull request analyses started", started), nil
	}
	return "ignored", nil
}

// startPullRequestAnalysis analyzes the head commit against the latest
// analysis of the base branch and shows a queued check run right away.
func (s *Server) startPullRequestAnalysis(ctx context.Context, repo store.LinkedRepository, e ghEvent) error {
	pr := e.PullRequest
	baseline, err := s.Store.LatestReadyOnBranch(ctx, repo.OrgID, repo.ID, pr.Base.Ref)
	if err != nil {
		return err
	}
	trigger := store.Trigger{Kind: "pull_request", SHA: pr.Head.SHA, Branch: pr.Head.Ref, PullRequest: &store.PullRequest{
		Number: pr.Number, Title: clipString(pr.Title, 300), URL: pr.HTMLURL, HeadSHA: pr.Head.SHA, HeadRef: pr.Head.Ref, BaseRef: pr.Base.Ref,
	}}
	versionID, _, err := s.Store.CreateVersionAndJobFor(ctx, repo.OrgID, "", repo.ID, pr.Head.SHA, "", trigger, baseline)
	if err != nil {
		return err
	}
	report := store.PullRequestReport{VersionID: versionID, OrgID: repo.OrgID, RepositoryID: repo.ID, InstallationID: e.Installation.ID,
		RepoFullName: e.Repository.FullName, PRNumber: pr.Number, HeadSHA: pr.Head.SHA}
	// A missing check run is not fatal: the report job creates one.
	now := time.Now()
	if id, err := s.GitHub.CreateCheckRun(ctx, e.Installation.ID, e.Repository.FullName, githubapp.CheckRun{
		Name: "USIE", HeadSHA: pr.Head.SHA, Status: "in_progress", StartedAt: &now, ExternalID: versionID,
		DetailsURL: s.publicURL("/repositories/" + repo.ID + "/quality?version=" + versionID),
		Output:     &githubapp.Output{Title: "Analyzing", Summary: "USIE is analyzing this commit."},
	}); err == nil {
		report.CheckRunID = &id
	} else {
		s.Log.Warn("creating the check run failed", "repository", e.Repository.FullName, "error", err.Error())
	}
	return s.Store.CreatePullRequestReport(ctx, report)
}

func (s *Server) publicURL(path string) string {
	if s.Cfg.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(s.Cfg.PublicURL, "/") + path
}

func clipString(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
