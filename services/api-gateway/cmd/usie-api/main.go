// usie-api serves the HTTP API and, optionally, the web application.
package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/ammarkarimi/usie/internal/billing"
	"github.com/ammarkarimi/usie/internal/pipeline"
	"github.com/ammarkarimi/usie/internal/platform/blob"
	"github.com/ammarkarimi/usie/internal/platform/config"
	"github.com/ammarkarimi/usie/internal/platform/mail"
	"github.com/ammarkarimi/usie/internal/platform/runtime"
	"github.com/ammarkarimi/usie/internal/store"
	ai "github.com/ammarkarimi/usie/services/ai-reasoning"
	api "github.com/ammarkarimi/usie/services/api-gateway"
	orchestrator "github.com/ammarkarimi/usie/services/execution-orchestrator"
	graph "github.com/ammarkarimi/usie/services/knowledge-graph"
	analysis "github.com/ammarkarimi/usie/services/semantic-analysis"
	transform "github.com/ammarkarimi/usie/services/transformation"
)

func main() {
	cfg, err := config.Load()
	log := runtime.Logger(cfg.LogLevel, "usie-api")
	if err != nil {
		log.Error("invalid configuration", "error", err.Error())
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	pool, err := runtime.Database(ctx, cfg, log)
	if err != nil {
		log.Error("startup failed", "error", err.Error())
		os.Exit(1)
	}
	defer pool.Close()
	blobs, err := blob.NewFS(cfg.BlobDir())
	if err != nil {
		log.Error("blob store unavailable", "error", err.Error())
		os.Exit(1)
	}

	st := store.New(pool)
	secrets, gh, err := runtime.Integrations(cfg, log)
	if err != nil {
		log.Error("integration configuration is invalid", "error", err.Error())
		os.Exit(2)
	}
	server := &api.Server{
		Cfg: cfg, Store: st, Queue: orchestrator.NewQueue(pool), Graph: graph.NewPostgres(pool), Blobs: blobs,
		Log: log, Version: runtime.Version, WebDir: os.Getenv("USIE_WEB_DIR"), GitHub: gh, Secrets: secrets,
	}
	if cfg.BillingEnabled() {
		server.Billing = &billing.Service{
			Store: st, Stripe: &billing.Stripe{SecretKey: cfg.StripeSecretKey, APIURL: cfg.StripeAPIURL},
			WebhookSecret: cfg.StripeWebhookSecret, PublicURL: cfg.PublicURL, Log: log,
			Prices: map[string]string{"team": cfg.StripePriceTeam, "business": cfg.StripePriceBusiness},
		}
		log.Info("billing enabled: plan limits apply", "stripe", cfg.StripeAPIURL)
	} else {
		log.Info("billing disabled: no plan limits")
	}
	if cfg.AIProvider != "none" {
		var provider ai.Provider
		var err error
		switch cfg.AIProvider {
		case "openai":
			provider, err = ai.NewOpenAI(ai.OpenAIConfig{APIKey: cfg.OpenAIAPIKey, Model: cfg.AIModel, ReasoningEffort: cfg.AIEffort})
		case "anthropic":
			provider, err = ai.NewAnthropic(ai.AnthropicConfig{APIKey: cfg.AnthropicAPIKey, Model: cfg.AIModel, Effort: cfg.AIEffort})
		}
		if err != nil {
			log.Error("AI provider configuration is invalid", "error", err.Error())
			os.Exit(2)
		}
		server.AI = &ai.Service{
			Pool: pool, Provider: provider, Graph: server.Graph, Sources: api.AISources(st, blobs, cfg.MaxFileBytes), Log: log,
			Cfg: ai.Config{DailyTokenBudget: cfg.AIDailyTokenBudget, UserRequestsPerHour: cfg.AIUserRequestsPerHour, MaxConcurrent: cfg.AIMaxConcurrent},
		}
		if err := server.AI.FailStale(ctx); err != nil {
			log.Warn("could not clean up interrupted AI answers", "error", err.Error())
		}
		server.Changes = &transform.Service{
			Pool: pool, Provider: provider, Graph: server.Graph, Sources: api.AISources(st, blobs, cfg.MaxFileBytes), Log: log,
			Cfg: transform.Config{DailyTokenBudget: cfg.AIDailyTokenBudget, UserRequestsPerHour: cfg.AIChangesPerHour, MaxConcurrent: cfg.AIMaxConcurrent},
		}
		if err := server.Changes.FailStale(ctx); err != nil {
			log.Warn("could not clean up interrupted change proposals", "error", err.Error())
		}
		if server.Billing != nil {
			server.AI.PlanBudget = server.Billing.AIBudget
			server.Changes.PlanBudget = server.Billing.AIBudget
		}
		log.Info("AI answers enabled", "provider", provider.Name(), "model", provider.Model(), "effort", cfg.AIEffort)
	} else {
		log.Info("AI answers disabled: no AI provider configured")
	}

	if cfg.EmailEnabled() {
		server.Mail = &mail.SMTP{Addr: cfg.SMTPAddr, Username: cfg.SMTPUsername, Password: cfg.SMTPPassword, From: cfg.SMTPFrom}
		log.Info("email enabled for invitations and password resets", "smtp", cfg.SMTPAddr)
	} else {
		log.Info("email disabled: invitation and reset links are shown to administrators instead")
	}

	// The engine is optional here: it only feeds the system-information endpoint.
	infoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if info, err := (analysis.Engine{Bin: cfg.EngineBin}).Info(infoCtx); err == nil {
		server.Engine = &info
		if server.Changes != nil {
			// Fixes of findings are re-checked with the same rules.
			server.Changes.Checker = pipeline.FileChecker{
				Engine:  analysis.Engine{Bin: cfg.EngineBin, ParseTimeout: cfg.ParseTimeout, MaxFileBytes: cfg.MaxFileBytes},
				Info:    info,
				WorkDir: cfg.WorkDir(),
			}
		}
	} else {
		log.Warn("analysis engine not available to the API process", "error", err.Error())
	}
	cancel()

	go func() {
		t := time.NewTicker(15 * time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := st.DeleteExpiredSessions(ctx); err != nil && ctx.Err() == nil {
					log.Warn("session cleanup failed", "error", err.Error())
				}
			}
		}
	}()

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		// Uploads and event streams are long-lived; bodies are bounded by size instead.
		ReadTimeout:    0,
		WriteTimeout:   0,
		IdleTimeout:    120 * time.Second,
		MaxHeaderBytes: 64 << 10,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		httpServer.Shutdown(shutdown) //nolint:errcheck
	}()
	log.Info("listening", "addr", cfg.HTTPAddr, "signup_mode", cfg.SignupMode, "web_dir", server.WebDir)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Error("server failed", "error", err.Error())
		os.Exit(1)
	}
	log.Info("stopped")
}
