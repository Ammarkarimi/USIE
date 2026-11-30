package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"
	"time"
)

func sign(payload []byte, secret string, ts int64) string {
	m := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(m, "%d.%s", ts, payload)
	return hex.EncodeToString(m.Sum(nil))
}

func TestVerifySignature(t *testing.T) {
	payload := []byte(`{"id":"evt_1"}`)
	now := time.Unix(1_800_000_000, 0)
	ts := now.Unix()
	good := sign(payload, "whsec_a", ts)
	cases := []struct {
		name, header string
		ok           bool
	}{
		{"valid", fmt.Sprintf("t=%d,v1=%s", ts, good), true},
		{"one of several v1 signatures", fmt.Sprintf("t=%d,v1=%s,v1=%s,v0=abc", ts, sign(payload, "old", ts), good), true},
		{"wrong secret", fmt.Sprintf("t=%d,v1=%s", ts, sign(payload, "whsec_b", ts)), false},
		{"other payload", fmt.Sprintf("t=%d,v1=%s", ts, sign([]byte(`{"id":"evt_2"}`), "whsec_a", ts)), false},
		{"timestamp swapped", fmt.Sprintf("t=%d,v1=%s", ts+1, good), false},
		{"too old", fmt.Sprintf("t=%d,v1=%s", ts-301, sign(payload, "whsec_a", ts-301)), false},
		{"in the future", fmt.Sprintf("t=%d,v1=%s", ts+301, sign(payload, "whsec_a", ts+301)), false},
		{"no timestamp", "v1=" + good, false},
		{"no signature", fmt.Sprintf("t=%d", ts), false},
		{"empty", "", false},
		{"garbage", "t=abc,v1=zz", false},
	}
	for _, c := range cases {
		err := VerifySignature(payload, c.header, "whsec_a", now, 5*time.Minute)
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.ok && !errors.Is(err, ErrSignature) {
			t.Errorf("%s: accepted (err %v)", c.name, err)
		}
	}
}

func TestPlanOf(t *testing.T) {
	s := &Service{Prices: map[string]string{"team": "price_team", "business": "price_biz"}}
	sub := func(status, price string) subscriptionObject {
		var o subscriptionObject
		o.Status = status
		o.Items.Data = append(o.Items.Data, struct {
			CurrentPeriodEnd int64 `json:"current_period_end"`
			Price            struct {
				ID string `json:"id"`
			} `json:"price"`
		}{})
		o.Items.Data[0].Price.ID = price
		return o
	}
	for _, c := range []struct{ status, price, want string }{
		{"active", "price_team", "team"},
		{"trialing", "price_biz", "business"},
		{"past_due", "price_team", "team"},
		{"unpaid", "price_team", "free"},
		{"canceled", "price_biz", "free"},
		{"incomplete", "price_team", "free"},
		{"active", "price_unknown", "free"},
	} {
		if got := s.planOf(sub(c.status, c.price)); got != c.want {
			t.Errorf("%s %s: %s, want %s", c.status, c.price, got, c.want)
		}
	}
}

func TestNilServiceHasNoLimits(t *testing.T) {
	var s *Service
	p, _, err := s.Plan(t.Context(), "x")
	if err != nil || p.ID != "self_hosted" {
		t.Fatal(p, err)
	}
	if s.CheckMembers(t.Context(), "x", true) != nil || s.CheckRepositories(t.Context(), "x") != nil {
		t.Fatal("limits applied without billing")
	}
	if ok, _ := s.PullRequestChecks(t.Context(), "x"); !ok {
		t.Fatal("pull request checks refused without billing")
	}
	if b, _ := s.AIBudget(t.Context(), "x"); b != 0 {
		t.Fatal("AI budget set without billing")
	}
}
