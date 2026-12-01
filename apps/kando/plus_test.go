package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	gosync "sync"
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/settings"
	"kando/packages/media"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// plusLoginKey is the key of Kando's own sign-in in these tests.
const plusLoginKey = "sk-login-0123456789abcdef"

// plusTestSignIn is Kando's own EveryAPI sign-in holding key, read and usable, which renews nothing while it is not refused.
func plusTestSignIn(key string) *everyapiCred {
	cred := newEveryapiCred()
	cred.ready(everyapi.NewSession(everyapi.Config{}, everyapi.Tokens{Key: key, Refresh: "rt-" + key}, everyapi.SessionHooks{}), nil)
	return cred
}

// plusFake is GET /api/kando/plus for plusLoginKey: active the account's Kando Plus, status what it fails with, 0 for none, and body, when set, the whole answer in place of the one active makes. requests counts the asks for Kando Plus that reached it, not the account summary's.
type plusFake struct {
	*httptest.Server
	mu       gosync.Mutex
	active   bool
	status   int
	body     string
	requests int
}

func newPlusFake(t *testing.T) *plusFake {
	f := &plusFake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path != "/api/kando/plus" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		f.requests++
		switch {
		case r.Header.Get("Authorization") != "Bearer "+plusLoginKey:
			w.WriteHeader(http.StatusUnauthorized)
		case f.status != 0:
			w.WriteHeader(f.status)
		case f.body != "":
			fmt.Fprint(w, f.body)
		default:
			fmt.Fprintf(w, `{"active":%v,"plan_name":"Kando Plus","relay":{"quota_bytes":10737418240,"used_bytes":0},"offer":null,"manage_url":null}`, f.active)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *plusFake) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *plusFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

// plusApp is a test app signed in to EveryAPI at f, with the AI service another provider, and a clock of its own for Kando Plus. EveryAPI's own servers, where the AI service's EveryAPI key is asked with, are f too.
func plusApp(t *testing.T, f *plusFake) (*app, chan func(), *time.Time) {
	t.Helper()
	a, _, updates := newTestApp(t, media.Tools{Translator: media.ChatTranslator{BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-deepseek-0123456789"}})
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a.plus.now = func() time.Time { return clock }
	a.everyapi.cfg = everyapi.Config{APIBase: f.URL}
	a.everyapi.cred = plusTestSignIn(plusLoginKey)
	service := plusServiceAPI
	plusServiceAPI = f.URL
	t.Cleanup(func() { plusServiceAPI = service })
	return a, updates, &clock
}

// plusSettle applies the app's updates until no ask of Kando Plus is under way.
func plusSettle(t *testing.T, a *app, updates chan func()) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for a.plus.checking {
		select {
		case fn := <-updates:
			onEngine(a, fn)
		case <-timeout:
			t.Fatal("Kando Plus was not answered")
		}
	}
}

// Kando's own sign-in asks EveryAPI's API as configured, whatever the AI service, as the AI service's settings are applied; the answer counts only while that sign-in is held, so signing out leaves Plus unknown at once, sending nothing.
func TestPlusFollowsTheSignIn(t *testing.T) {
	f := newPlusFake(t)
	f.set(func() { f.active = true })
	a, updates, _ := plusApp(t, f)
	a.areasLLMChanged()
	plusSettle(t, a, updates)
	if !a.plusUsable() || a.plus.plus.PlanName != "Kando Plus" || a.plus.plus.Relay.QuotaBytes != 10<<30 || f.count() != 1 {
		t.Fatalf("plus %+v, err %v, %d requests", a.plus.plus, a.plus.err, f.count())
	}
	// Another AI service changes nothing: Plus is the account's.
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: "https://api.openai.com/v1", APIKey: "sk-openai-0123456789"}}
	if !a.plusUsable() {
		t.Fatal("another AI service dropped Plus")
	}
	sent := f.count()
	a.everyapi.cred = nil
	if a.plusUsable() || a.plusFresh() {
		t.Fatal("Plus still counts after signing out")
	}
	// Without the sign-in, the automatic asks leave the AI service's credential alone.
	a.areasLLMChanged()
	if a.plus.checking || f.count() != sent {
		t.Fatalf("asked without the sign-in: checking %v, %d requests", a.plus.checking, f.count()-sent)
	}
}

// An ask that fails keeps the last answer, stale, which no longer counts; 429 holds the next ask back for plusBackoff; offline mode sends nothing.
func TestPlusFailuresAndBackoff(t *testing.T) {
	f := newPlusFake(t)
	f.set(func() { f.active = true })
	a, updates, clock := plusApp(t, f)
	a.plusCheck()
	plusSettle(t, a, updates)
	if !a.plusUsable() {
		t.Fatalf("err %v", a.plus.err)
	}
	f.set(func() { f.status = http.StatusBadGateway })
	a.plusCheck()
	plusSettle(t, a, updates)
	if a.plus.err == nil || a.plusUsable() || !a.plus.known || !a.plus.plus.Active {
		t.Fatalf("after a 502: err %v, usable %v, known %v, last %+v", a.plus.err, a.plusUsable(), a.plus.known, a.plus.plus)
	}
	f.set(func() { f.status = http.StatusTooManyRequests })
	a.plusCheck()
	plusSettle(t, a, updates)
	sent := f.count()
	a.plusCheck()
	*clock = clock.Add(plusBackoff - time.Second)
	a.plusCheck()
	if a.plus.checking || f.count() != sent {
		t.Fatalf("asked within the backoff: %d requests", f.count()-sent)
	}
	f.set(func() { f.status = 0 })
	*clock = clock.Add(2 * time.Second)
	a.plusCheck()
	plusSettle(t, a, updates)
	if !a.plusUsable() || f.count() != sent+1 {
		t.Fatalf("after the backoff: err %v, %d requests", a.plus.err, f.count()-sent)
	}
	a.privacy.offline = true
	a.plusCheck()
	a.areasLLMChanged()
	if a.plus.checking || f.count() != sent+1 {
		t.Fatalf("offline: %d requests", f.count()-sent-1)
	}
}

// An ask asked for while one is under way, as a sign-out landing during it, runs once it lands, and only its answer is kept; but when the one under way got a 429, the one asked for waits out plusBackoff too.
func TestPlusAsksAgainForTheNewCredential(t *testing.T) {
	f := newPlusFake(t)
	f.set(func() { f.active = true })
	a, updates, clock := plusApp(t, f)
	a.plusCheck()
	a.everyapi.cred = nil
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, APIKey: "sk-refused-0123456789"}}
	a.plusCheck()
	if !a.plus.again {
		t.Fatal("the second ask was dropped")
	}
	onEngine(a, <-updates)
	if a.plus.known || !a.plus.checking || a.plus.gen != 0 {
		t.Fatalf("the first answer was kept: known %v, checking %v", a.plus.known, a.plus.checking)
	}
	plusSettle(t, a, updates)
	if a.plus.known || a.plusUsable() || a.plus.gen != 1 {
		t.Fatalf("the refused key: known %v, err %v", a.plus.known, a.plus.err)
	}

	f.set(func() { f.status = http.StatusTooManyRequests })
	sent := f.count()
	a.everyapi.cred = plusTestSignIn(plusLoginKey)
	a.plusCheck()
	a.everyapi.cred = nil
	a.plusCheck()
	if !a.plus.again {
		t.Fatal("the ask after the 429 was dropped before it landed")
	}
	onEngine(a, <-updates)
	if a.plus.checking || f.count() != sent+1 || !errors.Is(a.plus.err, everyapi.ErrRateLimited) || a.plus.gen != 2 {
		t.Fatalf("asked again right after a 429: checking %v, %d requests, err %v", a.plus.checking, f.count()-sent, a.plus.err)
	}
	f.set(func() { f.status = 0 })
	*clock = clock.Add(plusBackoff)
	a.plusCheck()
	plusSettle(t, a, updates)
	// The refused key is asked with twice, the second time renewed.
	if f.count() != sent+3 || a.plus.known || a.plus.err == nil {
		t.Fatalf("after the backoff: %d requests, known %v, err %v", f.count()-sent, a.plus.known, a.plus.err)
	}
}

