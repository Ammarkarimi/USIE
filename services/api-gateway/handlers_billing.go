package api

import (
	"errors"
	"io"
	"net/http"

	"github.com/ammarkarimi/usie/internal/billing"
	"github.com/ammarkarimi/usie/internal/store"
	ai "github.com/ammarkarimi/usie/services/ai-reasoning"
)

// billingError maps plan and Stripe errors to API errors.
func billingError(err error) error {
	var limit *billing.LimitError
	switch {
	case errors.As(err, &limit):
		return &apiError{http.StatusPaymentRequired, "plan_limit", limit.Error()}
	case errors.Is(err, billing.ErrNotSubscribable):
		return errBadRequest("this plan cannot be subscribed to on this installation")
	case errors.Is(err, billing.ErrHasSubscription):
		return &apiError{http.StatusConflict, "has_subscription", "the organization already has a subscription; change or cancel it with Manage billing"}
	case errors.Is(err, billing.ErrNoCustomer):
		return &apiError{http.StatusConflict, "no_customer", "the organization has no subscription yet"}
	}
	return err
}

func (s *Server) getBilling(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	plan, b, err := s.Billing.Plan(r.Context(), p.OrgID)
	if err != nil {
		return err
	}
	usage, err := s.Store.OrgUsage(r.Context(), p.OrgID)
	if err != nil {
		return err
	}
	used, err := ai.UsedToday(r.Context(), s.Store.Pool, p.OrgID)
	if err != nil {
		return err
	}
	plans := []billing.Plan{}
	if s.Billing != nil {
		for _, pl := range billing.Plans {
			pl.PriceConfigured = s.Billing.Prices[pl.ID] != ""
			plans = append(plans, pl)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": s.Billing != nil, "plan": plan, "plans": plans, "subscription": b,
		"usage": map[string]any{"members": usage.Members, "open_invitations": usage.OpenInvitations, "repositories": usage.Repositories, "ai_tokens_today": used},
	})
	return nil
}

func (s *Server) requireBilling() error {
	if s.Billing == nil {
		return &apiError{http.StatusServiceUnavailable, "billing_disabled", "billing is not enabled on this installation"}
	}
	return nil
}

func (s *Server) billingCheckout(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireBilling(); err != nil {
		return err
	}
	var in struct {
		Plan string `json:"plan"`
	}
	if err := decode(r, &in); err != nil {
		return err
	}
	if in.Plan != "team" && in.Plan != "business" {
		return errBadRequest("plan must be team or business")
	}
	url, err := s.Billing.Checkout(r.Context(), p.OrgID, in.Plan, p.Email)
	if err != nil {
		if b := billingError(err); b != err {
			return b
		}
		return &apiError{http.StatusBadGateway, "stripe_error", err.Error()}
	}
	s.audit(r, p, "billing.checkout_started", "organization", p.OrgID, "success", map[string]any{"plan": in.Plan})
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
	return nil
}

func (s *Server) billingPortal(w http.ResponseWriter, r *http.Request, p *store.Principal) error {
	if err := s.requireBilling(); err != nil {
		return err
	}
	url, err := s.Billing.Portal(r.Context(), p.OrgID)
	if err != nil {
		if b := billingError(err); b != err {
			return b
		}
		return &apiError{http.StatusBadGateway, "stripe_error", err.Error()}
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
	return nil
}

// billingWebhook receives Stripe events. It is public; the Stripe-Signature
// header must verify against the webhook secret within five minutes.
func (s *Server) billingWebhook(w http.ResponseWriter, r *http.Request, _ *store.Principal) error {
	if s.Billing == nil {
		return store.ErrNotFound
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		return err
	}
	if len(body) > 1<<20 {
		return &apiError{http.StatusRequestEntityTooLarge, "too_large", "payload too large"}
	}
	result, err := s.Billing.HandleWebhook(r.Context(), body, r.Header.Get("Stripe-Signature"))
	if errors.Is(err, billing.ErrSignature) {
		s.Log.Warn("Stripe webhook with an invalid signature", "remote", s.clientIP(r))
		return &apiError{http.StatusBadRequest, "invalid_signature", "invalid signature"}
	}
	if err != nil {
		s.Log.Error("Stripe webhook failed", "error", err.Error())
		return err
	}
	s.Log.Info("Stripe webhook", "result", result)
	writeJSON(w, http.StatusOK, map[string]string{"status": result})
	return nil
}
