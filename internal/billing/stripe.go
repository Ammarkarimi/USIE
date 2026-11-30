package billing

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Stripe is a minimal client of the Stripe API (form-encoded requests).
type Stripe struct {
	SecretKey string
	APIURL    string // default https://api.stripe.com
	HTTP      *http.Client
}

func (s *Stripe) post(ctx context.Context, path string, form url.Values, out any) error {
	return s.request(ctx, http.MethodPost, path, form, out)
}

func (s *Stripe) request(ctx context.Context, method, path string, form url.Values, out any) error {
	base := s.APIURL
	if base == "" {
		base = "https://api.stripe.com"
	}
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.SecretKey)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	hc := s.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	res, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("stripe: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if err != nil {
		return err
	}
	if res.StatusCode >= 300 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("stripe answered %s: %s", res.Status, e.Error.Message)
	}
	return json.Unmarshal(raw, out)
}

// CheckoutInput describes a subscription checkout.
type CheckoutInput struct {
	OrgID, PriceID, CustomerID, Email, SuccessURL, CancelURL string
}

// CreateCheckoutSession returns the URL of a Stripe Checkout page for a
// subscription. The organization id travels as client_reference_id and as
// metadata of the session and the subscription.
func (s *Stripe) CreateCheckoutSession(ctx context.Context, in CheckoutInput) (string, error) {
	form := url.Values{
		"mode":                      {"subscription"},
		"line_items[0][price]":      {in.PriceID},
		"line_items[0][quantity]":   {"1"},
		"success_url":               {in.SuccessURL},
		"cancel_url":                {in.CancelURL},
		"client_reference_id":       {in.OrgID},
		"metadata[organization_id]": {in.OrgID},
		"subscription_data[metadata][organization_id]": {in.OrgID},
		"allow_promotion_codes":                        {"true"},
	}
	if in.CustomerID != "" {
		form.Set("customer", in.CustomerID)
	} else if in.Email != "" {
		form.Set("customer_email", in.Email)
	}
	var out struct {
		URL string `json:"url"`
	}
	if err := s.post(ctx, "/v1/checkout/sessions", form, &out); err != nil {
		return "", err
	}
	return out.URL, nil
}

// GetSubscription returns the current state of a subscription.
func (s *Stripe) GetSubscription(ctx context.Context, id string) (subscriptionObject, error) {
	var out subscriptionObject
	err := s.request(ctx, http.MethodGet, "/v1/subscriptions/"+url.PathEscape(id), nil, &out)
	return out, err
}

// CreatePortalSession returns the URL of the Stripe customer portal.
func (s *Stripe) CreatePortalSession(ctx context.Context, customerID, returnURL string) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := s.post(ctx, "/v1/billing_portal/sessions", url.Values{"customer": {customerID}, "return_url": {returnURL}}, &out); err != nil {
		return "", err
	}
	return out.URL, nil
}

// ErrSignature is returned for webhooks with an invalid or stale signature.
var ErrSignature = errors.New("billing: invalid Stripe signature")

// VerifySignature checks a Stripe-Signature header ("t=...,v1=...") over the
// raw payload, and rejects timestamps further than tolerance from now.
func VerifySignature(payload []byte, header, secret string, now time.Time, tolerance time.Duration) error {
	var ts int64
	var sigs [][]byte
	for _, part := range strings.Split(header, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case "t":
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				return ErrSignature
			}
			ts = n
		case "v1":
			if b, err := hex.DecodeString(v); err == nil {
				sigs = append(sigs, b)
			}
		}
	}
	if ts == 0 || len(sigs) == 0 {
		return ErrSignature
	}
	if d := now.Sub(time.Unix(ts, 0)); d > tolerance || d < -tolerance {
		return ErrSignature
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(ts, 10)))
	m.Write([]byte("."))
	m.Write(payload)
	want := m.Sum(nil)
	for _, s := range sigs {
		if hmac.Equal(s, want) {
			return nil
		}
	}
	return ErrSignature
}
