-- Subscription plans billed through Stripe. When billing is not configured
-- the plan is ignored and an installation has no plan limits.
ALTER TABLE organizations
    ADD COLUMN plan                 text NOT NULL DEFAULT 'free' CHECK (plan IN ('free', 'team', 'business')),
    ADD COLUMN stripe_customer_id   text UNIQUE,
    ADD COLUMN stripe_subscription_id text,
    ADD COLUMN subscription_status  text NOT NULL DEFAULT '',
    ADD COLUMN current_period_end   timestamptz,
    ADD COLUMN cancel_at_period_end boolean NOT NULL DEFAULT false;

-- Stripe events already processed (Stripe retries deliveries).
CREATE TABLE stripe_events (
    id           text PRIMARY KEY,
    type         text NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now()
);
