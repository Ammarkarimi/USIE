// Package testgit serves git repositories over HTTPS for tests, with git's
// own http-backend, optionally requiring an access token the way GitHub
// does (HTTP Basic, user x-access-token).
package testgit

import (
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

type Server struct {
	URL  string
	root string
	// Web serves non-git paths on the same host (for example GitHub's
	// OAuth endpoint, which lives on the web host like clone URLs).
	Web *http.ServeMux
	// Client trusts the server's certificate.
	Client *http.Client
	// Denied counts requests rejected for a missing or wrong token.
	Denied atomic.Int32
}

// New starts the server. With a token, requests must carry
// "Authorization: Basic base64(x-access-token:<token>)". The server's
// certificate is trusted by git through GIT_SSL_CAINFO for the test.
func New(t testing.TB, token string) *Server {
	t.Helper()
	backend := filepath.Join(execPath(t), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	s := &Server{root: t.TempDir(), Web: http.NewServeMux()}
	h := &cgi.Handler{Path: backend, Root: "/", Env: []string{"GIT_PROJECT_ROOT=" + s.root, "GIT_HTTP_EXPORT_ALL=1"}}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ".git/") {
			s.Web.ServeHTTP(w, r)
			return
		}
		if token != "" && r.Header.Get("Authorization") != want {
			s.Denied.Add(1)
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	s.Client = srv.Client()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	cert := srv.Certificate()
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSL_CAINFO", ca)
	s.URL = srv.URL
	return s
}

func execPath(t testing.TB) string {
	out, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Skip("git is not installed")
	}
	return strings.TrimSpace(string(out))
}

// Repo creates owner/name.git with one commit of files on branch main, or
// adds a commit with these files to an existing one, and returns the
// commit SHA.
func (s *Server) Repo(t testing.TB, fullName string, files map[string]string) string {
	t.Helper()
	bare := filepath.Join(s.root, fullName+".git")
	_, statErr := os.Stat(bare)
	exists := statErr == nil
	work := t.TempDir()
	if exists {
		work = filepath.Join(work, "w")
		cmd := exec.Command("git", "clone", "-q", bare, work)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git clone: %v\n%s", err, out)
		}
	}
	for p, content := range files {
		full := filepath.Join(work, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "init.defaultBranch=main"}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if exists {
		git(work, "add", "-A")
		git(work, "commit", "-q", "-m", "change")
		git(work, "push", "-q", "origin", "HEAD:main")
		return git(work, "rev-parse", "HEAD")
	}
	git(work, "init", "-q")
	git(work, "add", "-A")
	git(work, "commit", "-q", "-m", "initial")
	sha := git(work, "rev-parse", "HEAD")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatal(err)
	}
	git(work, "clone", "-q", "--bare", work, bare)
	return sha
}
