package api

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ammarkarimi/usie/internal/pipeline"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
	transform "github.com/ammarkarimi/usie/services/transformation"
)

func TestFixFindingWithAI(t *testing.T) {
	h := newHarness(t, "open")
	alice := h.client()
	alice.register(uniq("fix"), "Fix Co")
	dir := filepath.Join(h.root, "svc")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	src := "def load(path):\n    try:\n        return open(path).read()\n    except:\n        return None\n\n\ndef other(path):\n    try:\n        return open(path).read()\n    except:\n        return ''\n"
	if err := os.WriteFile(filepath.Join(dir, "io_utils.py"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := alice.must(201, "POST", "/api/v1/repositories", map[string]string{"name": "svc", "source_kind": "local", "source_location": dir})
	repoID := repo["id"].(string)
	queued := alice.must(202, "POST", "/api/v1/repositories/"+repoID+"/analyze", nil)
	h.worker(context.Background())
	versionID := queued["version_id"].(string)

	var target map[string]any
	for _, f := range alice.must(200, "GET", "/api/v1/versions/"+versionID+"/findings?rule=bare-except", nil)["findings"].([]any) {
		if f := f.(map[string]any); f["function"] == "load" {
			target = f
		}
	}
	if target == nil {
		t.Fatal("no bare-except finding in load")
	}
	fixURL := "/api/v1/repositories/" + repoID + "/findings/" + target["fingerprint"].(string) + "/fix"

	// Without an AI provider the feature says so.
	if code, _ := alice.do("POST", fixURL, map[string]string{"version_id": versionID}); code != 503 {
		t.Fatalf("no provider: %d", code)
	}

	bin := os.Getenv("USIE_ENGINE_BIN")
	if bin == "" {
		bin, _ = filepath.Abs("../../engines/target/release/usie-engine")
	}
	info, err := analysis.Engine{Bin: bin}.Info(context.Background())
	if err != nil {
		t.Skip("usie-engine binary not built")
	}
	h.api.Engine = &info // the rule catalog
	prov := &proposer{outputs: []string{
		// A real fix of load's handler.
		proposalJSON([]map[string]string{{"path": "io_utils.py", "action": "modify",
			"search": "        return open(path).read()\n    except:\n        return None", "replace": "        return open(path).read()\n    except OSError:\n        return None", "reason": "catch the specific error"}}),
		// A change that leaves the handler bare and adds an eval.
		proposalJSON([]map[string]string{{"path": "io_utils.py", "action": "modify",
			"search": "        return None", "replace": "        return eval(path)", "reason": "wrong"}}),
	}}
	svc := &transform.Service{Pool: h.pool, Provider: prov, Graph: h.api.Graph, Sources: AISources(h.api.Store, h.api.Blobs, h.api.Cfg.MaxFileBytes),
		Checker: pipeline.FileChecker{Engine: analysis.Engine{Bin: bin}, Info: info, WorkDir: t.TempDir()},
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)), Cfg: transform.Config{DailyTokenBudget: 1_000_000, UserRequestsPerHour: 10}}
	h.api.Changes = svc
	t.Cleanup(svc.Wait)

	if code, _ := alice.do("POST", "/api/v1/repositories/"+repoID+"/findings/"+strings.Repeat("0", 32)+"/fix", map[string]string{"version_id": versionID}); code != 404 {
		t.Errorf("unknown finding: %d", code)
	}
	created := alice.must(202, "POST", fixURL, map[string]string{"version_id": versionID})
	out := alice.waitChange(created["id"].(string))
	ch := out["change"].(map[string]any)
	if ch["status"] != "proposed" || ch["focus_key"] != "sym:io_utils.py#load" {
		t.Fatalf("proposal: %v", ch)
	}
	req := ch["request"].(string)
	if !strings.Contains(req, "Location: io_utils.py, line 4, in load") || !strings.Contains(req, "Bare except clauses should not be used") {
		t.Errorf("request text: %s", req)
	}
	if f := ch["finding"].(map[string]any); f["fingerprint"] != target["fingerprint"] || f["rule"] != "bare-except" {
		t.Errorf("finding: %v", f)
	}
	check := ch["finding_check"].(map[string]any)
	if check["status"] != "resolved" || len(check["introduced"].([]any)) != 0 {
		t.Errorf("check after a real fix: %v", check)
	}

	second := alice.must(202, "POST", fixURL, map[string]string{"version_id": versionID})
	ch = alice.waitChange(second["id"].(string))["change"].(map[string]any)
	check = ch["finding_check"].(map[string]any)
	if check["status"] != "still_present" {
		t.Errorf("check after a non-fix: %v", check)
	}
	introduced := check["introduced"].([]any)
	if len(introduced) != 1 || introduced[0].(map[string]any)["rule"] != "dynamic-code-execution" {
		t.Errorf("introduced: %v", introduced)
	}

	// Another organization cannot request fixes of these findings.
	mallory := h.client()
	mallory.register(uniq("mallory"), "Other Co")
	if code, _ := mallory.do("POST", fixURL, map[string]string{"version_id": versionID}); code != 404 {
		t.Errorf("cross-tenant fix: %d", code)
	}
}
