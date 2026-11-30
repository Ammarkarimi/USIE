// Package billing defines subscription plans, enforces their limits, and
// talks to Stripe (Checkout, the customer portal and signed webhooks).
//
// Billing is optional. Without Stripe settings an installation has no plan
// limits ("self_hosted"); limits apply only where billing is enabled.
package billing

// Plan is a subscription plan. A zero limit means unlimited.
type Plan struct {
	ID                string `json:"id"`
	Name              string `json:"name"`
	Description       string `json:"description"`
	Members           int    `json:"members"`
	Repositories      int    `json:"repositories"`
	AITokensPerDay    int64  `json:"ai_tokens_per_day"`
	PullRequestChecks bool   `json:"pull_request_checks"`
	// PriceConfigured reports whether a Stripe price is set for the plan.
	PriceConfigured bool `json:"price_configured"`
}

// Plans in order. The prices themselves live in Stripe.
var Plans = []Plan{
	{ID: "free", Name: "Free", Description: "For trying USIE on a few repositories.",
		Members: 3, Repositories: 3, AITokensPerDay: 50_000, PullRequestChecks: false},
	{ID: "team", Name: "Team", Description: "For a team working in pull requests.",
		Members: 25, Repositories: 50, AITokensPerDay: 1_000_000, PullRequestChecks: true},
	{ID: "business", Name: "Business", Description: "For several teams.",
		Members: 0, Repositories: 500, AITokensPerDay: 5_000_000, PullRequestChecks: true},
}

// SelfHosted applies when billing is not configured: no plan limits.
var SelfHosted = Plan{ID: "self_hosted", Name: "Self-hosted", Description: "Billing is not enabled on this installation; plan limits do not apply.", PullRequestChecks: true}

func PlanByID(id string) (Plan, bool) {
	for _, p := range Plans {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}
