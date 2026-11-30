package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/ammarkarimi/usie/internal/store"
)

// Service applies plans to organizations. A nil *Service means billing is
// disabled: every check passes and the plan is SelfHosted.
type Service struct {
	Store         *store.Store
	Stripe        *Stripe
	WebhookSecret string
	// Prices maps plan ids (team, business) to Stripe price ids.
	Prices    map[string]string
	PublicURL string
	Log       *slog.Logger
}

// LimitError is returned when an action exceeds the plan.
type LimitError struct {
	Plan  Plan
	What  string
	Limit int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("The %s plan allows %d %s. An owner can upgrade in Settings → Billing.", e.Plan.Name, e.Limit, e.What)
}

// Plan returns an organization's plan and subscription state.
func (s *Service) Plan(ctx context.Context, orgID string) (Plan, store.Billing, error) {
	if s == nil {
		return SelfHosted, store.Billing{Plan: SelfHosted.ID}, nil
	}
	b, err := s.Store.OrgBilling(ctx, orgID)
	if err != nil {
		return Plan{}, b, err
	}
	p, ok := PlanByID(b.Plan)
	if !ok {
		p = Plans[0]
	}
	p.PriceConfigured = s.Prices[p.ID] != ""
	return p, b, nil
}

// CheckMembers fails when adding one more person would exceed the plan.
// With invitations, open invitations count as members.
func (s *Service) CheckMembers(ctx context.Context, orgID string, withInvitations bool) error {
	if s == nil {
		return nil
	}
	p, _, err := s.Plan(ctx, orgID)
	if err != nil || p.Members == 0 {
		return err
	}
	u, err := s.Store.OrgUsage(ctx, orgID)
	if err != nil {
		return err
	}
	n := u.Members
	if withInvitations {
		n += u.OpenInvitations
	}
	if n >= p.Members {
		return &LimitError{Plan: p, What: "members (open invitations included)", Limit: p.Members}
	}
	return nil
}

// CheckRepositories fails when one more repository would exceed the plan.
func (s *Service) CheckRepositories(ctx context.Context, orgID string) error {
	if s == nil {
		return nil
	}
	p, _, err := s.Plan(ctx, orgID)
	if err != nil || p.Repositories == 0 {
		return err
	}
	u, err := s.Store.OrgUsage(ctx, orgID)
	if err != nil {
		return err
	}
	if u.Repositories >= p.Repositories {
		return &LimitError{Plan: p, What: "repositories", Limit: p.Repositories}
	}
	return nil
}

// AIBudget is the plan's daily AI token budget; 0 means the plan sets none.
func (s *Service) AIBudget(ctx context.Context, orgID string) (int64, error) {
	if s == nil {
		return 0, nil
	}
	p, _, err := s.Plan(ctx, orgID)
	return p.AITokensPerDay, err
}

// PullRequestChecks reports whether the plan includes pull request checks.
func (s *Service) PullRequestChecks(ctx context.Context, orgID string) (bool, error) {
	if s == nil {
		return true, nil
	}
	p, _, err := s.Plan(ctx, orgID)
	return p.PullRequestChecks, err
}

// ErrNotSubscribable is returned for plans without a Stripe price.
var ErrNotSubscribable = errors.New("billing: this plan has no Stripe price configured")

// ErrHasSubscription is returned when checkout is started for an
// organization that already has a subscription.
var ErrHasSubscription = errors.New("billing: the organization already has a subscription; change it in the billing portal")

// Checkout returns the Stripe Checkout URL for a plan.
func (s *Service) Checkout(ctx context.Context, orgID, planID, email string) (string, error) {
	price := s.Prices[planID]
	if price == "" {
		return "", ErrNotSubscribable
	}
	_, b, err := s.Plan(ctx, orgID)
	if err != nil {
		return "", err
	}
	if b.SubscriptionID != "" && b.Status != "canceled" && b.Status != "incomplete_expired" {
		return "", ErrHasSubscription
	}
	base := strings.TrimRight(s.PublicURL, "/")
	return s.Stripe.CreateCheckoutSession(ctx, CheckoutInput{
		OrgID: orgID, PriceID: price, CustomerID: b.CustomerID, Email: email,
		SuccessURL: base + "/settings?tab=billing&checkout=success", CancelURL: base + "/settings?tab=billing&checkout=cancelled",
	})
}

// ErrNoCustomer is returned when the portal is requested before checkout.
var ErrNoCustomer = errors.New("billing: the organization has no Stripe customer yet")

// Portal returns the Stripe customer portal URL.
func (s *Service) Portal(ctx context.Context, orgID string) (string, error) {
	_, b, err := s.Plan(ctx, orgID)
	if err != nil {
		return "", err
	}
	if b.CustomerID == "" {
		return "", ErrNoCustomer
	}
	return s.Stripe.CreatePortalSession(ctx, b.CustomerID, strings.TrimRight(s.PublicURL, "/")+"/settings?tab=billing")
}

type stripeEvent struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object json.RawMessage `json:"object"`
	} `json:"data"`
}

