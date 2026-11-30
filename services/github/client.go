// Package githubapp talks to GitHub as a GitHub App: it authenticates with
// the app's private key, mints short-lived installation tokens, lists and
// reads repositories, verifies webhook signatures and the installing user,
// and posts check runs and pull request comments.
//
// Only the REST endpoints USIE uses are implemented, over net/http.
package githubapp

import (
	"bytes"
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
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Config identifies the app. APIURL and WebURL default to github.com and
// can point at GitHub Enterprise Server.
type Config struct {
	AppID         int64
	Slug          string
	PrivateKeyPEM string
	WebhookSecret string
	ClientID      string
	ClientSecret  string
	APIURL        string
	WebURL        string
}

type Client struct {
	cfg  Config
	key  *rsa.PrivateKey
	http *http.Client

	mu     sync.Mutex
	tokens map[int64]cachedToken
}

type cachedToken struct {
	token   string
	expires time.Time
}

// ErrNotFound is returned for 404 answers.
var ErrNotFound = errors.New("github: not found")

// New validates the configuration and parses the private key (PKCS#1 or
// PKCS#8 PEM, or that PEM in base64 for environments that dislike
// newlines).
func New(cfg Config, hc *http.Client) (*Client, error) {
	if cfg.AppID <= 0 || cfg.Slug == "" || cfg.PrivateKeyPEM == "" || cfg.WebhookSecret == "" || cfg.ClientID == "" || cfg.ClientSecret == "" {
		return nil, errors.New("github: app id, slug, private key, webhook secret, client id and client secret are all required")
	}
	pemText := cfg.PrivateKeyPEM
	if !strings.Contains(pemText, "-----BEGIN") {
		if dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pemText)); err == nil {
			pemText = string(dec)
		}
	}
	block, _ := pem.Decode([]byte(strings.ReplaceAll(pemText, `\n`, "\n")))
	if block == nil {
		return nil, errors.New("github: the private key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		key = k
	} else if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("github: the private key is not RSA")
		}
		key = rk
	} else {
		return nil, fmt.Errorf("github: cannot parse the private key: %w", err)
	}
	if cfg.APIURL == "" {
		cfg.APIURL = "https://api.github.com"
	}
	if cfg.WebURL == "" {
		cfg.WebURL = "https://github.com"
	}
	cfg.APIURL, cfg.WebURL = strings.TrimRight(cfg.APIURL, "/"), strings.TrimRight(cfg.WebURL, "/")
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{cfg: cfg, key: key, http: hc, tokens: map[int64]cachedToken{}}, nil
}

func (c *Client) Config() Config { return c.cfg }

// InstallURL is where an administrator installs the app; GitHub returns
// state unchanged to the setup/callback URL.
func (c *Client) InstallURL(state string) string {
	return c.cfg.WebURL + "/apps/" + url.PathEscape(c.cfg.Slug) + "/installations/new?state=" + url.QueryEscape(state)
}

// CloneURL is the HTTPS clone URL of owner/name.
func (c *Client) CloneURL(fullName string) string { return c.cfg.WebURL + "/" + fullName + ".git" }

// VerifySignature checks X-Hub-Signature-256 over the raw body.
func (c *Client) VerifySignature(body []byte, header string) bool {
	got, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	sig, err := hex.DecodeString(got)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(c.cfg.WebhookSecret))
	m.Write(body)
	return hmac.Equal(sig, m.Sum(nil))
}

// appJWT is the app's own credential: an RS256 JWT valid for 9 minutes.
func (c *Client) appJWT() (string, error) {
	now := time.Now()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"iat": now.Add(-60 * time.Second).Unix(), "exp": now.Add(9 * time.Minute).Unix(), "iss": strconv.FormatInt(c.cfg.AppID, 10)})
	signing := header + "." + base64.RawURLEncoding.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, c.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// InstallationToken returns a token for an installation, reusing it until
