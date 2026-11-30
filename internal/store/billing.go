package store

import (
	"context"
	"time"
)

// Billing is an organization's subscription state.
type Billing struct {
	Plan              string     `json:"plan"`
	CustomerID        string     `json:"-"`
	SubscriptionID    string     `json:"-"`
	Status            string     `json:"status"`
	CurrentPeriodEnd  *time.Time `json:"current_period_end"`
	CancelAtPeriodEnd bool       `json:"cancel_at_period_end"`
}

func (s *Store) OrgBilling(ctx context.Context, orgID string) (Billing, error) {
	var b Billing
	var customer, sub *string
	err := s.Pool.QueryRow(ctx, `SELECT plan, stripe_customer_id, stripe_subscription_id, subscription_status, current_period_end, cancel_at_period_end
		FROM organizations WHERE id = $1`, orgID).Scan(&b.Plan, &customer, &sub, &b.Status, &b.CurrentPeriodEnd, &b.CancelAtPeriodEnd)
	if customer != nil {
		b.CustomerID = *customer
	}
	if sub != nil {
		b.SubscriptionID = *sub
	}
	return b, mapErr(err)
}

// SetStripeCustomer records the Stripe customer (and subscription) of an
// organization after checkout.
func (s *Store) SetStripeCustomer(ctx context.Context, orgID, customerID, subscriptionID string) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE organizations SET stripe_customer_id = $2,
		stripe_subscription_id = coalesce(nullif($3, ''), stripe_subscription_id) WHERE id = $1`, orgID, customerID, subscriptionID)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return mapErr(err)
}

// OrgByStripeCustomer returns the organization of a Stripe customer.
func (s *Store) OrgByStripeCustomer(ctx context.Context, customerID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT id FROM organizations WHERE stripe_customer_id = $1`, customerID).Scan(&id)
	return id, mapErr(err)
}

// UpdateSubscription applies a subscription's state to an organization.
func (s *Store) UpdateSubscription(ctx context.Context, orgID, plan, customerID, subscriptionID, status string, periodEnd *time.Time, cancelAtEnd bool) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE organizations SET plan = $2, stripe_customer_id = coalesce(nullif($3, ''), stripe_customer_id),
		stripe_subscription_id = $4, subscription_status = $5, current_period_end = $6, cancel_at_period_end = $7 WHERE id = $1`,
		orgID, plan, customerID, subscriptionID, status, periodEnd, cancelAtEnd)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return mapErr(err)
}

// RecordStripeEvent returns false for an event processed before.
func (s *Store) RecordStripeEvent(ctx context.Context, id, typ string) (bool, error) {
	tag, err := s.Pool.Exec(ctx, `INSERT INTO stripe_events (id, type) VALUES ($1, $2) ON CONFLICT DO NOTHING`, id, typ)
	if err != nil {
		return false, err
	}
	_, _ = s.Pool.Exec(ctx, `DELETE FROM stripe_events WHERE received_at < now() - interval '30 days'`)
	return tag.RowsAffected() == 1, nil
}

// ForgetStripeEvent removes an event whose processing failed, so that
// Stripe's retry is processed again.
func (s *Store) ForgetStripeEvent(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `DELETE FROM stripe_events WHERE id = $1`, id)
	return err
}

// Usage counts what plan limits apply to.
type Usage struct {
	Members         int `json:"members"`
	OpenInvitations int `json:"open_invitations"`
	Repositories    int `json:"repositories"`
}

func (s *Store) OrgUsage(ctx context.Context, orgID string) (Usage, error) {
	var u Usage
	err := s.Pool.QueryRow(ctx, `SELECT
			(SELECT count(*) FROM memberships WHERE organization_id = $1),
			(SELECT count(*) FROM invitations WHERE organization_id = $1 AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now()),
			(SELECT count(*) FROM repositories WHERE organization_id = $1)`, orgID).Scan(&u.Members, &u.OpenInvitations, &u.Repositories)
	return u, err
}
