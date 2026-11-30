package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ammarkarimi/usie/internal/billing"
)

const (
	testStripeKey     = "sk_test_usie"
	testStripeWebhook = "whsec_usie"
)

// fakeStripe implements the Stripe endpoints USIE calls and checks the key.
type fakeStripe struct {
	mu        sync.Mutex
	checkouts []url.Values
	portals   []url.Values
	// subscriptions are what GET /v1/subscriptions/{id} returns.
	subscriptions map[string]map[string]any
	failNextGet   bool
}

func (f *fakeStripe) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+testStripeKey {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"message":"Invalid API Key provided"}}`)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/v1/checkout/sessions":
			r.ParseForm() //nolint:errcheck
			f.checkouts = append(f.checkouts, r.PostForm)
			fmt.Fprintf(w, `{"id":"cs_%d","url":"https://checkout.stripe.test/c/%d"}`, len(f.checkouts), len(f.checkouts))
		case r.Method == "POST" && r.URL.Path == "/v1/billing_portal/sessions":
			r.ParseForm() //nolint:errcheck
			f.portals = append(f.portals, r.PostForm)
			fmt.Fprint(w, `{"id":"bps_1","url":"https://billing.stripe.test/p/1"}`)
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/subscriptions/"):
			if f.failNextGet {
				f.failNextGet = false
				w.WriteHeader(500)
				fmt.Fprint(w, `{"error":{"message":"temporary failure"}}`)
				return
			}
			sub, ok := f.subscriptions[strings.TrimPrefix(r.URL.Path, "/v1/subscriptions/")]
			if !ok {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":{"message":"No such subscription"}}`)
				return
			}
			json.NewEncoder(w).Encode(sub) //nolint:errcheck
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error":{"message":"unknown endpoint"}}`)
		}
	})
}

func subscription(id, customer, org, status, price string, periodEnd int64) map[string]any {
	return map[string]any{
		"id": id, "object": "subscription", "customer": customer, "status": status, "cancel_at_period_end": false,
		"metadata": map[string]string{"organization_id": org},
		"items":    map[string]any{"data": []any{map[string]any{"current_period_end": periodEnd, "price": map[string]any{"id": price}}}},
	}
}

// postStripe sends a signed (or, with a wrong secret, badly signed) event.
func postStripe(t *testing.T, h *harness, secret string, event map[string]any) (int, map[string]any) {
	t.Helper()
	payload, _ := json.Marshal(event)
	ts := time.Now().Unix()
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.%s", ts, payload)
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/v1/billing/webhook", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(m.Sum(nil))))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	raw, _ := io.ReadAll(res.Body)
	json.Unmarshal(raw, &out) //nolint:errcheck
	return res.StatusCode, out
}