// five minutes before it expires.
func (c *Client) InstallationToken(ctx context.Context, installationID int64) (string, error) {
	c.mu.Lock()
	if t, ok := c.tokens[installationID]; ok && time.Until(t.expires) > 5*time.Minute {
		c.mu.Unlock()
		return t.token, nil
	}
	c.mu.Unlock()
	jwt, err := c.appJWT()
	if err != nil {
		return "", err
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := c.do(ctx, http.MethodPost, c.cfg.APIURL+fmt.Sprintf("/app/installations/%d/access_tokens", installationID), "Bearer "+jwt, nil, &out); err != nil {
		return "", err
	}
	if out.Token == "" {
		return "", errors.New("github: empty installation token")
	}
	c.mu.Lock()
	c.tokens[installationID] = cachedToken{out.Token, out.ExpiresAt}
	c.mu.Unlock()
	return out.Token, nil
}

// Installation describes an installation of the app.
type Installation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"account"`
	SuspendedAt *time.Time `json:"suspended_at"`
}

func (c *Client) Installation(ctx context.Context, id int64) (Installation, error) {
	jwt, err := c.appJWT()
	if err != nil {
		return Installation{}, err
	}
	var out Installation
	err = c.do(ctx, http.MethodGet, c.cfg.APIURL+fmt.Sprintf("/app/installations/%d", id), "Bearer "+jwt, nil, &out)
	return out, err
}

// Repository is a repository visible to an installation.
type Repository struct {
	ID            int64  `json:"id"`
	FullName      string `json:"full_name"`
	Private       bool   `json:"private"`
	DefaultBranch string `json:"default_branch"`
	HTMLURL       string `json:"html_url"`
	Archived      bool   `json:"archived"`
}

// Repositories lists the repositories an installation can access (at most
// 1,000).
func (c *Client) Repositories(ctx context.Context, installationID int64) ([]Repository, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return nil, err
	}
	var all []Repository
	for page := 1; page <= 10; page++ {
		var out struct {
			TotalCount   int          `json:"total_count"`
			Repositories []Repository `json:"repositories"`
		}
		if err := c.do(ctx, http.MethodGet, c.cfg.APIURL+fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), "token "+token, nil, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Repositories...)
		if len(out.Repositories) < 100 || len(all) >= out.TotalCount {
			break
		}
	}
	return all, nil
}

// Repository reads one repository through an installation.
func (c *Client) Repository(ctx context.Context, installationID int64, fullName string) (Repository, error) {
	token, err := c.InstallationToken(ctx, installationID)
	if err != nil {
		return Repository{}, err
	}
	var out Repository
	err = c.do(ctx, http.MethodGet, c.cfg.APIURL+"/repos/"+fullName, "token "+token, nil, &out)
	return out, err
}

// UserInstallationIDs exchanges an OAuth code from the installation flow
// for a user token and returns the installations that user can access. It
// proves that the person completing the setup really has access to an
// installation, which the installation_id query parameter alone does not.
func (c *Client) UserInstallationIDs(ctx context.Context, code string) (map[int64]bool, error) {
	form := url.Values{"client_id": {c.cfg.ClientID}, "client_secret": {c.cfg.ClientSecret}, "code": {code}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.WebURL+"/login/oauth/access_token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var tok struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
	}
	if err := c.send(req, &tok); err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, fmt.Errorf("github: the authorization code was not accepted (%s)", tok.Error)
	}
	ids := map[int64]bool{}
	for page := 1; page <= 10; page++ {
		var out struct {
			Installations []Installation `json:"installations"`
		}
		if err := c.do(ctx, http.MethodGet, c.cfg.APIURL+fmt.Sprintf("/user/installations?per_page=100&page=%d", page), "token "+tok.AccessToken, nil, &out); err != nil {
			return nil, err
		}
		for _, in := range out.Installations {
			ids[in.ID] = true
		}
		if len(out.Installations) < 100 {
			break
		}
	}
	return ids, nil
}

// do sends a JSON request with an Authorization header.
func (c *Client) do(ctx context.Context, method, u, auth string, body, out any) error {
	var rd io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	req.Header.Set("User-Agent", "usie-github-app")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("github: %s %s: %w", req.Method, req.URL.Path, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return err
	}
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("github: %s %s answered %s: %s", req.Method, req.URL.Path, res.Status, e.Message)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}
