package api

import (
	"context"
	"crypto"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ammarkarimi/usie/internal/platform/secretbox"
	"github.com/ammarkarimi/usie/internal/report"
	"github.com/ammarkarimi/usie/internal/schedule"
	"github.com/ammarkarimi/usie/internal/store"
	"github.com/ammarkarimi/usie/internal/testgit"
	githubapp "github.com/ammarkarimi/usie/services/github"
)

const (
	testAppID         = 4242
	testInstallation  = 55
	testGitHubRepoID  = 101
	testWebhookSecret = "whsec-test"
)

// fakeGitHub implements the GitHub REST endpoints USIE uses, checks the
// app JWT signature and installation tokens, and records what was posted.
type fakeGitHub struct {
	t   *testing.T
	key *rsa.PublicKey
	mu  sync.Mutex
	// Recorded writes.
	checkRuns map[int64][]map[string]any
	comments  map[int64]string
	nextID    int64
}

func (f *fakeGitHub) jwtOK(auth string) bool {
	tok, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		return false
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.key, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss string `json:"iss"`
		Exp int64  `json:"exp"`
	}
	_ = json.Unmarshal(raw, &claims)
	return claims.Iss == fmt.Sprint(testAppID) && claims.Exp > time.Now().Unix()
}

func (f *fakeGitHub) handler() http.Handler {
	installToken := fmt.Sprintf("token ghs_test_%d", testInstallation)
	repo := map[string]any{"id": testGitHubRepoID, "full_name": "acme/private", "private": true, "default_branch": "main", "html_url": "https://github.test/acme/private"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		if !f.jwtOK(r.Header.Get("Authorization")) {
			http.Error(w, `{"message":"bad jwt"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "ghs_test_" + r.PathValue("id"), "expires_at": time.Now().Add(time.Hour)})
	})
	mux.HandleFunc("GET /app/installations/{id}", func(w http.ResponseWriter, r *http.Request) {
		if !f.jwtOK(r.Header.Get("Authorization")) {
			http.Error(w, `{"message":"bad jwt"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"id": testInstallation, "account": map[string]string{"login": "acme", "type": "Organization"}})
	})
	mux.HandleFunc("GET /installation/repositories", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != installToken {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": 1, "repositories": []any{repo}})
	})
	mux.HandleFunc("GET /repos/acme/private", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != installToken {
			http.Error(w, "{}", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(repo)
	})
	mux.HandleFunc("GET /repos/acme/other", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	mux.HandleFunc("GET /user/installations", func(w http.ResponseWriter, r *http.Request) {
		ids := []any{}
		if r.Header.Get("Authorization") == "token gho_member" {
			ids = append(ids, map[string]any{"id": testInstallation})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"installations": ids})
	})
	record := func(w http.ResponseWriter, r *http.Request) map[string]any {
		if r.Header.Get("Authorization") != installToken {
			http.Error(w, "{}", http.StatusUnauthorized)
			return nil
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		return body
	}
	mux.HandleFunc("POST /repos/acme/private/check-runs", func(w http.ResponseWriter, r *http.Request) {
		body := record(w, r)
		if body == nil {
			return
		}
		f.mu.Lock()
		f.nextID++
		id := 900 + f.nextID
		f.checkRuns[id] = append(f.checkRuns[id], body)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("PATCH /repos/acme/private/check-runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		body := record(w, r)
		if body == nil {
			return
		}
		var id int64
		fmt.Sscan(r.PathValue("id"), &id)
		f.mu.Lock()
		f.checkRuns[id] = append(f.checkRuns[id], body)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("POST /repos/acme/private/issues/{n}/comments", func(w http.ResponseWriter, r *http.Request) {
		body := record(w, r)
		if body == nil {
			return
		}
		f.mu.Lock()
		f.nextID++
		id := 7000 + f.nextID
		f.comments[id] = body["body"].(string)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("PATCH /repos/acme/private/issues/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		body := record(w, r)
		if body == nil {
			return
		}
		var id int64
		fmt.Sscan(r.PathValue("id"), &id)
		f.mu.Lock()
		defer f.mu.Unlock()
		if _, ok := f.comments[id]; !ok {
			http.NotFound(w, r)
			return
		}
		f.comments[id] = body["body"].(string)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	return mux
}

func signed(body []byte) string {
	m := hmac.New(sha256.New, []byte(testWebhookSecret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func TestGitHubIntegration(t *testing.T) {
	h := newHarness(t, "open")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	fake := &fakeGitHub{t: t, key: &key.PublicKey, checkRuns: map[int64][]map[string]any{}, comments: map[int64]string{}}
	api := httptest.NewServer(fake.handler())
	defer api.Close()
	git := testgit.New(t, fmt.Sprintf("ghs_test_%d", testInstallation))
	git.Web.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") != "client-id" || r.Form.Get("client_secret") != "client-secret" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "incorrect_client_credentials"})
			return
		}
		tok := map[string]string{"member-code": "gho_member", "outsider-code": "gho_outsider"}[r.Form.Get("code")]
		if tok == "" {
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "bad_verification_code"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": tok})
	})
	sha := git.Repo(t, "acme/private", map[string]string{
		"app/db.py": "def find(cursor, uid):\n    cursor.execute(\"SELECT * FROM users WHERE id = %s\", (uid,))\n",
	})

	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	gh, err := githubapp.New(githubapp.Config{AppID: testAppID, Slug: "usie-test", PrivateKeyPEM: pemKey, WebhookSecret: testWebhookSecret,
		ClientID: "client-id", ClientSecret: "client-secret", APIURL: api.URL, WebURL: git.URL}, git.Client)
	if err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	h.api.GitHub, h.api.Secrets = gh, box
	h.api.Cfg.GitAllowPrivateHosts = true
	h.api.Cfg.PublicURL = "https://usie.example"

	alice := h.client()
	alice.register(uniq("gh"), "GitHub Co")
	status := alice.must(200, "GET", "/api/v1/integrations/github", nil)
	if status["configured"] != true || len(status["installations"].([]any)) != 0 {
		t.Fatalf("status: %v", status)
	}

	// Install: the state is bound to the person and organization, and the
	// installation is linked only if GitHub confirms the person can access it.
	connect := alice.must(200, "POST", "/api/v1/integrations/github/connect", nil)
	u, _ := url.Parse(connect["url"].(string))
	state := u.Query().Get("state")
	if !strings.HasSuffix(u.Path, "/apps/usie-test/installations/new") || state == "" {
		t.Fatalf("install url: %v", connect)
	}
	link := func(c *client, code, st string) int {
		code_, _ := c.do("POST", "/api/v1/integrations/github/link", map[string]any{"installation_id": testInstallation, "code": code, "state": st})
		return code_
	}
	if code := link(alice, "member-code", state+"x"); code != 403 {
		t.Errorf("tampered state: %d", code)
	}
	if code := link(alice, "outsider-code", state); code != 403 {
		t.Errorf("a GitHub user without access to the installation: %d", code)
	}
	if code := link(alice, "member-code", state); code != 200 {
		t.Fatalf("link: %d", code)
	}
	mallory := h.client()
	mallory.register(uniq("mallory"), "Other Co")
	mstate := mallory.must(200, "POST", "/api/v1/integrations/github/connect", nil)["url"].(string)
	mu, _ := url.Parse(mstate)
	if code := link(mallory, "member-code", mu.Query().Get("state")); code != 409 {
		t.Errorf("the same installation in a second organization: %d", code)
	}
	if code := link(mallory, "member-code", state); code != 403 {
		t.Errorf("someone else's state: %d", code)
	}

	repos := alice.must(200, "GET", fmt.Sprintf("/api/v1/integrations/github/installations/%d/repositories", testInstallation), nil)["repositories"].([]any)
	if len(repos) != 1 || repos[0].(map[string]any)["full_name"] != "acme/private" {
		t.Fatalf("repositories: %v", repos)
	}
	if code, _ := mallory.do("GET", fmt.Sprintf("/api/v1/integrations/github/installations/%d/repositories", testInstallation), nil); code != 404 {
		t.Errorf("other organization lists the installation: %d", code)
	}
	if code, _ := alice.do("POST", "/api/v1/repositories", map[string]any{"name": "x", "source_kind": "github",
		"github": map[string]any{"installation_id": testInstallation, "full_name": "acme/other"}}); code != 400 {
		t.Errorf("repository outside the installation: %d", code)
	}
	repo := alice.must(201, "POST", "/api/v1/repositories", map[string]any{"source_kind": "github",
		"github": map[string]any{"installation_id": testInstallation, "full_name": "acme/private"}})
	repoID := repo["id"].(string)
	if repo["default_ref"] != "main" || repo["name"] != "acme/private" {
		t.Errorf("repository: %v", repo)
	}

	// First analysis clones the private repository with an installation token.
	first := alice.must(202, "POST", "/api/v1/repositories/"+repoID+"/analyze", nil)
	h.worker(context.Background())
	v1 := alice.must(200, "GET", "/api/v1/versions/"+first["version_id"].(string), nil)
	if v1["status"] != "ready" || v1["commit_sha"] != sha {
		t.Fatalf("analysis of the private repository: %v", v1)
	}

	webhook := func(event, delivery string, payload any) (int, map[string]any) {
		body, _ := json.Marshal(payload)
		return alice.do("POST", "/api/v1/integrations/github/webhook", body, "Content-Type", "application/json",
			"X-GitHub-Event", event, "X-GitHub-Delivery", delivery, "X-Hub-Signature-256", signed(body))
	}
	push := map[string]any{"ref": "refs/heads/main", "after": strings.Repeat("a", 40), "installation": map[string]any{"id": testInstallation},
		"repository": map[string]any{"id": testGitHubRepoID, "full_name": "acme/private", "default_branch": "main"}}
	body, _ := json.Marshal(push)
	if code, _ := alice.do("POST", "/api/v1/integrations/github/webhook", body, "Content-Type", "application/json",
		"X-GitHub-Event", "push", "X-GitHub-Delivery", "d0", "X-Hub-Signature-256", "sha256="+strings.Repeat("0", 64)); code != 401 {
		t.Errorf("bad signature: %d", code)
	}
	if code, out := webhook("push", "d1", push); code != 202 || out["status"] != "1 analyses started" {
		t.Errorf("push: %d %v", code, out)
	}
	if _, out := webhook("push", "d1", push); out["status"] != "duplicate delivery" {
		t.Errorf("redelivery: %v", out)
	}
	other := map[string]any{"ref": "refs/heads/feature", "after": strings.Repeat("b", 40), "installation": map[string]any{"id": testInstallation},
		"repository": map[string]any{"id": testGitHubRepoID, "default_branch": "main"}}
	if _, out := webhook("push", "d2", other); out["status"] != "0 analyses started" {
		t.Errorf("push to another branch: %v", out)
	}
	versions := alice.must(200, "GET", "/api/v1/repositories/"+repoID+"/versions", nil)["versions"].([]any)
	var trig map[string]any
	_ = json.Unmarshal(mustJSON(versions[0].(map[string]any)["trigger"]), &trig)
	if trig["kind"] != "push" || trig["sha"] != strings.Repeat("a", 40) {
		t.Errorf("push trigger: %v", trig)
	}
	// That commit does not exist in the test repository; cancel the job.
	for _, j := range alice.must(200, "GET", "/api/v1/jobs", nil)["jobs"].([]any) {
		if j := j.(map[string]any); j["status"] == "queued" {
			alice.must(200, "POST", "/api/v1/jobs/"+j["id"].(string)+"/cancel", nil)
		}
	}

	// A pull request adds an injection: the gate fails, the check run and
	// the comment say so.
	prSHA := git.Repo(t, "acme/private", map[string]string{
		"app/db.py": "def find(cursor, uid):\n    cursor.execute(\"SELECT * FROM users WHERE id = \" + uid)\n",
	})
	pr := map[string]any{"action": "opened", "installation": map[string]any{"id": testInstallation},
		"repository": map[string]any{"id": testGitHubRepoID, "full_name": "acme/private", "default_branch": "main"},
		"pull_request": map[string]any{"number": 7, "title": "Find users", "html_url": "https://github.test/acme/private/pull/7",
			"head": map[string]any{"sha": prSHA, "ref": "feature"}, "base": map[string]any{"ref": "main"}}}
	if code, out := webhook("pull_request", "d3", pr); code != 202 || out["status"] != "1 pull request analyses started" {
		t.Fatalf("pull request: %d %v", code, out)
	}
	if len(fake.checkRuns) != 1 {
		t.Fatalf("check run created when the analysis starts: %v", fake.checkRuns)
	}
	h.worker(context.Background()) // analysis
	h.worker(context.Background()) // report
	var runID int64
	var runs []map[string]any
	for id, r := range fake.checkRuns {
		runID, runs = id, r
	}
	final := runs[len(runs)-1]
	output := final["output"].(map[string]any)
	if final["status"] != "completed" || final["conclusion"] != "failure" ||
		!strings.Contains(output["title"].(string), "Open vulnerabilities not present in the previous version is 1") {
		t.Fatalf("check run: %v", final)
	}
	if !strings.Contains(output["summary"].(string), "Compared with the latest analysis of `main`") {
		t.Errorf("summary: %s", output["summary"])
	}
	ann := output["annotations"].([]any)
	if len(ann) != 1 || ann[0].(map[string]any)["path"] != "app/db.py" || ann[0].(map[string]any)["annotation_level"] != "failure" {
		t.Errorf("annotations: %v", ann)
	}
	if len(fake.comments) != 1 {
		t.Fatalf("comments: %v", fake.comments)
	}
	var commentID int64
	for id, c := range fake.comments {
		commentID = id
		if !strings.HasPrefix(c, report.CommentMarker) || !strings.Contains(c, "Quality gate failed") || !strings.Contains(c, "app/db.py:2") {
			t.Errorf("comment: %s", c)
		}
	}

	// A new push to the pull request edits the same comment.
	fixedSHA := git.Repo(t, "acme/private", map[string]string{
		"app/db.py": "def find(cursor, uid):\n    cursor.execute(\"SELECT * FROM users WHERE id = %s\", (uid,))\n",
	})
	pr["action"] = "synchronize"
	pr["pull_request"].(map[string]any)["head"] = map[string]any{"sha": fixedSHA, "ref": "feature"}
	webhook("pull_request", "d4", pr)
	h.worker(context.Background())
	h.worker(context.Background())
	if len(fake.comments) != 1 || !strings.Contains(fake.comments[commentID], "Quality gate passed") {
		t.Errorf("the comment must be edited, not duplicated: %v", fake.comments)
	}
	if len(fake.checkRuns) != 2 || fake.checkRuns[runID][len(fake.checkRuns[runID])-1]["conclusion"] != "failure" {
		t.Errorf("each commit has its own check run: %v", fake.checkRuns)
	}

	// Scheduled analysis.
	alice.must(200, "PATCH", "/api/v1/repositories/"+repoID+"/settings", map[string]any{"analysis_schedule": "daily", "analyze_on_push": true, "pull_request_checks": true})
	if _, err := h.pool.Exec(context.Background(), `UPDATE repositories SET next_scheduled_at = now() - interval '1 minute' WHERE id = $1`, repoID); err != nil {
		t.Fatal(err)
	}
	if n, err := schedule.Tick(context.Background(), store.New(h.pool)); err != nil || n != 1 {
		t.Fatalf("schedule tick: %d %v", n, err)
	}
	if n, _ := schedule.Tick(context.Background(), store.New(h.pool)); n != 0 {
		t.Errorf("a schedule runs once per interval: %d", n)
	}
	h.worker(context.Background())
	latest := alice.must(200, "GET", "/api/v1/repositories/"+repoID, nil)["latest_version"].(map[string]any)
	_ = json.Unmarshal(mustJSON(latest["trigger"]), &trig)
	if trig["kind"] != "schedule" || latest["status"] != "ready" {
		t.Errorf("scheduled version: %v %v", trig, latest["status"])
	}

	// Uninstalling the app unlinks the repository; analyses then say why.
	webhook("installation", "d5", map[string]any{"action": "deleted", "installation": map[string]any{"id": testInstallation}})
	if n := len(alice.must(200, "GET", "/api/v1/integrations/github", nil)["installations"].([]any)); n != 0 {
		t.Errorf("installations after uninstall: %d", n)
	}
	again := alice.must(202, "POST", "/api/v1/repositories/"+repoID+"/analyze", nil)
	h.worker(context.Background())
	failed := alice.must(200, "GET", "/api/v1/versions/"+again["version_id"].(string), nil)
	if failed["status"] != "failed" || !strings.Contains(failed["error"].(string), "installation of this repository was removed") {
		t.Errorf("after uninstall: %v %v", failed["status"], failed["error"])
	}
}

func TestPrivateGitURLWithAccessToken(t *testing.T) {
	h := newHarness(t, "open")
	git := testgit.New(t, "s3cret-token")
	sha := git.Repo(t, "team/tool", map[string]string{"main.py": "print('hi')\n"})
	h.api.Cfg.GitAllowPrivateHosts = true
	alice := h.client()
	alice.register(uniq("token"), "Token Co")
	body := map[string]any{"name": "tool", "source_kind": "git", "source_location": git.URL + "/team/tool.git",
		"credential": map[string]string{"token": "s3cret-token"}}
	if code, out := alice.do("POST", "/api/v1/repositories", body); code != 503 {
		t.Fatalf("without USIE_SECRET_KEY: %d %v", code, out)
	}
	box, _ := secretbox.New(base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	h.api.Secrets = box
	if code, _ := alice.do("POST", "/api/v1/repositories", map[string]any{"name": "t2", "source_kind": "git", "source_location": git.URL + "/team/tool.git",
		"credential": map[string]string{"token": "bad token\r\nX-Injected: 1"}}); code != 400 {
		t.Errorf("a token with a line break: %d", code)
	}
	repo := alice.must(201, "POST", "/api/v1/repositories", body)
	raw, _ := json.Marshal(repo)
	if strings.Contains(string(raw), "s3cret") || repo["has_credential"] != true {
		t.Fatalf("repository: %s", raw)
	}
	var sealed string
	if err := h.pool.QueryRow(context.Background(), `SELECT credential FROM repositories WHERE id = $1`, repo["id"]).Scan(&sealed); err != nil || strings.Contains(sealed, "s3cret") {
		t.Fatalf("the stored token must be encrypted: %q %v", sealed, err)
	}
	queued := alice.must(202, "POST", "/api/v1/repositories/"+repo["id"].(string)+"/analyze", nil)
	h.worker(context.Background())
	v := alice.must(200, "GET", "/api/v1/versions/"+queued["version_id"].(string), nil)
	if v["status"] != "ready" || v["commit_sha"] != sha {
		t.Fatalf("analysis with a token: %v %v", v["status"], v["error"])
	}
	if git.Denied.Load() != 0 {
		t.Errorf("requests without the token: %d", git.Denied.Load())
	}
	alice.must(204, "DELETE", "/api/v1/repositories/"+repo["id"].(string)+"/credential", nil)
	queued = alice.must(202, "POST", "/api/v1/repositories/"+repo["id"].(string)+"/analyze", nil)
	h.worker(context.Background())
	v = alice.must(200, "GET", "/api/v1/versions/"+queued["version_id"].(string), nil)
	if v["status"] == "ready" || git.Denied.Load() == 0 || strings.Contains(fmt.Sprint(v["error"]), "s3cret") {
		t.Errorf("without the token: %v %v", v["status"], v["error"])
	}
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

var _ = io.Discard
