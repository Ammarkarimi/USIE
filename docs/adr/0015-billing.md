# 0015 — Subscription plans with Stripe, enforced by the API

Status: accepted

## Context

Selling USIE as a hosted service needs plans with limits and a way to pay.
Self-hosted installations must keep working with no limits and no payment
provider.

## Decision

- **Billing is optional.** It is enabled only when `USIE_STRIPE_SECRET_KEY`,
  `USIE_STRIPE_WEBHOOK_SECRET`, at least one price and `USIE_PUBLIC_URL` are
  set; a partial configuration is a startup error. Without it the plan is
  `self_hosted` and no limit is checked (the API's `billing.Service` is nil
  and every check passes).
- **Three plans in code.** Free (3 members, 3 repositories, 50k AI tokens
  per day, no pull request checks), Team (25, 50, 1M, checks) and Business
  (unlimited members, 500 repositories, 5M, checks). Limits live in
  `internal/billing/plans.go`; prices live in Stripe and are referenced by
  price id (`USIE_STRIPE_PRICE_TEAM`, `USIE_STRIPE_PRICE_BUSINESS`). A plan
  without a price cannot be subscribed to.
- **Limits are checked where the action happens**, so they cannot be
  bypassed through the SDK or tokens: adding a repository; inviting someone
  (open invitations count as members); accepting an invitation; turning on
  pull request checks. GitHub pull request events of an organization whose
  plan lacks checks are ignored. The AI token budget is the lower of the
  installation budget and the plan's. Over a limit the API answers 402 with
  code `plan_limit` and says what the plan allows. Existing data is never
  removed when an organization moves to a smaller plan; only new additions
  are refused.
- **Stripe Checkout and the customer portal**, not card forms in USIE. USIE
  never sees card data. Only owners start a checkout or open the portal.
  The organization id travels as the checkout's `client_reference_id` and
  as subscription metadata.
- **The plan changes only on a verified webhook.** The webhook checks the
  `Stripe-Signature` HMAC over the raw body, made within five minutes, and
  applies each event once. For subscription created and updated events it
  fetches the subscription from Stripe and applies its current state, so
  events arriving out of order cannot apply a stale plan. Active, trialing
  and past-due subscriptions get the plan of their price; anything else,
  and a deleted subscription, means Free. An event whose processing fails
  is forgotten so that Stripe's retry is processed (the same applies to
  GitHub deliveries).

## Consequences

- Returning from Checkout does not change the plan by itself; the page says
  the change follows Stripe's confirmation, usually within a minute.
- Plan limits are code; changing them is a release. Prices can change in
  Stripe without one.
- No usage-based billing: AI usage is capped per day, not metered.
