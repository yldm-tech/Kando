package kandocloud_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kando/apps/kando/kandocloud"
	"kando/apps/kando/kandocloud/kandocloudtest"
	"kando/apps/kando/locales"
	"kando/apps/kando/locales/testlocale"
)

func TestMain(m *testing.M) {
	testlocale.Pin(locales.Default)
	m.Run()
}

// signIn runs Login against f with a browser that follows the sign-in page back to the loopback redirect, and gives the page it opened.
func signIn(t *testing.T, f *kandocloudtest.Server) (kandocloud.Tokens, string, error) {
	t.Helper()
	var opened string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tokens, err := kandocloud.Login(ctx, kandocloud.Config{Base: f.URL}, kandocloud.Browser{Open: func(link string) error {
		opened = link
		go func() { _ = kandocloudtest.Browse(link) }()
		return nil
	}})
	return tokens, opened, err
}

// The browser sign-in sends a loopback redirect, an S256 challenge and a state, and exchanges the code with the verifier the fake checks against the challenge.
func TestLoginWithPKCE(t *testing.T) {
	f := kandocloudtest.New(t)
	tokens, opened, err := signIn(t, f)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(opened)
	q := u.Query()
	if u.Path != "/v1/auth/authorize" || q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43 || q.Get("state") == "" || !strings.HasPrefix(q.Get("redirect_uri"), "http://127.0.0.1:") {
		t.Fatalf("opened %s", opened)
	}
	if tokens.Access == "" || !tokens.Valid() || time.Until(tokens.Expires) < 14*time.Minute || f.Revoked(tokens.Refresh) {
		t.Fatalf("tokens %+v", tokens)
	}
	// Refused at Google: ErrDenied.
	f.Deny(true)
	if _, _, err := signIn(t, f); !errors.Is(err, kandocloud.ErrDenied) {
		t.Fatalf("denied: %v", err)
	}
	// The browser not opening comes back as it is.
	none := errors.New("no browser")
	if _, err := kandocloud.Login(context.Background(), kandocloud.Config{Base: f.URL}, kandocloud.Browser{Open: func(string) error { return none }}); !errors.Is(err, none) {
		t.Fatalf("no browser: %v", err)
	}
}

// A request to the loopback redirect without the sign-in's state is refused, and the sign-in goes on waiting for the real one.
func TestLoginIgnoresAnotherState(t *testing.T) {
	f := kandocloudtest.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tokens, err := kandocloud.Login(ctx, kandocloud.Config{Base: f.URL}, kandocloud.Browser{Open: func(link string) error {
		u, _ := url.Parse(link)
		redirect := u.Query().Get("redirect_uri")
		go func() {
			res, err := http.Get(redirect + "?code=forged&state=other")
			if err == nil {
				res.Body.Close()
				if res.StatusCode != http.StatusBadRequest {
					t.Errorf("a forged callback answered %d", res.StatusCode)
				}
			}
			_ = kandocloudtest.Browse(link)
		}()
		return nil
	}})
	if err != nil || !tokens.Valid() {
		t.Fatalf("tokens %+v, err %v", tokens, err)
	}
}

// Renewing rotates the refresh token, which the session keeps (Persist) before it hands out the new access token; the rotated one, used again, revokes the whole sign-in, which ends the session.
func TestRefreshRotation(t *testing.T) {
	f := kandocloudtest.New(t)
	_, refresh := f.Issue()
	cfg := kandocloud.Config{Base: f.URL}
	next, err := kandocloud.Refresh(context.Background(), cfg, refresh)
	if err != nil || next.Refresh == refresh || next.Access == "" {
		t.Fatalf("next %+v, err %v", next, err)
	}
	if _, err := kandocloud.Refresh(context.Background(), cfg, refresh); !errors.Is(err, kandocloud.ErrSignedOut) {
		t.Fatalf("reuse: %v", err)
	}
	if !f.Revoked(next.Refresh) {
		t.Fatal("reusing a rotated refresh token left the sign-in")
	}
}

