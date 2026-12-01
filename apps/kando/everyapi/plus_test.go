package everyapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// plusServer answers GET /api/kando/plus with status and body for the key "sk-plus", 401 for any other.
func plusServer(t *testing.T, status int, body string) Config {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/kando/plus" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-plus" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(srv.Close)
	return Config{APIBase: srv.URL}
}

// The answer EveryAPI gives today, without an offer or a manage_url, reads as it is: times in unix seconds, 0 for none, the allowance in quota units at the server's rate.
func TestFetchPlusReadsTodaysAnswer(t *testing.T) {
	cfg := plusServer(t, http.StatusOK, `{"active":true,"plan_name":" Kando Plus ","renews_at":1798761600,"expires_at":1798761600,"grace_until":0,
		"ai_allowance":{"total":2500000,"used":500000,"rollover":250000,"quota_per_unit":500000},"relay":{"quota_bytes":10737418240,"used_bytes":1073741824}}`)
	p, err := FetchPlus(context.Background(), cfg, "sk-plus")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Active || p.PlanName != "Kando Plus" || !p.RenewsAt.Equal(time.Unix(1798761600, 0)) || !p.GraceUntil.IsZero() || !p.DeleteAt.IsZero() {
		t.Fatalf("plus %+v", p)
	}
	if a := p.AIAllowance; a.Total != 2_500_000 || a.Used != 500_000 || a.Rollover != 250_000 || a.USD(a.Total) != 5 || a.Unlimited() || a.Exhausted() {
		t.Fatalf("allowance %+v", a)
	}
	if p.Relay.QuotaBytes != 10<<30 || p.Relay.UsedBytes != 1<<30 || p.RelayFull() {
		t.Fatalf("relay %+v", p.Relay)
	}
	if p.Offer != nil || p.ManageURL != "" {
		t.Fatalf("offer %+v, manage %q", p.Offer, p.ManageURL)
	}
}

// E1's offer and manage_url read when EveryAPI answers them; prices it has not computed yet stay nil, and null is no offer.
func TestFetchPlusReadsTheOffer(t *testing.T) {
	cfg := plusServer(t, http.StatusOK, `{"active":false,"plan_name":"","relay":{"quota_bytes":0,"used_bytes":0},
		"offer":{"plan_id":42,"plan_name":"Kando Plus","price_display":null,"price_minor":null,"currency":"","tax_included":null,"billing_period":"month",
		"allowance_usd":null,"relay_quota_bytes":10737418240,"rollover":1,"legal_seller":"YLDM","terms_url":"https://app.example/terms","tokushoho_url":"https://app.example/tokushoho",
		"refund_url":"https://app.example/refund","purchase_url":"https://app.example/subscriptions?plan=42"},"manage_url":"https://app.example/subscriptions"}`)
	p, err := FetchPlus(context.Background(), cfg, "sk-plus")
	if err != nil {
		t.Fatal(err)
	}
	o := p.Offer
	if o == nil || o.PlanID != 42 || o.PriceMinor != nil || o.TaxIncluded != nil || o.AllowanceUSD != nil || o.RelayQuotaBytes != 10<<30 || o.Rollover != 1 || o.PurchaseURL != "https://app.example/subscriptions?plan=42" {
		t.Fatalf("offer %+v", o)
	}
	if p.ManageURL != "https://app.example/subscriptions" {
		t.Fatalf("manage %q", p.ManageURL)
	}
	for _, body := range []string{`{"active":false,"offer":null,"manage_url":null}`, `{"active":true,"offer":{"plan_id":"not a number"}}`} {
		p, err := FetchPlus(context.Background(), plusServer(t, http.StatusOK, body), "sk-plus")
		if err != nil || p.Offer != nil || p.ManageURL != "" {
			t.Fatalf("%s: %+v, %v", body, p, err)
		}
	}
}

// A refused key is ErrSignedOut, 429 ErrRateLimited, and another failure says its status alone, never EveryAPI's words.
func TestFetchPlusErrors(t *testing.T) {
	cfg := plusServer(t, http.StatusOK, `{"active":true}`)
	if _, err := FetchPlus(context.Background(), cfg, "sk-other"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("refused key: %v", err)
	}
	if _, err := FetchPlus(context.Background(), plusServer(t, http.StatusTooManyRequests, `{"error":{"code":"rate_limited"}}`), "sk-plus"); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("429: %v", err)
	}
	_, err := FetchPlus(context.Background(), plusServer(t, http.StatusBadGateway, `{"error":{"message":"Buy at https://everyapi.ai for $5"}}`), "sk-plus")
	if err == nil || strings.Contains(err.Error(), "$") || strings.Contains(err.Error(), "everyapi.ai") {
		t.Fatalf("502: %v", err)
	}
	if _, err := FetchPlus(context.Background(), plusServer(t, http.StatusOK, `<html>`), "sk-plus"); err == nil {
		t.Fatal("a page that is not JSON read")
	}
}