// plusOfferAnswer is GET /api/kando/plus for an account without Kando Plus that EveryAPI offers it to, with its price, the pages of the law and where it is bought.
const plusOfferAnswer = `{"active":false,"relay":{"quota_bytes":0,"used_bytes":0},"offer":{"plan_id":7,"plan_name":"Kando Plus","price_display":"$4.99","tax_included":true,"billing_period":"month","allowance_usd":5,"relay_quota_bytes":10737418240,"legal_seller":"Example Seller","terms_url":"https://example.com/terms","tokushoho_url":"https://example.com/tokushoho","refund_url":"https://example.com/refund","purchase_url":"https://example.com/buy?plan=7"},"manage_url":"https://example.com/manage"}`

// plusPageApp is plusApp with the window, for the tests that open Settings › 会员.
func plusPageApp(t *testing.T, f *plusFake) (*app, *nsgotest.App, chan func(), *time.Time) {
	t.Helper()
	a, tt, updates := newTestApp(t, media.Tools{Translator: media.ChatTranslator{BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-deepseek-0123456789"}})
	clock := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	a.plus.now = func() time.Time { return clock }
	a.everyapi.cfg = everyapi.Config{APIBase: f.URL}
	a.everyapi.cred = plusTestSignIn(plusLoginKey)
	service := plusServiceAPI
	plusServiceAPI = f.URL
	t.Cleanup(func() { plusServiceAPI = service })
	return a, tt, updates, &clock
}

// Settings › 会员 asks EveryAPI as it opens, once each time, with the AI service's EveryAPI key too, which the automatic asks leave alone; offline mode asks nothing and shows nothing EveryAPI said.
func TestPlusPageAsksAsItOpens(t *testing.T) {
	f := newPlusFake(t)
	f.set(func() { f.active = true })
	a, tt, updates, _ := plusPageApp(t, f)
	a.everyapi.cred = nil
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, APIKey: plusLoginKey}}
	a.areasLLMChanged()
	if a.plus.checking || f.count() != 0 {
		t.Fatalf("asked with a key typed for translation: %d requests", f.count())
	}
	tt = settingsOpenAt(a, tt, settings.SectionPlus)
	plusSettle(t, a, updates)
	refresh(tt, a)
	x := a.PlusAccount()
	if f.count() != 1 || x.Mode != settings.PlusKey || !x.Asks || !x.Known || !x.Plus.Active || x.OtherService {
		t.Fatalf("%d requests, account %+v", f.count(), x)
	}
	if !tt.Exists("id:settings-plus-status") || !tt.Exists("id:settings-plus-key") {
		t.Fatalf("texts %q", tt.Texts())
	}
	// Staying on the page asks no more; opening it again asks again.
	refresh(tt, a)
	a.OpenSettings(settings.SectionGeneral)
	refresh(tt, a)
	if f.count() != 1 {
		t.Fatalf("%d requests while the page stayed", f.count())
	}
	a.OpenSettings(settings.SectionPlus)
	refresh(tt, a)
	plusSettle(t, a, updates)
	if f.count() != 2 {
		t.Fatalf("%d requests after opening it again", f.count())
	}
	a.privacy.offline = true
	a.OpenSettings(settings.SectionGeneral)
	refresh(tt, a)
	a.OpenSettings(settings.SectionPlus)
	refresh(tt, a)
	if a.plus.checking || f.count() != 2 {
		t.Fatalf("offline: %d requests", f.count()-2)
	}
	if x := a.PlusAccount(); x.Mode != settings.PlusOffline || x.Plus.Active || !tt.Exists("id:settings-plus-offline") || tt.Exists("id:settings-plus-status") {
		t.Fatalf("offline: account %+v, texts %q", x, tt.Texts())
	}
}

// Where the account comes from: Kando's own sign-in whatever the AI service, which then says the allowance goes unused, and beside it the AI service's key, which the AI service pays with first; a key from the environment; the everyapi program's sign-in.
func TestPlusAccountModes(t *testing.T) {
	f := newPlusFake(t)
	a, _, _, _ := plusPageApp(t, f)
	a.everyapi.signedIn = true
	if x := a.PlusAccount(); x.Mode != settings.PlusSignIn || !x.Asks || !x.OtherService || !x.EveryAPI.SignedIn {
		t.Fatalf("signed in with another AI service: %+v", x)
	}
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, APIKey: "sk-typed-0123456789"}}
	if x := a.PlusAccount(); x.Mode != settings.PlusSignIn || !x.Asks || x.ServiceKey != settings.PlusKey || x.OtherService {
		t.Fatalf("signed in with a key for the AI service: %+v", x)
	}
	a.everyapi.cred, a.everyapi.signedIn = nil, false
	if x := a.PlusAccount(); x.Mode != settings.PlusKey || x.ServiceKey != settings.PlusSignIn {
		t.Fatalf("the key alone: %+v", x)
	}
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: "https://api.deepseek.com/v1", APIKey: "sk-deepseek-0123456789"}}
	if x := a.PlusAccount(); x.Mode != settings.PlusSignIn || x.Asks {
		t.Fatalf("signed out: %+v", x)
	}
	t.Setenv("EVERYAPI_API_KEY", "sk-env-0123456789")
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, APIKey: "sk-env-0123456789"}}
	if x := a.PlusAccount(); x.Mode != settings.PlusEnv || !x.Asks || x.OtherService {
		t.Fatalf("a key from the environment: %+v", x)
	}
	a.pipeline = media.Tools{Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, CredentialSource: media.CredentialCLI}}
	if x := a.PlusAccount(); x.Mode != settings.PlusCLI || !x.Asks {
		t.Fatalf("the everyapi program: %+v", x)
	}
}

