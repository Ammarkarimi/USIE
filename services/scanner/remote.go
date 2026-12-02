package scanner

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	quality "github.com/ammarkarimi/usie/services/code-quality"
	ingestion "github.com/ammarkarimi/usie/services/repository-ingestion"
)

// Remote analyses a directory on a USIE server: it uploads the directory
// to an existing repository whose source is "ZIP archive upload", waits for
// the analysis and reads the quality gate and the open findings. The server
// keeps history, so the gate compares with the previous version.
type Remote struct {
	// Server is the base URL, for example https://usie.example.com.
	Server string
	// Token is an API token with at least the member role.
	Token string
	HTTP  *http.Client
	// Poll is the interval between status checks (default 3 s).
	Poll time.Duration
}

// RemoteResult is what the server found.
type RemoteResult struct {
	VersionID string
	Gate      quality.GateResult
	Findings  []quality.Finding
	Rules     []quality.Rule
}

// ErrAnalysisFailed is returned when the server's analysis failed.
var ErrAnalysisFailed = errors.New("the analysis failed on the server")

// Analyze uploads root, waits for its analysis and returns the gate and the
// open findings. progress receives one line per state change.
func (c Remote) Analyze(ctx context.Context, root, repositoryID string, limits ingestion.ScanLimits, progress func(string)) (*RemoteResult, error) {
	if limits.MaxFiles == 0 {
		limits = DefaultLimits
	}
	archive, err := os.CreateTemp("", "usie-upload-*.zip")
	if err != nil {
		return nil, err
	}
	defer os.Remove(archive.Name())
	defer archive.Close()
	files, err := zipDirectory(ctx, root, limits, archive)
	if err != nil {
		return nil, err
	}
	size, err := archive.Seek(0, io.SeekCurrent)
	if err != nil {
		return nil, err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	progress(fmt.Sprintf("uploading %d files (%d KiB)", files, size/1024))
	var queued struct {
		VersionID string `json:"version_id"`
		JobID     string `json:"job_id"`
	}
	if err := c.do(ctx, http.MethodPost, "/api/v1/repositories/"+url.PathEscape(repositoryID)+"/upload", "application/zip", archive, &queued); err != nil {
		return nil, err
	}
	if queued.VersionID == "" {
		return nil, errors.New("the server did not return a version")
	}

	poll := c.Poll
	if poll <= 0 {
		poll = 3 * time.Second
	}
	last := ""
	for {
		var v struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if err := c.do(ctx, http.MethodGet, "/api/v1/versions/"+queued.VersionID, "", nil, &v); err != nil {
			return nil, err
		}
		if v.Status != last {
			progress("analysis " + v.Status)
			last = v.Status
		}
		if v.Status == "ready" {
			break
		}
		if v.Status == "failed" {
			return nil, fmt.Errorf("%w: %s", ErrAnalysisFailed, v.Error)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(poll):
		}
	}

	res := &RemoteResult{VersionID: queued.VersionID}
	var q struct {
		Available bool               `json:"available"`
		Gate      quality.GateResult `json:"gate"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/versions/"+queued.VersionID+"/quality", "", nil, &q); err != nil {
		return nil, err
	}
	if !q.Available {
		return nil, errors.New("the server has no quality results for this version")
	}
	res.Gate = q.Gate
	var rules struct {
		Rules []quality.Rule `json:"rules"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v1/quality/rules", "", nil, &rules); err != nil {
		return nil, err
	}
	res.Rules = rules.Rules
	for offset := 0; ; {
		var page struct {
			Findings []struct {
				Rule        string `json:"rule"`
				Category    string `json:"category"`
				Severity    string `json:"severity"`
				Path        string `json:"path"`
				StartLine   int    `json:"start_line"`
				StartCol    int    `json:"start_col"`
				EndLine     int    `json:"end_line"`
				EndCol      int    `json:"end_col"`
				Message     string `json:"message"`
				Function    string `json:"function"`
				Fingerprint string `json:"fingerprint"`
				IsNew       bool   `json:"is_new"`
				InTest      bool   `json:"in_test"`
			} `json:"findings"`
			Total int `json:"total"`
		}
		q := fmt.Sprintf("/api/v1/versions/%s/findings?status=open&limit=500&offset=%d", queued.VersionID, offset)
		if err := c.do(ctx, http.MethodGet, q, "", nil, &page); err != nil {
			return nil, err
		}
		for _, f := range page.Findings {
			res.Findings = append(res.Findings, quality.Finding{
				Rule: f.Rule, Category: f.Category, Severity: f.Severity, Path: f.Path, StartLine: f.StartLine, StartCol: f.StartCol,
				EndLine: f.EndLine, EndCol: f.EndCol, Message: f.Message, Function: f.Function, Fingerprint: f.Fingerprint,
				IsNew: f.IsNew, InTest: f.InTest,
			})
		}
		offset += len(page.Findings)
		if len(page.Findings) == 0 || offset >= page.Total {
			break
		}
	}
	return res, nil
}

// do sends one API request and decodes a JSON answer.
func (c Remote) do(ctx context.Context, method, path, contentType string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Server, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	client := c.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(data, &e) == nil && e.Error.Message != "" {
			return fmt.Errorf("%s %s: %d %s: %s", method, path, resp.StatusCode, e.Error.Code, e.Error.Message)
		}
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, bytes.TrimSpace(data[:min(len(data), 200)]))
	}
	return json.Unmarshal(data, out)
}

// zipDirectory writes the files the server would analyse (the scan's
// inventory: no .git, no dependency caches, within the limits) to w.
func zipDirectory(ctx context.Context, root string, limits ingestion.ScanLimits, w io.Writer) (int, error) {
	zw := zip.NewWriter(w)
	n := 0
	_, err := ingestion.Scan(ctx, root, limits, func(f ingestion.File, content []byte) error {
		if content == nil {
			return nil
		}
		fw, err := zw.Create(f.Path)
		if err != nil {
			return err
		}
		n++
		_, err = fw.Write(content)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("scan %s: %w", root, err)
	}
	return n, zw.Close()
}

// Report renders a remote result with the local report formats.
func (r *RemoteResult) Report(engineVersion string, threshold string) Report {
	now := time.Now().UTC()
	res := &Result{Rules: r.Rules, Findings: r.Findings, Started: now, Finished: now}
	res.Engine.Version = engineVersion
	return Report{Result: res, Threshold: threshold}
}