// FetchPlusWith asks with the key its func gives, and once more with a renewed one after EveryAPI refused it; no key is ErrNoKey, and the func's own error comes back as it is.
func TestFetchPlusWithRenewsOnce(t *testing.T) {
	cfg := plusServer(t, http.StatusOK, `{"active":true}`)
	ctx := context.Background()
	var asked []bool
	p, err := FetchPlusWith(ctx, cfg, func(_ context.Context, renew bool) (string, error) {
		asked = append(asked, renew)
		if renew {
			return "sk-plus", nil
		}
		return "sk-stale", nil
	})
	if err != nil || !p.Active || len(asked) != 2 || asked[0] || !asked[1] {
		t.Fatalf("renewed: %+v, %v, asked %v", p, err, asked)
	}
	asked = nil
	if _, err := FetchPlusWith(ctx, cfg, func(_ context.Context, renew bool) (string, error) {
		asked = append(asked, renew)
		return "sk-other", nil
	}); !errors.Is(err, ErrSignedOut) || len(asked) != 2 {
		t.Fatalf("refused twice: %v, asked %v", err, asked)
	}
	if _, err := FetchPlusWith(ctx, cfg, func(context.Context, bool) (string, error) { return "", nil }); !errors.Is(err, ErrNoKey) {
		t.Fatalf("no key: %v", err)
	}
	mine := errors.New("no sign-in")
	if _, err := FetchPlusWith(ctx, cfg, func(context.Context, bool) (string, error) { return "", mine }); err != mine {
		t.Fatalf("the func's error: %v", err)
	}
}

// The allowance and the grace read as the page will say them.
func TestPlusAllowanceAndGrace(t *testing.T) {
	if !(Allowance{}).Unlimited() || (Allowance{}).Exhausted() || !(Allowance{Total: 10, Used: 10}).Exhausted() {
		t.Fatal("allowance limits")
	}
	if got := (Allowance{}).USD(DefaultQuotaPerUnit); got != 1 {
		t.Fatalf("USD at the default rate: %v", got)
	}
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	ended := Plus{GraceUntil: now.Add(24 * time.Hour)}
	if !ended.Grace(now) || ended.Grace(now.Add(48*time.Hour)) || (Plus{Active: true, GraceUntil: ended.GraceUntil}).Grace(now) || (Plus{}).Grace(now) {
		t.Fatal("grace")
	}
	if !(Plus{Relay: Usage{QuotaBytes: 5, UsedBytes: 5}}).RelayFull() || (Plus{}).RelayFull() {
		t.Fatal("relay full")
	}
	if got := PlansURL(Config{APIBase: "https://api.example.com"}); got != "https://app.example.com/subscriptions" {
		t.Fatalf("plans %q", got)
	}
}

// ReturnLink takes kando://plus, the way back from EveryAPI's dashboard, with or without a query, and no other link of Kando's scheme.
func TestReturnLink(t *testing.T) {
	for link, want := range map[string]bool{
		"kando://plus":                  true,
		"kando://plus/":                 true,
		"KANDO://Plus?status=purchased": true,
		"kando:plus":                    true,
		"kando://add?url=https://x.y/":  false,
		"kando://plus-extra":            false,
		"https://plus":                  false,
		"":                              false,
	} {
		if got := ReturnLink(link); got != want {
			t.Errorf("ReturnLink(%q) = %v, want %v", link, got, want)
		}
	}
}

// EnvKey tells a key from KANDO_LLM_API_KEY or EVERYAPI_API_KEY from one typed on the AI page; no key is none.
func TestEnvKey(t *testing.T) {
	t.Setenv("KANDO_LLM_API_KEY", "")
	t.Setenv("EVERYAPI_API_KEY", "sk-env-0123456789")
	if !EnvKey("sk-env-0123456789") || EnvKey("sk-typed-0123456789") || EnvKey("") {
		t.Fatal("EVERYAPI_API_KEY")
	}
	t.Setenv("KANDO_LLM_API_KEY", "sk-llm-0123456789")
	if !EnvKey("sk-llm-0123456789") {
		t.Fatal("KANDO_LLM_API_KEY")
	}
}
