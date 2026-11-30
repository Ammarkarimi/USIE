package config

import (
	"strings"
	"testing"
)

func TestStripeSettings(t *testing.T) {
	full := map[string]string{
		"USIE_STRIPE_SECRET_KEY": "sk_test_x", "USIE_STRIPE_WEBHOOK_SECRET": "whsec_x",
		"USIE_STRIPE_PRICE_TEAM": "price_t", "USIE_PUBLIC_URL": "https://usie.test",
	}
	set := func(t *testing.T, vars map[string]string, drop string) {
		t.Setenv("USIE_DATABASE_URL", "postgres://x/y")
		for _, k := range []string{"USIE_STRIPE_SECRET_KEY", "USIE_STRIPE_WEBHOOK_SECRET", "USIE_STRIPE_PRICE_TEAM", "USIE_STRIPE_PRICE_BUSINESS", "USIE_PUBLIC_URL"} {
			t.Setenv(k, "")
		}
		for k, v := range vars {
			if k != drop {
				t.Setenv(k, v)
			}
		}
	}

	set(t, nil, "")
	if c, err := Load(); err != nil || c.BillingEnabled() {
		t.Fatalf("no Stripe settings: enabled=%v err=%v", c.BillingEnabled(), err)
	}
	set(t, full, "")
	if c, err := Load(); err != nil || !c.BillingEnabled() || c.StripeAPIURL != "https://api.stripe.com" {
		t.Fatalf("full Stripe settings: %+v %v", c.BillingEnabled(), err)
	}
	for drop := range full {
		set(t, full, drop)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "STRIPE") {
			t.Errorf("without %s: accepted (err %v)", drop, err)
		}
	}
}
