package everyapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// ErrRateLimited is EveryAPI answering 429 to GET /api/kando/plus: the key asked too often, and the app waits before it asks again.
var ErrRateLimited = errors.New("everyapi: asked for Kando Plus too often")

// ErrNoKey is FetchPlusWith's key func giving no key: there is no EveryAPI key to ask for Kando Plus with.
var ErrNoKey = errors.New("everyapi: no key to ask for Kando Plus with")

// Plus is the account's Kando Plus as GET /api/kando/plus says for its key. An account without it is Active false with zeros; Offer and ManageURL are nil and "" until EveryAPI answers them (they may be null, or missing from an older server).
type Plus struct {
	Active   bool
	PlanName string
	// RenewsAt is when an auto-renewing subscription renews, zero when it will not. ExpiresAt is the end of the current term, or, once it ended, of the last one; GraceUntil when the 7 days after it, in which the hosted relay only reads, lists and deletes, end; DeleteAt when EveryAPI deletes what the hosted relay keeps after that. Each is zero when EveryAPI does not say.
	RenewsAt, ExpiresAt, GraceUntil, DeleteAt time.Time
	// AIAllowance is the month's AI allowance, Relay the hosted relay's storage.
	AIAllowance Allowance
	Relay       Usage
	// Offer is the plan this account can buy, nil when there is none to show.
	Offer *Offer
	// ManageURL is the dashboard's page where the subscription is managed, "" when EveryAPI gives none.
	ManageURL string
}

// Grace reports whether Plus ended and the grace after it still runs at now.
func (p Plus) Grace(now time.Time) bool {
	return !p.Active && !p.GraceUntil.IsZero() && now.Before(p.GraceUntil)
}

// RelayFull reports whether the hosted relay's storage is full: what it uses reached its quota.
func (p Plus) RelayFull() bool {
	return p.Relay.QuotaBytes > 0 && p.Relay.UsedBytes >= p.Relay.QuotaBytes
}

// Allowance is the subscription's AI allowance in EveryAPI's quota units, QuotaPerUnit of which make one US dollar: this period's total, with what rolled over from the last one, what is used, and the rolled-over part. A Total of 0 is an unlimited allowance.
type Allowance struct {
	Total, Used, Rollover int64
	QuotaPerUnit          float64
}

// USD is v quota units in US dollars, at the server's rate, or DefaultQuotaPerUnit when it did not say.
func (a Allowance) USD(v int64) float64 {
	per := a.QuotaPerUnit
	if per <= 0 {
		per = DefaultQuotaPerUnit
	}
	return float64(v) / per
}

// Unlimited reports whether the allowance has no limit.
func (a Allowance) Unlimited() bool { return a.Total == 0 }

// Exhausted reports whether the allowance is used up.
func (a Allowance) Exhausted() bool { return a.Total > 0 && a.Used >= a.Total }

// Usage is the hosted relay's storage: its quota and what it uses, in bytes.
type Usage struct {
	QuotaBytes int64 `json:"quota_bytes"`
	UsedBytes  int64 `json:"used_bytes"`
}

// Offer is the Kando Plus plan EveryAPI offers this account, with what the law asks to be shown before buying. The price fields are nil until EveryAPI computes them for the buyer's region; the links are the dashboard's.
type Offer struct {
	PlanID          int64    `json:"plan_id"`
	PlanName        string   `json:"plan_name"`
	PriceDisplay    string   `json:"price_display"`
	PriceMinor      *int64   `json:"price_minor"`
	Currency        string   `json:"currency"`
	TaxIncluded     *bool    `json:"tax_included"`
	BillingPeriod   string   `json:"billing_period"`
	AllowanceUSD    *float64 `json:"allowance_usd"`
	RelayQuotaBytes int64    `json:"relay_quota_bytes"`
	// Rollover is how many periods an unused allowance carries over, 0 for none.
	Rollover     int    `json:"rollover"`
	LegalSeller  string `json:"legal_seller"`
	TermsURL     string `json:"terms_url"`
	TokushohoURL string `json:"tokushoho_url"`
	RefundURL    string `json:"refund_url"`
	PurchaseURL  string `json:"purchase_url"`
}

// plusReply is GET /api/kando/plus's answer as it comes. The offer is read apart (readOffer), so one whose shape this client does not know leaves the rest readable.
type plusReply struct {
	Active      bool     `json:"active"`
	PlanName    string   `json:"plan_name"`
	RenewsAt    unixTime `json:"renews_at"`
	ExpiresAt   unixTime `json:"expires_at"`
	GraceUntil  unixTime `json:"grace_until"`
	DeleteAt    unixTime `json:"delete_at"`
	AIAllowance struct {
		Total        int64   `json:"total"`
		Used         int64   `json:"used"`
		Rollover     int64   `json:"rollover"`
		QuotaPerUnit float64 `json:"quota_per_unit"`
	} `json:"ai_allowance"`
	Relay     Usage           `json:"relay"`
	Offer     json.RawMessage `json:"offer"`
	ManageURL *string         `json:"manage_url"`
}

