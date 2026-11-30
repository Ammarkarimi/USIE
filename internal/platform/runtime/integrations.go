package runtime

import (
	"errors"
	"log/slog"

	"github.com/ammarkarimi/usie/internal/platform/config"
	"github.com/ammarkarimi/usie/internal/platform/secretbox"
	githubapp "github.com/ammarkarimi/usie/services/github"
)

// Integrations builds the optional secret box and GitHub App client from
// the configuration. Missing settings disable the feature (nil); invalid
// settings are an error.
func Integrations(cfg config.Config, log *slog.Logger) (*secretbox.Box, *githubapp.Client, error) {
	var box *secretbox.Box
	if cfg.SecretKey != "" {
		b, err := secretbox.New(cfg.SecretKey)
		if err != nil {
			return nil, nil, err
		}
		box = b
	}
	if !cfg.GitHubConfigured() {
		log.Info("GitHub App not configured")
		return box, nil, nil
	}
	if box == nil {
		return nil, nil, errors.New("the GitHub App needs USIE_SECRET_KEY")
	}
	gh, err := githubapp.New(githubapp.Config{
		AppID: cfg.GitHubAppID, Slug: cfg.GitHubAppSlug, PrivateKeyPEM: cfg.GitHubPrivateKey, WebhookSecret: cfg.GitHubWebhookSecret,
		ClientID: cfg.GitHubClientID, ClientSecret: cfg.GitHubClientSecret, APIURL: cfg.GitHubAPIURL, WebURL: cfg.GitHubWebURL,
	}, nil)
	if err != nil {
		return nil, nil, err
	}
	log.Info("GitHub App enabled", "slug", cfg.GitHubAppSlug, "api", cfg.GitHubAPIURL)
	return box, gh, nil
}