// Every request that needs a new access token at the same time waits for one renewal, so the rotated refresh token is never sent twice.
func TestSessionRenewsOnce(t *testing.T) {
	f := kandocloudtest.New(t)
	_, refresh := f.Issue()
	var persisted []kandocloud.Tokens
	var mu sync.Mutex
	var failed atomic.Int32
	s := kandocloud.NewSession(kandocloud.Config{Base: f.URL}, kandocloud.Tokens{Refresh: refresh}, kandocloud.SessionHooks{
		Persist: func(t kandocloud.Tokens) error {
			mu.Lock()
			defer mu.Unlock()
			persisted = append(persisted, t)
			return nil
		},
		PersistFailed: func(err error) {
			if err != nil {
				failed.Add(1)
			}
		},
	})
	var wg sync.WaitGroup
	got := make([]string, 8)
	for i := range got {
		wg.Go(func() {
			access, err := s.Access(context.Background(), "")
			if err != nil {
				t.Error(err)
			}
			got[i] = access
		})
	}
	wg.Wait()
	if f.Requests("/v1/auth/token") != 1 || len(persisted) != 1 || failed.Load() != 0 {
		t.Fatalf("%d renewals, %d kept", f.Requests("/v1/auth/token"), len(persisted))
	}
	for _, access := range got {
		if access != persisted[0].Access {
			t.Fatalf("handed out %q, kept %+v", access, persisted[0])
		}
	}
	// A token refused by an earlier request that a renewal replaced already gets the new one without renewing again.
	old := got[0]
	f.ExpireAccess()
	renewed, err := s.Access(context.Background(), old)
	if err != nil || renewed == old || f.Requests("/v1/auth/token") != 2 {
		t.Fatalf("renewed %q, err %v, %d renewals", renewed, err, f.Requests("/v1/auth/token"))
	}
	if again, _ := s.Access(context.Background(), old); again != renewed || f.Requests("/v1/auth/token") != 2 {
		t.Fatalf("a stale rejection renewed again: %d renewals", f.Requests("/v1/auth/token"))
	}
}

// A sign-in Kando Cloud no longer takes ends the session once, and every request after gets ErrSignedOut; End gives the tokens to revoke.
func TestSessionEnds(t *testing.T) {
	f := kandocloudtest.New(t)
	_, refresh := f.Issue()
	var ended atomic.Int32
	cfg := kandocloud.Config{Base: f.URL}
	if err := kandocloud.Logout(context.Background(), cfg, refresh); err != nil {
		t.Fatal(err)
	}
	s := kandocloud.NewSession(cfg, kandocloud.Tokens{Refresh: refresh}, kandocloud.SessionHooks{Ended: func(error) { ended.Add(1) }})
	for range 2 {
		if _, err := kandocloud.FetchPlus(context.Background(), s); !errors.Is(err, kandocloud.ErrSignedOut) {
			t.Fatalf("after logout: %v", err)
		}
	}
	if ended.Load() != 1 {
		t.Fatalf("ended %d times", ended.Load())
	}
	if s.End().Refresh != refresh {
		t.Fatal("End gave other tokens")
	}
}