// readOffer is the offer of raw, nil for none (absent or null) and for one that does not read, so a change in its shape on EveryAPI's side hides the offer rather than the account's Plus.
func readOffer(raw json.RawMessage) *Offer {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var o Offer
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil
	}
	return &o
}

// maxPlusReply is the most of an answer read: a few numbers, a plan and its links.
const maxPlusReply = 64 << 10

// FetchPlus asks EveryAPI, at cfg's API, for the Kando Plus of the account of key. A key EveryAPI refuses is ErrSignedOut, and asking too often ErrRateLimited; EveryAPI's own words, which may carry a price or a link, stay out of the errors.
func FetchPlus(ctx context.Context, cfg Config, key string) (Plus, error) {
	cfg = cfg.withDefaults()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.APIBase+"/api/kando/plus", nil)
	if err != nil {
		return Plus{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	res, err := cfg.Client.Do(req)
	if err != nil {
		return Plus{}, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusUnauthorized:
		return Plus{}, ErrSignedOut
	case res.StatusCode == http.StatusTooManyRequests:
		return Plus{}, ErrRateLimited
	case res.StatusCode/100 != 2:
		return Plus{}, fmt.Errorf("everyapi: Kando Plus answered HTTP %d", res.StatusCode)
	}
	var r plusReply
	if err := json.NewDecoder(http.MaxBytesReader(nil, res.Body, maxPlusReply)).Decode(&r); err != nil {
		return Plus{}, fmt.Errorf("everyapi: Kando Plus's answer does not read: %w", err)
	}
	p := Plus{
		Active: r.Active, PlanName: strings.TrimSpace(r.PlanName),
		RenewsAt: r.RenewsAt.Time, ExpiresAt: r.ExpiresAt.Time, GraceUntil: r.GraceUntil.Time, DeleteAt: r.DeleteAt.Time,
		AIAllowance: Allowance{Total: r.AIAllowance.Total, Used: r.AIAllowance.Used, Rollover: r.AIAllowance.Rollover, QuotaPerUnit: r.AIAllowance.QuotaPerUnit},
		Relay:       r.Relay,
		Offer:       readOffer(r.Offer),
	}
	if r.ManageURL != nil {
		p.ManageURL = strings.TrimSpace(*r.ManageURL)
	}
	return p, nil
}

// FetchPlusWith is FetchPlus with the key key gives, asked anew (renew) once after EveryAPI refused it. A key of "" is ErrNoKey; key's own errors come back as they are.
func FetchPlusWith(ctx context.Context, cfg Config, key func(ctx context.Context, renew bool) (string, error)) (Plus, error) {
	for renew := range 2 {
		k, err := key(ctx, renew == 1)
		if err != nil {
			return Plus{}, err
		}
		if k == "" {
			return Plus{}, ErrNoKey
		}
		plus, err := FetchPlus(ctx, cfg, k)
		if !errors.Is(err, ErrSignedOut) {
			return plus, err
		}
	}
	return Plus{}, ErrSignedOut
}

// ReturnLink reports whether link is the one EveryAPI's dashboard opens once Kando Plus was bought or managed there, kando://plus, with or without a query, which brings the user back to Kando.
func ReturnLink(link string) bool {
	u, err := url.Parse(strings.TrimSpace(link))
	return err == nil && strings.EqualFold(u.Scheme, "kando") && strings.EqualFold(strings.Trim(u.Host+u.Opaque+u.Path, "/"), "plus")
}

// EnvKey reports whether key, the AI service's EveryAPI key, came from the environment rather than from the AI page: KANDO_LLM_API_KEY or EVERYAPI_API_KEY, which the settings never change.
func EnvKey(key string) bool {
	return key != "" && (key == os.Getenv("KANDO_LLM_API_KEY") || key == os.Getenv("EVERYAPI_API_KEY"))
}

// PlansURL is the dashboard's page where Kando Plus is subscribed to.
func PlansURL(cfg Config) string { return cfg.withDefaults().WebBase + "/subscriptions" }

// unixTime is a time EveryAPI sends as seconds since 1970, or as an RFC 3339 string; 0, null and "" are none.
type unixTime struct{ time.Time }

func (u *unixTime) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(data), `"`)
	if s == "" || s == "null" || s == "0" {
		u.Time = time.Time{}
		return nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		u.Time = time.Unix(n, 0)
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return err
	}
	u.Time = t
	return nil
}
