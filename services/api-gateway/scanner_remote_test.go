package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ammarkarimi/usie/services/scanner"
)

// The CLI's server mode (usie analyze) against a real API server and worker:
// upload with an API token, wait for the analysis, read the gate and the
// open findings.
func TestScannerRemoteAnalyze(t *testing.T) {
	h := newHarness(t, "open")
	alice := h.client()
	alice.register(uniq("alice"), "Alice Co")
	repo := alice.must(201, "POST", "/api/v1/repositories", map[string]string{"name": "ci", "source_kind": "upload"})
	token := alice.must(201, "POST", "/api/v1/tokens", map[string]any{"name": "ci", "role": "member", "expires_in_days": 1})["secret"].(string)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "db.py"), []byte("def find(cur, name):\n    cur.execute(f\"SELECT * FROM users WHERE name = '{name}'\")\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".git", "config"), []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	type outcome struct {
		res *scanner.RemoteResult
		err error
	}
	var steps []string
	analyze := func() outcome {
		done := make(chan outcome, 1)
		steps = nil
		go func() {
			r := scanner.Remote{Server: h.srv.URL, Token: token, Poll: 50 * time.Millisecond}
			res, err := r.Analyze(ctx, dir, repo["id"].(string), scanner.DefaultLimits, func(s string) { steps = append(steps, s) })
			done <- outcome{res, err}
		}()
		h.worker(ctx)
		return <-done
	}
	// First version: no previous version, so the new-code conditions do not
	// apply and the gate passes.
	out := analyze()
	if out.err != nil {
		t.Fatal(out.err)
	}
	if out.res.Gate.Status != "passed" {
		t.Errorf("first gate: %+v", out.res.Gate)
	}
	var sql bool
	for _, f := range out.res.Findings {
		if f.Rule == "sql-injection" && f.Path == "db.py" && f.StartLine == 2 {
			sql = true
		}
		if strings.HasPrefix(f.Path, ".git/") {
			t.Errorf("uploaded .git: %+v", f)
		}
	}
	if !sql || len(out.res.Rules) == 0 {
		t.Errorf("findings %+v, %d rules", out.res.Findings, len(out.res.Rules))
	}
	if len(steps) == 0 || !strings.HasPrefix(steps[0], "uploading 1 files") {
		t.Errorf("progress: %v", steps)
	}

	// Second version adds a vulnerability: new code fails the gate.
	if err := os.WriteFile(filepath.Join(dir, "admin.py"), []byte("import os\ndef run(cmd):\n    os.system('backup ' + cmd)\n    cur.execute(\"DELETE FROM t WHERE id = \" + cmd)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = analyze()
	if out.err != nil {
		t.Fatal(out.err)
	}
	if out.res.Gate.Status != "failed" {
		t.Errorf("second gate: %+v", out.res.Gate)
	}
	var newFinding bool
	for _, f := range out.res.Findings {
		if f.Path == "admin.py" && f.IsNew {
			newFinding = true
		}
	}
	if !newFinding {
		t.Errorf("no new finding in admin.py: %+v", out.res.Findings)
	}

	// A repository that is not an upload repository is refused with the
	// server's message.
	git := alice.must(201, "POST", "/api/v1/repositories", map[string]string{"name": "g", "source_kind": "git", "source_location": "https://example.com/r.git"})
	_, err := scanner.Remote{Server: h.srv.URL, Token: token}.Analyze(ctx, dir, git["id"].(string), scanner.DefaultLimits, func(string) {})
	if err == nil || !strings.Contains(err.Error(), "does not accept uploads") || errors.Is(err, scanner.ErrAnalysisFailed) {
		t.Errorf("git repository: %v", err)
	}
}