// GET /v1/me and /v1/me/plus with the session's access token, renewed once when it is refused; 429 is ErrRateLimited, 503 ErrUnavailable, and the server's words stay out of the errors.
func TestFetch(t *testing.T) {
	f := kandocloudtest.New(t)
	access, refresh := f.Issue()
	s := kandocloud.NewSession(kandocloud.Config{Base: f.URL}, kandocloud.Tokens{Access: access, Expires: time.Now().Add(15 * time.Minute), Refresh: refresh}, kandocloud.SessionHooks{})
	me, err := kandocloud.FetchMe(context.Background(), s)
	if err != nil || me.Name != kandocloudtest.Account.Name || me.Email != kandocloudtest.Account.Email {
		t.Fatalf("me %+v, err %v", me, err)
	}
	plus, err := kandocloud.FetchPlus(context.Background(), s)
	if err != nil || plus.Active || plus.Offer != nil || !plus.ExpiresAt.IsZero() || f.Requests("/v1/auth/token") != 0 {
		t.Fatalf("no plus: %+v, err %v", plus, err)
	}
	f.ExpireAccess()
	f.SetPlus(`{"active":true,"plan_name":"Kando Plus","renews_at":"2026-12-31T00:00:00Z","expires_at":"2026-12-31T00:00:00Z","grace_until":null,"delete_at":null,"allowance":{"total_usd":5,"used_usd":1.25,"resets_at":"2026-12-31T00:00:00Z"},"hosted":{"quota_bytes":10737418240,"used_bytes":1288490188},"manage_url":"https://kando.yldm.ai/account/manage/","pay_url":"https://pay.example.com/i/1","subscription_status":"active"}`)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	resets := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	if err != nil || !plus.Active || !plus.RenewsAt.Equal(resets) || plus.Allowance.UsedUSD != 1.25 || plus.Allowance.LeftUSD() != 3.75 || !plus.Allowance.ResetsAt.Equal(resets) ||
		plus.Hosted.QuotaBytes != 10<<30 || plus.ManageURL == "" || plus.PayURL == "" || plus.SubscriptionStatus != "active" || f.Requests("/v1/auth/token") != 1 {
		t.Fatalf("active: %+v, err %v, %d renewals", plus, err, f.Requests("/v1/auth/token"))
	}
	f.SetPlus(`{"active":false,"plan_name":"Kando Plus","expires_at":"2026-11-01T00:00:00Z","grace_until":"2026-11-08T00:00:00Z","delete_at":"2026-12-08T00:00:00Z","allowance":{"total_usd":5,"used_usd":5,"resets_at":null},"hosted":{"quota_bytes":10737418240,"used_bytes":0},"manage_url":null,"pay_url":null,"subscription_status":"canceled","offer":{"price":"4.99","currency":"USD","interval_unit":"month","interval_count":1,"allowance_usd":5,"hosted_quota_bytes":10737418240}}`)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	if err != nil || plus.Offer == nil || plus.Offer.PriceDisplay() != "$4.99" || plus.Offer.Period() != "month" || !plus.Grace(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)) || !plus.Ended(time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("ended with an offer: %+v, err %v", plus, err)
	}
	f.Fail("/v1/me/plus", http.StatusTooManyRequests)
	if _, err := kandocloud.FetchPlus(context.Background(), s); !errors.Is(err, kandocloud.ErrRateLimited) {
		t.Fatalf("429: %v", err)
	}
	f.Fail("/v1/me/plus", http.StatusServiceUnavailable)
	if _, err := kandocloud.FetchPlus(context.Background(), s); !errors.Is(err, kandocloud.ErrUnavailable) || strings.Contains(err.Error(), "fake") {
		t.Fatalf("503: %v", err)
	}
	f.Fail("/v1/me/plus", http.StatusInternalServerError)
	var e *kandocloud.Error
	if _, err := kandocloud.FetchPlus(context.Background(), s); !errors.As(err, &e) || e.Status != 500 || e.Code != "internal" {
		t.Fatalf("500: %v", err)
	}
}