// 开通 opens the offer's page on EveryAPI's dashboard, and the page asks again every plusPollEvery while it shows, until plusPollFor passed, or EveryAPI answered 429; kando://plus, the dashboard's way back, opens 会员 and asks at once.
func TestPlusPurchaseAndComingBack(t *testing.T) {
	f := newPlusFake(t)
	f.set(func() { f.body = plusOfferAnswer })
	a, tt, updates, clock := plusPageApp(t, f)
	tt = settingsOpenAt(a, tt, settings.SectionPlus)
	plusSettle(t, a, updates)
	refresh(tt, a)
	if !tt.Exists("id:settings-plus-purchase") || !tt.Exists("id:settings-plus-compare-price") {
		t.Fatalf("texts %q", tt.Texts())
	}
	tt.Press("id:settings-plus-purchase")
	refresh(tt, a)
	if !slices.Contains(tt.OpenedURLs, "https://example.com/buy?plan=7") || a.plus.awaitUntil.IsZero() || a.plus.pollStop == nil {
		t.Fatalf("opened %q, await until %v", tt.OpenedURLs, a.plus.awaitUntil)
	}
	tt.Press("id:settings-plus-terms")
	if !slices.Contains(tt.OpenedURLs, "https://example.com/terms") {
		t.Fatalf("opened %q", tt.OpenedURLs)
	}
	// The scheduled ask fires on the window's clock.
	sent := f.count()
	*clock = clock.Add(plusPollEvery)
	tt.Advance(plusPollEvery)
	plusSettle(t, a, updates)
	if f.count() != sent+1 || a.plus.pollStop == nil {
		t.Fatalf("the poll: %d requests", f.count()-sent)
	}
	*clock = clock.Add(plusPollFor)
	a.plusPoll()
	if a.plus.checking || f.count() != sent+1 || !a.plus.awaitUntil.IsZero() || a.plus.pollStop != nil {
		t.Fatalf("after plusPollFor: %d requests, await until %v", f.count()-sent-1, a.plus.awaitUntil)
	}
	// A 429 ends the asks.
	tt.Press("id:settings-plus-purchase")
	f.set(func() { f.status = http.StatusTooManyRequests })
	*clock = clock.Add(plusPollEvery)
	a.plusPoll()
	plusSettle(t, a, updates)
	*clock = clock.Add(plusPollEvery)
	sent = f.count()
	a.plusPoll()
	if a.plus.checking || f.count() != sent || a.plus.pollStop != nil {
		t.Fatalf("after a 429: %d requests", f.count()-sent)
	}
	// A 429 from before 开通 was pressed again leaves the new asks alone.
	f.set(func() { f.status = 0 })
	*clock = clock.Add(plusBackoff)
	tt.Press("id:settings-plus-purchase")
	*clock = clock.Add(plusPollEvery)
	sent = f.count()
	a.plusPoll()
	plusSettle(t, a, updates)
	if f.count() != sent+1 || a.plus.pollStop == nil {
		t.Fatalf("after an earlier 429: %d requests", f.count()-sent)
	}
	// An answer that changed from the one shown when 开通 was pressed ends the asks.
	f.set(func() {
		f.body = `{"active":true,"plan_name":"Kando Plus","relay":{"quota_bytes":10737418240,"used_bytes":0},"offer":null,"manage_url":"https://example.com/manage"}`
	})
	*clock = clock.Add(plusPollEvery)
	a.plusPoll()
	plusSettle(t, a, updates)
	*clock = clock.Add(plusPollEvery)
	sent = f.count()
	a.plusPoll()
	if a.plus.checking || f.count() != sent || a.plus.pollStop != nil {
		t.Fatalf("after the answer changed: %d requests", f.count()-sent)
	}
	// Bought: the dashboard comes back with kando://plus, from another section.
	f.set(func() {
		f.status = 0
		f.body = `{"active":true,"plan_name":"Kando Plus","renews_at":1767225600,"ai_allowance":{"total":2500000,"used":0,"rollover":0,"quota_per_unit":500000},"relay":{"quota_bytes":10737418240,"used_bytes":0},"offer":null,"manage_url":"https://example.com/manage"}`
	})
	*clock = clock.Add(plusBackoff)
	a.OpenSettings(settings.SectionGeneral)
	refresh(tt, a)
	sent = f.count()
	a.areasOpenLinks([]string{"kando://add?url=https://example.com/v", "kando://plus"})
	wantSettings(t, a, settings.SectionPlus)
	refresh(tt, a)
	plusSettle(t, a, updates)
	refresh(tt, a)
	if f.count() != sent+1 {
		t.Fatalf("kando://plus sent %d requests", f.count()-sent)
	}
	if !a.plusUsable() || !tt.Exists("id:settings-plus-allowance") || tt.Exists("id:settings-plus-purchase") {
		t.Fatalf("back with Plus: usable %v, texts %q", a.plusUsable(), tt.Texts())
	}
	// Leaving the page stops the asks.
	tt.Press("id:settings-plus-manage")
	if !slices.Contains(tt.OpenedURLs, "https://example.com/manage") || a.plus.pollStop == nil {
		t.Fatalf("opened %q", tt.OpenedURLs)
	}
	a.OpenSettings(settings.SectionGeneral)
	refresh(tt, a)
	if a.plus.pollStop != nil || !a.plus.awaitUntil.IsZero() {
		t.Fatal("the asks went on after the page closed")
	}
}

// The app menu's 会员… opens Settings › 会员; it has no key, so the shortcut table lists it nowhere else.
func TestPlusMenu(t *testing.T) {
	a, _, _ := newTestApp(t, &fakePipeline{})
	it := findMenuItem(t, a.menuBar(a.cx), "看懂", "会员…")
	if it.Shortcut != "" || it.OnSelect == nil {
		t.Fatalf("会员…: %+v", it)
	}
	onEngine(a, it.OnSelect)
	wantSettings(t, a, settings.SectionPlus)
}
