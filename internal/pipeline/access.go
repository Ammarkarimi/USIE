package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	orchestrator "github.com/ammarkarimi/usie/services/execution-orchestrator"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
)

// GitCredential is the access token of a private repository on any git
// host, stored sealed with secretbox and bound to the repository id.
type GitCredential struct {
	Username string `json:"username"`
	Token    string `json:"token"`
}

// CredentialAD is the associated data a repository's credential is bound to.
func CredentialAD(repoID string) string { return "repository-credential:" + repoID }

// gitAccess returns the URL to clone and the authentication header, if any.
func (p *Pipeline) gitAccess(ctx context.Context, job *orchestrator.Job, kind, location string, installationID *int64, sealed *string) (string, string, error) {
	switch kind {
	case "github":
		if p.GitHub == nil {
			return "", "", orchestrator.Permanent(errors.New("this worker has no GitHub App configuration (USIE_GITHUB_*)"))
		}
		if installationID == nil {
			return "", "", orchestrator.Permanent(errors.New("the GitHub App installation of this repository was removed or unlinked; connect it again in Settings → Integrations"))
		}
		token, err := p.GitHub.InstallationToken(ctx, *installationID)
		if err != nil {
			return "", "", fmt.Errorf("GitHub installation token: %w", err)
		}
		return p.GitHub.CloneURL(location), ingestion.BasicAuthHeader("x-access-token", token), nil
	default:
		if sealed == nil {
			return location, "", nil
		}
		if p.Secrets == nil {
			return "", "", orchestrator.Permanent(errors.New("this repository has an access token, but the worker has no USIE_SECRET_KEY to decrypt it"))
		}
		plain, err := p.Secrets.Open(*sealed, CredentialAD(job.RepositoryID))
		if err != nil {
			return "", "", orchestrator.Permanent(fmt.Errorf("the stored access token cannot be decrypted: %w", err))
		}
		var cred GitCredential
		if err := json.Unmarshal([]byte(plain), &cred); err != nil || cred.Token == "" {
			return "", "", orchestrator.Permanent(errors.New("the stored access token is unreadable"))
		}
		return location, ingestion.BasicAuthHeader(cred.Username, cred.Token), nil
	}
}