// Kando Plus lifetime as a Kando Cloud that sells it answers: a lifetime member without the monthly plan, never expiring, with the monthly plan offered for its AI allowance; one with the monthly plan too; and an account with neither, offered both. An older Kando Cloud, which knows no lifetime, reads as before: no lifetime, the monthly plan as active as Plus, the one offer the monthly plan.
func TestFetchPlusLifetime(t *testing.T) {
	f := kandocloudtest.New(t)
	access, refresh := f.Issue()
	s := kandocloud.NewSession(kandocloud.Config{Base: f.URL}, kandocloud.Tokens{Access: access, Expires: time.Now().Add(15 * time.Minute), Refresh: refresh}, kandocloud.SessionHooks{})
	since := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	f.SetPlus(`{"active":true,"plan_name":"Kando Plus","renews_at":null,"expires_at":null,"grace_until":null,"delete_at":null,"allowance":{"total_usd":0,"used_usd":0,"resets_at":null},"hosted":{"quota_bytes":10737418240,"used_bytes":123},"manage_url":null,"pay_url":null,"subscription_status":null,"lifetime":true,"lifetime_since":"2026-12-02T10:00:00Z","monthly_active":false,"monthly_expires_at":null,"offers":{"monthly":{"plan":"monthly","price":"4.99","currency":"USD","interval_unit":"month","interval_count":1,"allowance_usd":5,"hosted_quota_bytes":10737418240}}}`)
	plus, err := kandocloud.FetchPlus(context.Background(), s)
	if err != nil || !plus.Active || !plus.Lifetime || !plus.LifetimeSince.Equal(since) || plus.MonthlyActive || !plus.MonthlyExpiresAt.IsZero() || !plus.ExpiresAt.IsZero() ||
		plus.Offer == nil || plus.Offer.Plan != kandocloud.PlanMonthly || plus.Offer.AllowanceUSD != 5 || plus.LifetimeOffer != nil || plus.Grace(since.Add(1000*24*time.Hour)) || plus.Ended(since.Add(1000*24*time.Hour)) {
		t.Fatalf("lifetime only: %+v, err %v", plus, err)
	}
	renews := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	f.SetPlus(`{"active":true,"plan_name":"Kando Plus","renews_at":"2026-12-31T00:00:00Z","expires_at":null,"grace_until":null,"delete_at":null,"allowance":{"total_usd":5,"used_usd":1,"resets_at":"2026-12-31T00:00:00Z"},"hosted":{"quota_bytes":10737418240,"used_bytes":123},"manage_url":"https://kando.yldm.ai/account/manage/","pay_url":null,"subscription_status":"active","lifetime":true,"lifetime_since":"2026-12-02T10:00:00Z","monthly_active":true,"monthly_expires_at":"2026-12-31T00:00:00Z","offers":{}}`)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	if err != nil || !plus.Lifetime || !plus.MonthlyActive || !plus.MonthlyExpiresAt.Equal(renews) || !plus.RenewsAt.Equal(renews) || plus.Allowance.TotalUSD != 5 || plus.Offer != nil || plus.LifetimeOffer != nil {
		t.Fatalf("lifetime and monthly: %+v, err %v", plus, err)
	}
	f.SetPlus(`{"active":false,"plan_name":"","renews_at":null,"expires_at":null,"grace_until":null,"delete_at":null,"allowance":{"total_usd":0,"used_usd":0,"resets_at":null},"hosted":{"quota_bytes":0,"used_bytes":0},"manage_url":null,"pay_url":null,"subscription_status":null,"offer":{"price":"4.99","currency":"USD","interval_unit":"month","interval_count":1,"allowance_usd":5,"hosted_quota_bytes":10737418240},"lifetime":false,"lifetime_since":null,"monthly_active":false,"monthly_expires_at":null,"offers":{"monthly":{"plan":"monthly","price":"4.99","currency":"USD","interval_unit":"month","interval_count":1,"allowance_usd":5,"hosted_quota_bytes":10737418240},"lifetime":{"plan":"lifetime","price":"49.99","currency":"USD","hosted_quota_bytes":10737418240}}}`)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	if err != nil || plus.Active || plus.Lifetime || plus.MonthlyActive || plus.Offer == nil || plus.Offer.PriceDisplay() != "$4.99" ||
		plus.LifetimeOffer == nil || plus.LifetimeOffer.Plan != kandocloud.PlanLifetime || plus.LifetimeOffer.PriceDisplay() != "$49.99" || plus.LifetimeOffer.Period() != "" || plus.LifetimeOffer.HostedQuotaBytes != 10<<30 {
		t.Fatalf("free, offered both: %+v, err %v", plus, err)
	}
	expires := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	f.SetPlus(`{"active":true,"plan_name":"Kando Plus","renews_at":null,"expires_at":"2026-12-31T00:00:00Z","grace_until":null,"delete_at":null,"allowance":{"total_usd":5,"used_usd":1,"resets_at":null},"hosted":{"quota_bytes":10737418240,"used_bytes":0},"manage_url":null,"pay_url":null,"subscription_status":"canceled"}`)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	if err != nil || plus.Lifetime || !plus.MonthlyActive || !plus.MonthlyExpiresAt.Equal(expires) || plus.Offer != nil || plus.LifetimeOffer != nil {
		t.Fatalf("an older Kando Cloud, active: %+v, err %v", plus, err)
	}
	f.SetPlus(kandocloudtest.NoPlus)
	plus, err = kandocloud.FetchPlus(context.Background(), s)
	if err != nil || plus.Active || plus.Lifetime || plus.MonthlyActive || plus.Offer != nil || plus.LifetimeOffer != nil {
		t.Fatalf("no plus: %+v, err %v", plus, err)
	}
}

