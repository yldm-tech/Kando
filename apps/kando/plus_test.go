package main

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	gosync "sync"
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/packages/media"
)

// plusLoginKey is the key of Kando's own sign-in in these tests.
const plusLoginKey = "sk-login-0123456789abcdef"

// plusTestSignIn is Kando's own EveryAPI sign-in holding key, read and usable, which renews nothing while it is not refused.
func plusTestSignIn(key string) *everyapiCred {
	cred := newEveryapiCred()
	cred.ready(everyapi.NewSession(everyapi.Config{}, everyapi.Tokens{Key: key, Refresh: "rt-" + key}, everyapi.SessionHooks{}), nil)
	return cred
}

// plusFake is GET /api/kando/plus for plusLoginKey: active the account's Kando Plus, status what it fails with, 0 for none. requests counts what reached it.
type plusFake struct {
	*httptest.Server
	mu       gosync.Mutex
	active   bool
	status   int
	requests int
}

func newPlusFake(t *testing.T) *plusFake {
	f := &plusFake{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests++
		switch {
		case r.URL.Path != "/api/kando/plus":
			w.WriteHeader(http.StatusNotFound)
		case r.Header.Get("Authorization") != "Bearer "+plusLoginKey:
			w.WriteHeader(http.StatusUnauthorized)
		case f.status != 0:
			w.WriteHeader(f.status)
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