type subscriptionObject struct {
	ID                string            `json:"id"`
	Customer          string            `json:"customer"`
	Status            string            `json:"status"`
	CancelAtPeriodEnd bool              `json:"cancel_at_period_end"`
	CurrentPeriodEnd  int64             `json:"current_period_end"`
	Metadata          map[string]string `json:"metadata"`
	Items             struct {
		Data []struct {
			CurrentPeriodEnd int64 `json:"current_period_end"`
			Price            struct {
				ID string `json:"id"`
			} `json:"price"`
		} `json:"data"`
	} `json:"items"`
}

// HandleWebhook verifies and applies a Stripe event. It returns what it did.
func (s *Service) HandleWebhook(ctx context.Context, payload []byte, signature string) (string, error) {
	if err := VerifySignature(payload, signature, s.WebhookSecret, time.Now(), 5*time.Minute); err != nil {
		return "", err
	}
	var ev stripeEvent
	if err := json.Unmarshal(payload, &ev); err != nil || ev.ID == "" {
		return "", errors.New("billing: unreadable event")
	}
	fresh, err := s.Store.RecordStripeEvent(ctx, ev.ID, ev.Type)
	if err != nil {
		return "", err
	}
	if !fresh {
		return "duplicate event", nil
	}
	result, err := s.apply(ctx, ev)
	if err != nil {
		if ferr := s.Store.ForgetStripeEvent(context.WithoutCancel(ctx), ev.ID); ferr != nil && s.Log != nil {
			s.Log.Warn("could not forget a failed Stripe event", "event", ev.ID, "error", ferr.Error())
		}
		return "", err
	}
	return result, nil
}

// apply applies one verified, first-seen event.
func (s *Service) apply(ctx context.Context, ev stripeEvent) (string, error) {
	switch ev.Type {
	case "checkout.session.completed":
		var o struct {
			ClientReferenceID string            `json:"client_reference_id"`
			Customer          string            `json:"customer"`
			Subscription      string            `json:"subscription"`
			Metadata          map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(ev.Data.Object, &o); err != nil {
			return "", err
		}
		org := o.ClientReferenceID
		if org == "" {
			org = o.Metadata["organization_id"]
		}
		if !store.ValidID(org) || o.Customer == "" {
			return "ignored: no organization", nil
		}
		if err := s.Store.SetStripeCustomer(ctx, org, o.Customer, o.Subscription); err != nil {
			return "", err
		}
		return "customer linked", nil
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted":
		var o subscriptionObject
		if err := json.Unmarshal(ev.Data.Object, &o); err != nil {
			return "", err
		}
		if ev.Type != "customer.subscription.deleted" && o.ID != "" {
			// Events can arrive out of order: apply the subscription as it
			// is now, not as it was when the event was created.
			current, err := s.Stripe.GetSubscription(ctx, o.ID)
			if err != nil {
				return "", err
			}
			o = current
		}
		org := o.Metadata["organization_id"]
		if !store.ValidID(org) {
			found, err := s.Store.OrgByStripeCustomer(ctx, o.Customer)
			if errors.Is(err, store.ErrNotFound) {
				return "ignored: unknown customer", nil
			}
			if err != nil {
				return "", err
			}
			org = found
		}
		plan, periodEnd := s.planOf(o), o.CurrentPeriodEnd
		if periodEnd == 0 && len(o.Items.Data) > 0 {
			periodEnd = o.Items.Data[0].CurrentPeriodEnd
		}
		var end *time.Time
		if periodEnd > 0 {
			t := time.Unix(periodEnd, 0).UTC()
			end = &t
		}
		if ev.Type == "customer.subscription.deleted" {
			plan, o.Status = "free", "canceled"
		}
		before, err := s.Store.OrgBilling(ctx, org)
		if err != nil {
			return "", err
		}
		if err := s.Store.UpdateSubscription(ctx, org, plan, o.Customer, o.ID, o.Status, end, o.CancelAtPeriodEnd); err != nil {
			return "", err
		}
		if before.Plan != plan || before.Status != o.Status {
			if err := s.Store.Audit(ctx, store.AuditEvent{OrgID: org, ActorKind: "stripe", Action: "billing.subscription_changed",
				TargetType: "organization", TargetID: org, RequestID: ev.ID,
				Detail: map[string]any{"from_plan": before.Plan, "plan": plan, "status": o.Status, "event": ev.Type}}); err != nil && s.Log != nil {
				s.Log.Error("audit write failed", "action", "billing.subscription_changed", "error", err.Error())
			}
		}
		if s.Log != nil {
			s.Log.Info("subscription updated", "organization_id", org, "plan", plan, "status", o.Status)
		}
		return "plan " + plan, nil
	}
	return "ignored", nil
}

// planOf maps a subscription to a plan: its price decides while the
// subscription is usable; otherwise the organization is on Free.
func (s *Service) planOf(o subscriptionObject) string {
	switch o.Status {
	case "active", "trialing", "past_due":
		// past_due keeps the plan while Stripe retries the payment.
	default:
		return "free"
	}
	for _, item := range o.Items.Data {
		for plan, price := range s.Prices {
			if price != "" && item.Price.ID == price {
				return plan
			}
		}
	}
	return "free"
}