func TestOfferWording(t *testing.T) {
	for _, c := range []struct {
		o             kandocloud.Offer
		price, period string
	}{
		{kandocloud.Offer{Price: "4.99", Currency: "usd", IntervalUnit: "month", IntervalCount: 1}, "$4.99", "month"},
		{kandocloud.Offer{Price: "49.90", Currency: "EUR", IntervalUnit: "year", IntervalCount: 1}, "49.90 EUR", "year"},
		{kandocloud.Offer{Price: "49.90", Currency: "USD", IntervalUnit: "month", IntervalCount: 12}, "$49.90", "year"},
		{kandocloud.Offer{Price: "free", IntervalUnit: "week", IntervalCount: 2}, "", ""},
		{kandocloud.Offer{Plan: kandocloud.PlanLifetime, Price: "49.99", Currency: "USD"}, "$49.99", ""},
	} {
		if c.o.PriceDisplay() != c.price || c.o.Period() != c.period {
			t.Errorf("%+v: %q %q", c.o, c.o.PriceDisplay(), c.o.Period())
		}
	}
}

func TestAddresses(t *testing.T) {
	cfg := kandocloud.Config{}
	if cfg.API("/v1/me") != "https://kando.yldm.ai/api/v1/me" || cfg.AccountSite() != "https://kando.yldm.ai/account/" || cfg.ManageSite() != "https://kando.yldm.ai/account/manage/" {
		t.Fatalf("%s %s %s", cfg.API("/v1/me"), cfg.AccountSite(), cfg.ManageSite())
	}
	if cfg.PlanSite(kandocloud.PlanLifetime) != "https://kando.yldm.ai/account/?plan=lifetime" || cfg.PlanSite(kandocloud.PlanMonthly) != "https://kando.yldm.ai/account/?plan=monthly" {
		t.Fatalf("%s %s", cfg.PlanSite(kandocloud.PlanLifetime), cfg.PlanSite(kandocloud.PlanMonthly))
	}
	for raw, want := range map[string]string{
		"https://cloud.example.com/api/": "https://cloud.example.com/api",
		"http://127.0.0.1:8080":          "http://127.0.0.1:8080",
		"http://cloud.example.com/api":   "",
		"ftp://127.0.0.1":                "",
		"":                               "",
	} {
		if got := kandocloud.ValidBase(raw); got != want {
			t.Errorf("ValidBase(%q) = %q", raw, got)
		}
	}
	t.Setenv(kandocloud.EnvBase, "http://127.0.0.1:9")
	if kandocloud.ConfigFromEnv().Base != "http://127.0.0.1:9" {
		t.Fatal("KANDO_CLOUD_URL was not read")
	}
	for link, want := range map[string]bool{"kando://plus": true, "KANDO://plus/?from=pay": true, "kando:plus": true, "kando://add?url=x": false, "https://plus": false} {
		if kandocloud.ReturnLink(link) != want {
			t.Errorf("ReturnLink(%q) != %v", link, want)
		}
	}
}

