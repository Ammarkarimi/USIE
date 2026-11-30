package githubapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

// Annotation marks a line of a file in a check run.
type Annotation struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	// notice, warning or failure.
	Level   string `json:"annotation_level"`
	Title   string `json:"title,omitempty"`
	Message string `json:"message"`
}

// CheckRun is the body of a check run create or update.
type CheckRun struct {
	Name        string     `json:"name,omitempty"`
	HeadSHA     string     `json:"head_sha,omitempty"`
	Status      string     `json:"status,omitempty"`     // queued | in_progress | completed
	Conclusion  string     `json:"conclusion,omitempty"` // success | failure | neutral | action_required
	DetailsURL  string     `json:"details_url,omitempty"`
	ExternalID  string     `json:"external_id,omitempty"`
	StartedAt   *time.Time `json:"started_at,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	Output      *Output    `json:"output,omitempty"`
}

type Output struct {
	Title       string       `json:"title"`
	Summary     string       `json:"summary"`
	Text        string       `json:"text,omitempty"`
	Annotations []Annotation `json:"annotations,omitempty"`
}

// MaxAnnotations is how many annotations one request may carry.
const MaxAnnotations = 50

// CreateCheckRun starts a check run on a commit and returns its id.
func (c *Client) CreateCheckRun(ctx context.Context, installationID int64, fullName string, run CheckRun) (int64, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return 0, err
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = c.do(ctx, http.MethodPost, c.cfg.APIURL+"/repos/"+fullName+"/check-runs", "token "+token, run, &out)
	return out.ID, err
}

// UpdateCheckRun updates a check run.
func (c *Client) UpdateCheckRun(ctx context.Context, installationID int64, fullName string, id int64, run CheckRun) error {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return err
	}
	return c.do(ctx, http.MethodPatch, c.cfg.APIURL+fmt.Sprintf("/repos/%s/check-runs/%d", fullName, id), "token "+token, run, nil)
}

// UpsertComment edits the comment with the given id, or creates one when
// there is none or it was deleted. It returns the comment id.
func (c *Client) UpsertComment(ctx context.Context, installationID int64, fullName string, prNumber int, existing *int64, body string) (int64, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return 0, err
	}
	msg := map[string]string{"body": body}
	if existing != nil {
		err := c.do(ctx, http.MethodPatch, c.cfg.APIURL+fmt.Sprintf("/repos/%s/issues/comments/%d", fullName, *existing), "token "+token, msg, nil)
		if err == nil {
			return *existing, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return 0, err
		}
	}
	var out struct {
		ID int64 `json:"id"`
	}
	err = c.do(ctx, http.MethodPost, c.cfg.APIURL+fmt.Sprintf("/repos/%s/issues/%d/comments", fullName, prNumber), "token "+token, msg, &out)
	return out.ID, err
}