func TestBillingPlansCheckoutAndWebhooks(t *testing.T) {
	h := newHarness(t, "open")
	stripe := &fakeStripe{subscriptions: map[string]map[string]any{}}
	ss := httptest.NewServer(stripe.handler())
	t.Cleanup(ss.Close)
	h.api.Cfg.PublicURL = "https://usie.test"
	h.api.Billing = &billing.Service{
		Store: h.api.Store, Stripe: &billing.Stripe{SecretKey: testStripeKey, APIURL: ss.URL},
		WebhookSecret: testStripeWebhook, PublicURL: "https://usie.test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Prices: map[string]string{"team": "price_team", "business": ""},
	}

	owner := h.client()
	ownerEmail := uniq("owner")
	org := owner.register(ownerEmail, "Acme")["organization_id"].(string)

	b := owner.must(200, "GET", "/api/v1/billing", nil)
	plan := b["plan"].(map[string]any)
	if b["enabled"] != true || plan["id"] != "free" || len(b["plans"].([]any)) != 3 {
		t.Fatalf("billing: %v", b)
	}
	for _, p := range b["plans"].([]any) {
		p := p.(map[string]any)
		if want := p["id"] == "team"; p["price_configured"] != want {
			t.Errorf("plan %v price_configured %v", p["id"], p["price_configured"])
		}
	}
	if u := b["usage"].(map[string]any); u["members"] != 1.0 || u["repositories"] != 0.0 {
		t.Fatalf("usage: %v", u)
	}

	// Free: three repositories.
	newRepo := func(name string) (int, map[string]any) {
		dir := filepath.Join(h.root, name)
		os.MkdirAll(dir, 0o755)                                            //nolint:errcheck
		os.WriteFile(filepath.Join(dir, "a.py"), []byte("x = 1\n"), 0o644) //nolint:errcheck
		return owner.do("POST", "/api/v1/repositories", map[string]string{"name": name, "source_kind": "local", "source_location": dir})
	}
	var firstRepo string
	for i := range 3 {
		status, out := newRepo(fmt.Sprintf("r%d", i))
		if status != 201 {
			t.Fatalf("repository %d: %d %v", i, status, out)
		}
		if i == 0 {
			firstRepo = out["id"].(string)
		}
	}
	if status, out := newRepo("r3"); status != 402 || errCode(out) != "plan_limit" || !strings.Contains(fmt.Sprint(out), "Free plan allows 3 repositories") {
		t.Fatalf("fourth repository on Free: %d %v", status, out)
	}

	// Free: three members, open invitations included.
	owner.must(201, "POST", "/api/v1/invitations", map[string]string{"email": uniq("a"), "role": "member"})
	inv := owner.must(201, "POST", "/api/v1/invitations", map[string]string{"email": uniq("b"), "role": "viewer"})
	if status, out := owner.do("POST", "/api/v1/invitations", map[string]string{"email": uniq("c"), "role": "member"}); status != 402 || errCode(out) != "plan_limit" {
		t.Fatalf("fourth seat on Free: %d %v", status, out)
	}

	// Free: no pull request checks.
	settings := map[string]any{"analysis_schedule": "none", "analyze_on_push": true, "pull_request_checks": true}
	if status, out := owner.do("PATCH", "/api/v1/repositories/"+firstRepo+"/settings", settings); status != 402 || errCode(out) != "plan_limit" {
		t.Fatalf("pull request checks on Free: %d %v", status, out)
	}

	// Only owners manage billing.
	viewer := h.client()
	viewer.adopt(viewer.must(200, "POST", "/api/v1/invitations/accept", map[string]string{"token": linkToken(t, inv["accept_path"].(string)), "password": "correct horse battery", "display_name": "V"}))
	if status, _ := viewer.do("POST", "/api/v1/billing/checkout", map[string]string{"plan": "team"}); status != 403 {
		t.Fatalf("viewer started checkout: %d", status)
	}
	viewer.must(200, "GET", "/api/v1/billing", nil)

	// Checkout.
	if status, _ := owner.do("POST", "/api/v1/billing/checkout", map[string]string{"plan": "business"}); status != 400 {
		t.Fatalf("checkout of a plan without a price: %d", status)
	}
	if status, _ := owner.do("POST", "/api/v1/billing/checkout", map[string]string{"plan": "free"}); status != 400 {
		t.Fatalf("checkout of free: %d", status)
	}
	if status, out := owner.do("POST", "/api/v1/billing/portal", nil); status != 409 || errCode(out) != "no_customer" {
		t.Fatalf("portal before checkout: %d %v", status, out)
	}
	co := owner.must(200, "POST", "/api/v1/billing/checkout", map[string]string{"plan": "team"})
	if co["url"] != "https://checkout.stripe.test/c/1" {
		t.Fatalf("checkout: %v", co)
	}
	form := stripe.checkouts[0]
	if form.Get("mode") != "subscription" || form.Get("line_items[0][price]") != "price_team" || form.Get("client_reference_id") != org ||
		form.Get("subscription_data[metadata][organization_id]") != org || form.Get("customer_email") != ownerEmail ||
		form.Get("success_url") != "https://usie.test/settings?tab=billing&checkout=success" {
		t.Fatalf("checkout form: %v", form)
	}

	// Webhooks: signatures are required.
	completed := map[string]any{"id": "evt_1", "type": "checkout.session.completed", "data": map[string]any{"object": map[string]any{
		"client_reference_id": org, "customer": "cus_1", "subscription": "sub_1"}}}
	if status, out := postStripe(t, h, "whsec_wrong", completed); status != 400 || errCode(out) != "invalid_signature" {
		t.Fatalf("bad signature: %d %v", status, out)
	}
	if status, out := postStripe(t, h, testStripeWebhook, completed); status != 200 || out["status"] != "customer linked" {
		t.Fatalf("checkout completed: %d %v", status, out)
	}
	if _, out := postStripe(t, h, testStripeWebhook, completed); out["status"] != "duplicate event" {
		t.Fatalf("duplicate: %v", out)
	}

	// The event carries an old state; the current subscription is applied.
	end := time.Now().Add(30 * 24 * time.Hour).Unix()
	stripe.mu.Lock()
	stripe.subscriptions["sub_1"] = subscription("sub_1", "cus_1", org, "active", "price_team", end)
	stripe.failNextGet = true
	stripe.mu.Unlock()
	updated := map[string]any{"id": "evt_2", "type": "customer.subscription.updated", "data": map[string]any{
		"object": subscription("sub_1", "cus_1", org, "incomplete", "price_team", 0)}}
	if status, _ := postStripe(t, h, testStripeWebhook, updated); status != 500 {
		t.Fatalf("event with Stripe unavailable: %d", status)
	}
	// Stripe retries the failed event; it is processed, not dropped.
	if status, out := postStripe(t, h, testStripeWebhook, updated); status != 200 || out["status"] != "plan team" {
		t.Fatalf("retried event: %d %v", status, out)
	}
	b = owner.must(200, "GET", "/api/v1/billing", nil)
	sub := b["subscription"].(map[string]any)
	if b["plan"].(map[string]any)["id"] != "team" || sub["status"] != "active" || sub["current_period_end"] == nil || sub["customer_id"] != nil {
		t.Fatalf("after subscription: %v", b)
	}

	audit := owner.must(200, "GET", "/api/v1/audit-events", nil)["events"].([]any)
	found := false
	for _, e := range audit {
		e := e.(map[string]any)
		if e["action"] == "billing.subscription_changed" && e["actor_kind"] == "stripe" && e["detail"].(map[string]any)["plan"] == "team" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no audit event for the plan change: %v", audit)
	}

	// Team limits apply now.
	if status, out := newRepo("r3"); status != 201 {
		t.Fatalf("fourth repository on Team: %d %v", status, out)
	}
	owner.must(201, "POST", "/api/v1/invitations", map[string]string{"email": uniq("c"), "role": "member"})
	owner.must(200, "PATCH", "/api/v1/repositories/"+firstRepo+"/settings", settings)
	if status, out := owner.do("POST", "/api/v1/billing/checkout", map[string]string{"plan": "team"}); status != 409 || errCode(out) != "has_subscription" {
		t.Fatalf("second checkout: %d %v", status, out)
	}
	if p := owner.must(200, "POST", "/api/v1/billing/portal", nil); p["url"] != "https://billing.stripe.test/p/1" ||
		stripe.portals[0].Get("customer") != "cus_1" || stripe.portals[0].Get("return_url") != "https://usie.test/settings?tab=billing" {
		t.Fatalf("portal: %v %v", p, stripe.portals)
	}
	if budget, err := h.api.Billing.AIBudget(t.Context(), org); err != nil || budget != 1_000_000 {
		t.Fatalf("team AI budget: %d %v", budget, err)
	}

	// Unknown customers are ignored; cancellation returns to Free.
	if _, out := postStripe(t, h, testStripeWebhook, map[string]any{"id": "evt_3", "type": "customer.subscription.deleted", "data": map[string]any{
		"object": subscription("sub_x", "cus_unknown", "", "canceled", "price_team", 0)}}); out["status"] != "ignored: unknown customer" {
		t.Fatalf("unknown customer: %v", out)
	}
	if _, out := postStripe(t, h, testStripeWebhook, map[string]any{"id": "evt_4", "type": "customer.subscription.deleted", "data": map[string]any{
		"object": subscription("sub_1", "cus_1", "", "canceled", "price_team", end)}}); out["status"] != "plan free" {
		t.Fatalf("deleted: %v", out)
	}
	if status, _ := newRepo("r4"); status != 402 {
		t.Fatalf("repository after cancellation: %d", status)
	}
	// After cancellation a new checkout reuses the Stripe customer.
	owner.must(200, "POST", "/api/v1/billing/checkout", map[string]string{"plan": "team"})
	if f := stripe.checkouts[1]; f.Get("customer") != "cus_1" || f.Get("customer_email") != "" {
		t.Fatalf("second checkout form: %v", f)
	}
}

func TestBillingDisabled(t *testing.T) {
	h := newHarness(t, "open")
	owner := h.client()
	owner.register(uniq("o"), "Solo")
	b := owner.must(200, "GET", "/api/v1/billing", nil)
	if b["enabled"] != false || b["plan"].(map[string]any)["id"] != "self_hosted" {
		t.Fatalf("billing disabled: %v", b)
	}
	if status, out := owner.do("POST", "/api/v1/billing/checkout", map[string]string{"plan": "team"}); status != 503 || errCode(out) != "billing_disabled" {
		t.Fatalf("checkout without billing: %d %v", status, out)
	}
	if status, _ := postStripe(t, h, "x", map[string]any{"id": "evt_1", "type": "x"}); status != 404 {
		t.Fatalf("webhook without billing: %d", status)
	}
}