// POST /v1/billing/checkout with the session's access token, renewed once when it is refused, and the plan as JSON; it gives the hosted checkout's address. An account that already has the plan is Owned, 429 ErrRateLimited, and the server's words stay out of the errors.
func TestCheckout(t *testing.T) {
	f := kandocloudtest.New(t)
	access, refresh := f.Issue()
	s := kandocloud.NewSession(kandocloud.Config{Base: f.URL}, kandocloud.Tokens{Access: access, Expires: time.Now().Add(15 * time.Minute), Refresh: refresh}, kandocloud.SessionHooks{})
	link, err := kandocloud.Checkout(context.Background(), s, kandocloud.PlanMonthly)
	if err != nil || link != f.CheckoutURL(kandocloud.PlanMonthly) || f.Requests("/v1/auth/token") != 0 {
		t.Fatalf("monthly: %q, err %v", link, err)
	}
	f.ExpireAccess()
	link, err = kandocloud.Checkout(context.Background(), s, kandocloud.PlanLifetime)
	if err != nil || link != f.CheckoutURL(kandocloud.PlanLifetime) || f.Requests("/v1/auth/token") != 1 {
		t.Fatalf("lifetime after the token expired: %q, err %v, %d renewals", link, err, f.Requests("/v1/auth/token"))
	}
	if got := f.Checkouts(); !slices.Equal(got, []string{kandocloud.PlanMonthly, kandocloud.PlanLifetime}) {
		t.Fatalf("checkouts %q", got)
	}
	var e *kandocloud.Error
	if _, err := kandocloud.Checkout(context.Background(), s, "weekly"); !errors.As(err, &e) || e.Status != http.StatusBadRequest || e.Code != "invalid_plan" || kandocloud.Owned(err) {
		t.Fatalf("an unknown plan: %v", err)
	}
	f.Fail("/v1/billing/checkout", http.StatusConflict)
	if _, err := kandocloud.Checkout(context.Background(), s, kandocloud.PlanMonthly); !kandocloud.Owned(err) || strings.Contains(err.Error(), "fake") {
		t.Fatalf("409: %v", err)
	}
	f.Fail("/v1/billing/checkout", http.StatusTooManyRequests)
	if _, err := kandocloud.Checkout(context.Background(), s, kandocloud.PlanMonthly); !errors.Is(err, kandocloud.ErrRateLimited) {
		t.Fatalf("429: %v", err)
	}
	if kandocloud.Owned(errors.New("other")) {
		t.Fatal("any error is Owned")
	}
}

// The account site's pages, where a checkout comes back to, and nothing else.
func TestOnAccountSite(t *testing.T) {
	cfg := kandocloud.Config{}
	for link, want := range map[string]bool{
		"https://kando.yldm.ai/account/":                 true,
		"https://kando.yldm.ai/account":                  true,
		"https://KANDO.yldm.ai/account/return/?order=1":  true,
		"https://kando.yldm.ai/account/?plan=lifetime":   true,
		"https://kando.yldm.ai/accounts/":                false,
		"https://kando.yldm.ai/api/v1/me":                false,
		"http://kando.yldm.ai/account/":                  false,
		"https://pay.example.com/kando.yldm.ai/account/": false,
		"kando://plus": false,
		"":             false,
	} {
		if cfg.OnAccountSite(link) != want {
			t.Errorf("OnAccountSite(%q) != %v", link, want)
		}
	}
}
