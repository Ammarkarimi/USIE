package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ammarkarimi/usie/services/vulnerability"
)

// osvStub answers like api.osv.dev for one vulnerable package, or fails.
func osvStub(t *testing.T, down *atomic.Bool) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/querybatch", func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		var body struct {
			Queries []struct {
				Package struct{ Name, Ecosystem string } `json:"package"`
				Version string                           `json:"version"`
			} `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		results := []any{}
		for _, q := range body.Queries {
			if q.Package.Name == "requests" && q.Version == "2.19.0" {
				results = append(results, map[string]any{"vulns": []any{map[string]string{"id": "GHSA-x84v-xcm2-53pg", "modified": "m"}}})
			} else {
				results = append(results, map[string]any{})
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
	})
	mux.HandleFunc("GET /v1/vulns/GHSA-x84v-xcm2-53pg", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id": "GHSA-x84v-xcm2-53pg", "modified": "m", "summary": "Insufficiently Protected Credentials in Requests",
			"aliases": ["CVE-2018-18074"], "database_specific": {"severity": "HIGH"},
			"affected": [{"package": {"name": "requests", "ecosystem": "PyPI"},
				"ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "0"}, {"fixed": "2.20.0"}]}]}]}`))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestDependencyVulnerabilities(t *testing.T) {
	var down atomic.Bool
	osv := osvStub(t, &down)
	h := newHarness(t, "open")
	h.vulns = &vulnerability.Checker{BaseURL: osv.URL, Pool: h.pool}
	alice := h.client()
	alice.register(uniq("deps"), "Deps Co")
	dir := filepath.Join(h.root, "svc")
	if err := os.MkdirAll(filepath.Join(dir, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app.py", "import requests\n")
	write("requirements.txt", "# runtime\nflask>=2\nrequests==2.19.0\n")
	write("web/package-lock.json", `{"lockfileVersion": 3, "packages": {"node_modules/lodash": {"version": "4.17.21"}}}`)
	repo := alice.must(201, "POST", "/api/v1/repositories", map[string]string{"name": "svc", "source_kind": "local", "source_location": dir})
	analyze := func() string {
		queued := alice.must(202, "POST", "/api/v1/repositories/"+repo["id"].(string)+"/analyze", nil)
		h.worker(context.Background())
		return queued["version_id"].(string)
	}

	v1 := analyze()
	list := alice.must(200, "GET", "/api/v1/versions/"+v1+"/findings?rule=vulnerable-dependency", nil)["findings"].([]any)
	if len(list) != 1 {
		t.Fatalf("findings: %v", list)
	}
	f := list[0].(map[string]any)
	msg := f["message"].(string)
	if f["path"] != "requirements.txt" || f["start_line"].(float64) != 3 || f["severity"] != "critical" || f["category"] != "vulnerability" ||
		!strings.Contains(msg, "requests 2.19.0 is affected by CVE-2018-18074 (GHSA-x84v-xcm2-53pg)") || !strings.Contains(msg, "Fixed in 2.20.0.") {
		t.Errorf("finding: %v", f)
	}
	deps := alice.must(200, "GET", "/api/v1/versions/"+v1+"/quality", nil)["dependencies"].(map[string]any)
	if deps["source"] != "osv" || deps["checked"].(float64) != 2 || deps["not_pinned"].(float64) != 1 ||
		deps["vulnerable"].(float64) != 1 || deps["advisories"].(float64) != 1 || deps["error"] != "" {
		t.Errorf("stats: %v", deps)
	}

	// An unavailable database is reported, never shown as "no vulnerabilities".
	// (The cached answer would be reused, so clear it first.)
	if _, err := h.pool.Exec(context.Background(), `DELETE FROM osv_package_queries`); err != nil {
		t.Fatal(err)
	}
	down.Store(true)
	v2 := analyze()
	deps = alice.must(200, "GET", "/api/v1/versions/"+v2+"/quality", nil)["dependencies"].(map[string]any)
	if !strings.Contains(deps["error"].(string), "503") {
		t.Errorf("unavailable: %v", deps)
	}
	if n := alice.must(200, "GET", "/api/v1/versions/"+v2+"/findings?rule=vulnerable-dependency", nil)["total"].(float64); n != 0 {
		t.Errorf("findings while unavailable: %v", n)
	}
}
