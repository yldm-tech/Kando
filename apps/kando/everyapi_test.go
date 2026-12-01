package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/feedback"
	"kando/apps/kando/films"
	"kando/apps/kando/jobfailure"
	"kando/apps/kando/kandocloud"
	"kando/apps/kando/locales"
	"kando/apps/kando/locales/testlocale"
	"kando/apps/kando/settings"
	"kando/apps/kando/settings/sectionid"
	"kando/apps/kando/sidebar"
	"kando/packages/core"
	"kando/packages/media"
	psync "kando/packages/sync"

	ns "github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

// fakeEveryAPI is EveryAPI's OAuth server and account summary as the app uses them: /authorize approves at once and sends the browser back with a code, the token endpoint trades it and rotates the refresh token on every use, revoking the whole sign-in when a used one comes back, /revoke ends a sign-in, and /api/usage/account says what the account has. It counts every request, so a test can tell nothing was sent.
type fakeEveryAPI struct {
	*httptest.Server
	mu        sync.Mutex
	next      int
	refreshes map[string]bool
	keys      map[string]bool
	// revoked is the whole sign-in ended, as reuse detection does; /revoke ends only the sign-in of the token it was given, as EveryAPI revokes one refresh family, so a stopped sign-in given back does not end the one after it.
	revoked bool
	// revokedTokens are the refresh tokens /revoke was given; keyOf is the key each refresh token came with.
	revokedTokens map[string]bool
	keyOf         map[string]string
	refreshed     atomic.Int32
	requests      atomic.Int32
	quota         int64
}

func newFakeEveryAPI(t *testing.T) *fakeEveryAPI {
	f := &fakeEveryAPI{refreshes: map[string]bool{}, keys: map[string]bool{}, revokedTokens: map[string]bool{}, keyOf: map[string]string{}, quota: 6_200_000}
	mux := http.NewServeMux()
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		back, _ := url.Parse(q.Get("redirect_uri"))
		values := back.Query()
		values.Set("code", "code-1")
		values.Set("state", q.Get("state"))
		back.RawQuery = values.Encode()
		http.Redirect(w, r, back.String(), http.StatusFound)
	})
	mux.HandleFunc("/api/oauth2/token", f.token)
	mux.HandleFunc("/api/oauth2/revoke", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		if token := r.PostFormValue("token"); f.keyOf[token] != "" {
			f.revokedTokens[token] = true
			f.refreshes[token], f.keys[f.keyOf[token]] = false, false
		}
		f.mu.Unlock()
		fmt.Fprint(w, `{}`)
	})
	mux.HandleFunc("/api/usage/account", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); !f.keys[key] || f.revoked {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"success":false}`)
			return
		}
		fmt.Fprintf(w, `{"success":true,"data":{"username":"mika","display_name":"Mika","wallet":{"quota":%d,"currency":"USD"},"pricing":{"quota_per_unit":500000}}}`, f.quota)
	})
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(f.Close)
	return f
}

// mint gives a new key and refresh token; f.mu is held.
func (f *fakeEveryAPI) mint() everyapi.Tokens {
	f.next++
	t := everyapi.Tokens{Key: fmt.Sprintf("sk-everyapi-%02d0123456789abcdef", f.next), Refresh: fmt.Sprintf("rt%02dsecretrefreshtoken0123456789", f.next)}
	f.keys[t.Key], f.refreshes[t.Refresh], f.keyOf[t.Refresh] = true, true, t.Key
	return t
}

// signIn is a sign-in the server gave, as one kept from an earlier launch.
func (f *fakeEveryAPI) signIn() everyapi.Tokens {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.mint()
}

func (f *fakeEveryAPI) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(status int, body map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	switch r.PostFormValue("grant_type") {
	case "refresh_token":
		f.refreshed.Add(1)
		usable, known := f.refreshes[r.PostFormValue("refresh_token")]
		if !known || !usable || f.revoked {
			f.revoked = f.revoked || known
			reply(http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		f.refreshes[r.PostFormValue("refresh_token")] = false
	case "authorization_code":
	default:
		reply(http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
		return
	}
	t := f.mint()
	reply(http.StatusOK, map[string]any{"access_token": t.Key, "token_type": "bearer", "expires_in": 7776000, "refresh_token": t.Refresh})
}

// memoryVault keeps the sign-in in memory as the secure store would; fail, when set, is what writing a refresh token fails with, and unavailable makes every call fail as a system without a secure store does.
type memoryVault struct {
	mu          sync.Mutex
	items       map[string]string
	fail        error
	unavailable bool
}

func (v *memoryVault) Get(account string) (string, bool, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.unavailable {
		return "", false, ns.ErrSecretsUnavailable
	}
	s, ok := v.items[account]
	return s, ok, nil
}

func (v *memoryVault) Set(account, value string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.unavailable {
		return ns.ErrSecretsUnavailable
	}
	if v.fail != nil && account == everyapiAccountRefresh {
		return v.fail
	}
	v.items[account] = value
	return nil
}

func (v *memoryVault) Delete(account string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.unavailable {
		return ns.ErrSecretsUnavailable
	}
	delete(v.items, account)
	return nil
}

func (v *memoryVault) get(account string) string {
	s, _, _ := v.Get(account)
	return s
}

// everyapiTestApp starts the app with EveryAPI as its AI service, without a key, its sign-in going to f and kept in vault; cli, when set, is the everyapi program the tools found.
func everyapiTestApp(t *testing.T, f *fakeEveryAPI, vault *memoryVault, cli string) (*app, *nsgotest.App, chan func()) {
	t.Helper()
	llmEnv(t, "", "", "")
	tools := media.Tools{EveryAPI: cli, Translator: media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, Model: media.EveryAPIModel}}.UseEveryAPICLI()
	a, tt, updates := newTestApp(t, tools)
	a.syncLLM(tools)
	a.everyapi.cfg = everyapi.Config{APIBase: f.URL, WebBase: f.URL, DeviceName: "Test Mac", Client: f.Client()}
	a.everyapi.vault = func() everyapiVault { return vault }
	return a, tt, updates
}

// browseTo stands in for the browser: it opens the page the app asks it to, following the sign-in page back to the app's loopback address.
func browseTo(t *testing.T) {
	t.Helper()
	saved := openExternal
	openExternal = func(_ *ns.Scope, link string, done func(bool)) {
		go func() {
			if res, err := http.Get(link); err == nil {
				res.Body.Close()
			}
		}()
		done(true)
	}
	t.Cleanup(func() { openExternal = saved })
}

func pipelineTranslator(a *app) media.ChatTranslator {
	tools, _ := a.pipeline.(media.Tools)
	return tools.Translator
}

// TestEveryAPISignInAndOut checks the sign-in: while the everyapi program's sign-in pays, Settings › AI 服务 shows that account with 改为在看懂内登录, which asks first; 继续 opens EveryAPI's page in the browser, the sign-in is kept in the secure store, not settings.json, and EveryAPI then translates with the account's key; the page shows the account's name and balance. A key typed comes before the sign-in, and clearing it brings the sign-in back. 退出 signs out at EveryAPI and in the store, and EveryAPI falls back to the everyapi program's sign-in.
func TestEveryAPISignInAndOut(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	browseTo(t)
	a, tt, updates := everyapiTestApp(t, f, vault, "/opt/bin/everyapi")
	msgs := testlocale.Messages()
	page := settingsOpenAt(a, tt, settings.SectionAI)
	if !page.Exists("id:settings-everyapi-key") || page.Exists("id:settings-everyapi-signin") || page.Exists("id:settings-everyapi-get") {
		t.Fatalf("signed out with the program: %q", page.Texts())
	}
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	if a.everyapi.signingIn || !hasText(page, msgs.EveryAPISwitchCLIMessage()) {
		t.Fatalf("改为在看懂内登录 signed in before asking: %q", page.Texts())
	}
	page.Press("id:settings-everyapi-switch-ok")
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.signedIn && a.everyapi.haveSummary })
	page = settingsOpenAt(a, tt, settings.SectionAI)
	tr := pipelineTranslator(a)
	if tr.CredentialSource != media.CredentialLogin || tr.APIKey != "" {
		t.Fatalf("translator source %v key %q", tr.CredentialSource, tr.APIKey)
	}
	endpoint, err := tr.Credential(context.Background(), false)
	if err != nil || endpoint.BaseURL != media.EveryAPIBaseURL || endpoint.APIKey != vault.get(everyapiAccountKey) || vault.get(everyapiAccountRefresh) == "" {
		t.Fatalf("credential %+v, %v; vault %v", endpoint, err, vault.items)
	}
	var saved savedSettings
	a.saveEveryAPI(&saved)
	if !saved.EveryAPISignedIn || saved.EveryAPIName != "Mika" || saved.EveryAPIFallbackKey != "" || saved.EveryAPIFallbackRefresh != "" {
		t.Fatalf("settings.json keeps %+v", saved.savedEveryAPI)
	}
	if !hasText(page, msgs.EveryAPIAccountLine("Mika", "$12.40")) || !page.Exists("id:settings-everyapi-topup") {
		t.Fatalf("signed in: %q", page.Texts())
	}

	// A key comes first; without it the sign-in is back.
	*a.LLMKey() = "sk-typed-key"
	a.ApplyLLM()
	if tr := pipelineTranslator(a); tr.Credential != nil || tr.APIKey != "sk-typed-key" {
		t.Fatalf("with a key: source %v key %q", tr.CredentialSource, tr.APIKey)
	}
	*a.LLMKey() = ""
	a.ApplyLLM()
	if tr := pipelineTranslator(a); tr.CredentialSource != media.CredentialLogin {
		t.Fatalf("without the key: source %v", tr.CredentialSource)
	}

	refresh(tt, a)
	page.Press("id:settings-everyapi-signout")
	if tr := pipelineTranslator(a); tr.CredentialSource != media.CredentialCLI || a.everyapi.signedIn {
		t.Fatalf("signed out: source %v, signed in %v", tr.CredentialSource, a.everyapi.signedIn)
	}
	deadline := time.Now().Add(5 * time.Second)
	for !(func() bool { f.mu.Lock(); defer f.mu.Unlock(); return len(f.revokedTokens) > 0 }()) || vault.get(everyapiAccountRefresh) != "" {
		if time.Now().After(deadline) {
			t.Fatalf("signing out did not revoke the sign-in or delete it: vault %v", vault.items)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestEveryAPIStartupWaitsForTheStoredSignIn checks a launch with the sign-in kept from before: restore gives the pipeline the sign-in from settings.json alone, the sidebar says it is checking it rather than that it is missing, and a job's check of the AI service started before the store was read waits for it and goes on with the account's key once it is, as a job left waiting at the last quit resumes.
func TestEveryAPIStartupWaitsForTheStoredSignIn(t *testing.T) {
	f := newFakeEveryAPI(t)
	tokens := f.signIn()
	vault := &memoryVault{items: map[string]string{everyapiAccountKey: tokens.Key, everyapiAccountRefresh: tokens.Refresh}}
	a, _, updates := everyapiTestApp(t, f, vault, "")
	tools := toolsInstalled
	tools.WhisperModel = filepath.Join(t.TempDir(), "ggml-base.bin")
	if err := os.WriteFile(tools.WhisperModel, []byte("model"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools.Translator = media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, Model: media.EveryAPIModel}
	a.pipeline = tools.UseEveryAPICLI()
	a.restoreEveryAPI(savedSettings{savedEveryAPI: savedEveryAPI{EveryAPISignedIn: true, EveryAPIName: "Mika"}})
	if tr := pipelineTranslator(a); tr.CredentialSource != media.CredentialLogin {
		t.Fatalf("restored source %v", tr.CredentialSource)
	}
	a.checkReadiness(true)
	if a.side.ready.status.State != sidebar.Checking {
		t.Fatalf("readiness before the store was read: %+v", a.side.ready.status)
	}
	if acc := a.everyapiAccount(); !acc.Loading || acc.SignedIn {
		t.Fatalf("page before the store was read: %+v", acc)
	}
	checked := make(chan error, 1)
	pipeline := a.pipeline.(media.Tools)
	go func() { checked <- pipeline.CheckTranslate() }()
	select {
	case err := <-checked:
		t.Fatalf("the check did not wait for the sign-in: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	a.everyapiLoad()
	applyNext(t, updates)
	if err := <-checked; err != nil {
		t.Fatalf("CheckTranslate = %v", err)
	}
	if endpoint, err := pipeline.Translator.Credential(context.Background(), false); err != nil || endpoint.APIKey != tokens.Key {
		t.Fatalf("credential %+v, %v", endpoint, err)
	}
	if !a.everyapi.loaded || !a.everyapiAccount().SignedIn {
		t.Fatalf("after loading: %+v", a.everyapiAccount())
	}
}

// TestEveryAPIStoredSignInMissing checks that a sign-in settings.json says Kando holds but the store does not have says so, in words that name no command-line program, rather than falling back to another account.
func TestEveryAPIStoredSignInMissing(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	a, _, updates := everyapiTestApp(t, f, vault, "/opt/bin/everyapi")
	a.restoreEveryAPI(savedSettings{savedEveryAPI: savedEveryAPI{EveryAPISignedIn: true}})
	a.everyapiLoad()
	applyNext(t, updates)
	tr := pipelineTranslator(a)
	_, err := tr.Credential(context.Background(), false)
	if !errors.Is(err, media.ErrEveryAPILoginMissing) || strings.Contains(err.Error(), "everyapi auth") || tr.CredentialSource != media.CredentialLogin {
		t.Fatalf("source %v, err %v", tr.CredentialSource, err)
	}
	if acc := a.everyapiAccount(); acc.SignedIn || acc.Problem != settings.EveryAPILoginMissing {
		t.Fatalf("page: %+v", acc)
	}
}

// everyapiSignedInWith signs the app in with tokens, as a sign-in that just finished.
func everyapiSignedInWith(a *app, tokens everyapi.Tokens) {
	a.everyapi.signInGen++
	a.everyapiSignedIn(a.everyapi.signInGen, tokens, false, nil)
}

// TestEveryAPIConcurrentRejectionsRenewOnce checks that requests refused with the same key at the same time renew it once through the pipeline's sign-in, keeping the new refresh token in the store before any of them gets the new key, and that a sign-in EveryAPI ended signs Kando out with the page saying so, falling back to no sign-in.
func TestEveryAPIConcurrentRejectionsRenewOnce(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	a, _, updates := everyapiTestApp(t, f, vault, "")
	tokens := f.signIn()
	everyapiSignedInWith(a, tokens)
	tr := pipelineTranslator(a)
	const n = 6
	var wg sync.WaitGroup
	keys := make([]string, n)
	for i := range n {
		wg.Go(func() {
			endpoint, err := tr.Renew(context.Background(), media.Endpoint{BaseURL: media.EveryAPIBaseURL, APIKey: tokens.Key})
			if err != nil {
				t.Error(err)
				return
			}
			if vault.get(everyapiAccountKey) != endpoint.APIKey {
				t.Error("a renewed key was handed out before it was kept")
			}
			keys[i] = endpoint.APIKey
		})
	}
	wg.Wait()
	if got := f.refreshed.Load(); got != 1 {
		t.Fatalf("renewed %d times, want once", got)
	}
	for _, k := range keys {
		if k == tokens.Key || k != keys[0] {
			t.Fatalf("keys %v", keys)
		}
	}

	// EveryAPI ends the sign-in: the request says to sign in again, and Kando signs out.
	f.mu.Lock()
	f.revoked = true
	f.mu.Unlock()
	_, err := tr.Renew(context.Background(), media.Endpoint{APIKey: keys[0]})
	if !errors.Is(err, media.ErrEveryAPILoginSignedOut) {
		t.Fatalf("err = %v", err)
	}
	for a.everyapi.signedIn {
		applyNext(t, updates)
	}
	if acc := a.everyapiAccount(); acc.Problem != settings.EveryAPIEnded || !pipelineTranslator(a).EveryAPIUnsigned() {
		t.Fatalf("after the sign-in ended: %+v", acc)
	}
}

// TestEveryAPIRenewalNotKept checks that a renewed sign-in the store would not take still translates, and the page says the sign-in may not survive a restart.
func TestEveryAPIRenewalNotKept(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	a, tt, updates := everyapiTestApp(t, f, vault, "")
	tokens := f.signIn()
	everyapiSignedInWith(a, tokens)
	vault.mu.Lock()
	vault.fail = errors.New("the keychain refused")
	vault.mu.Unlock()
	endpoint, err := pipelineTranslator(a).Renew(context.Background(), media.Endpoint{APIKey: tokens.Key})
	if err != nil || endpoint.APIKey == tokens.Key {
		t.Fatalf("renewed %+v, %v", endpoint, err)
	}
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.notSaved })
	page := settingsOpenAt(a, tt, settings.SectionAI)
	if !hasText(page, testlocale.Messages().EveryAPINotSaved()) {
		t.Fatalf("page: %q", page.Texts())
	}
}

// TestEveryAPIWithoutSecureStore checks that where the system has no secure store the sign-in is kept in settings.json, and read back from it at the next launch.
func TestEveryAPIWithoutSecureStore(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}, unavailable: true}
	browseTo(t)
	a, tt, updates := everyapiTestApp(t, f, vault, "")
	page := settingsOpenAt(a, tt, settings.SectionAI)
	page.Press("id:settings-everyapi-signin")
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.signedIn })
	var saved savedSettings
	a.saveEveryAPI(&saved)
	saved.clean()
	if !strings.HasPrefix(saved.EveryAPIFallbackKey, "sk-") || saved.EveryAPIFallbackRefresh == "" {
		t.Fatalf("settings.json keeps %+v", saved.savedEveryAPI)
	}
	b, _, later := everyapiTestApp(t, f, vault, "")
	b.restoreEveryAPI(saved)
	b.everyapiLoad()
	applyNext(t, later)
	if endpoint, err := pipelineTranslator(b).Credential(context.Background(), false); err != nil || endpoint.APIKey != saved.EveryAPIFallbackKey {
		t.Fatalf("next launch: %+v, %v", endpoint, err)
	}
}

// TestEveryAPISecretsAreScrubbed checks that a feedback issue carries neither the key nor the refresh token of the sign-in, wherever they appear.
func TestEveryAPISecretsAreScrubbed(t *testing.T) {
	f := newFakeEveryAPI(t)
	a, _, _ := everyapiTestApp(t, f, &memoryVault{items: map[string]string{}}, "")
	tokens := f.signIn()
	everyapiSignedInWith(a, tokens)
	a.everyapi.fallback = everyapi.Tokens{Key: "sk-fallback-0123456789abcdef", Refresh: "fallbackrefreshtoken"}
	text := fmt.Sprintf("renewing with %s failed for %s, then %s and %s", tokens.Refresh, tokens.Key, a.everyapi.fallback.Refresh, a.everyapi.fallback.Key)
	clean := a.feedbackScrubber().Clean(text)
	for _, secret := range []string{tokens.Refresh, tokens.Key, "fallbackrefreshtoken", "sk-fallback"} {
		if strings.Contains(clean, secret) {
			t.Fatalf("%q kept %q", clean, secret)
		}
	}
	if got := (feedback.Scrubber{}).Clean("key sk-everyapi-0123456789abcdefghij"); strings.Contains(got, "sk-everyapi-0123") {
		t.Fatalf("an sk- key without the app's secrets: %q", got)
	}
}

// TestEveryAPIOfflineSendsNothing checks that in offline mode signing in, asking what the account has and signing out send EveryAPI nothing.
func TestEveryAPIOfflineSendsNothing(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	browseTo(t)
	a, tt, updates := everyapiTestApp(t, f, vault, "")
	everyapiSignedInWith(a, f.signIn())
	// Signing in asks what the account has; that lands before the count is taken, so it is not counted as sent offline.
	timeout := time.After(10 * time.Second)
	for a.everyapi.summaryLoading {
		select {
		case fn := <-updates:
			onEngine(a, fn)
		case <-timeout:
			t.Fatal("what the account has was not answered")
		}
	}
	a.privacySetOffline(true)
	sent := f.requests.Load()
	a.everyapiRefresh()
	a.everyapiSignIn()
	if a.everyapi.signingIn || a.everyapi.summaryLoading {
		t.Fatalf("offline: signing in %v, asking %v", a.everyapi.signingIn, a.everyapi.summaryLoading)
	}
	page := settingsOpenAt(a, tt, settings.SectionAI)
	page.Press("id:settings-everyapi-signout")
	time.Sleep(300 * time.Millisecond)
	if got := f.requests.Load(); got != sent {
		t.Fatalf("offline mode sent %d requests", got-sent)
	}
}

// TestEveryAPIOutOfCreditOffersTopUp checks that the card of a job EveryAPI refused because the wallet is empty offers 充值, which opens the account's top-up page, while one whose plan allowance is spent, or another service's, does not.
func TestEveryAPIOutOfCreditOffersTopUp(t *testing.T) {
	f := newFakeEveryAPI(t)
	a, _, _ := everyapiTestApp(t, f, &memoryVault{items: map[string]string{}}, "")
	var opened []string
	saved := openExternal
	openExternal = func(_ *ns.Scope, link string, done func(bool)) {
		opened = append(opened, link)
		done(true)
	}
	t.Cleanup(func() { openExternal = saved })
	refused := func(reason string) core.Job {
		body := `{"error":{"code":"insufficient_user_quota","quota_reason":"` + reason + `"}}`
		return core.Job{ID: "job-" + reason, Source: "https://example.com/v", Stage: core.StageFailed, Err: &media.StageError{Stage: media.StageTranslate, Err: errors.New("translation API returned 403 Forbidden: " + body)}}
	}
	wallet := refused(media.QuotaBalance)
	a.library.Upsert(wallet)
	r, ok := a.FailureRemedy(films.Film{JobID: wallet.ID})
	if !ok || len(r.Actions) == 0 || r.Actions[0].ID != remedyTopUp || r.Actions[0].Label != testlocale.Messages().EveryAPITopUp() {
		t.Fatalf("empty wallet: %+v, %v", r, ok)
	}
	a.RunRemedy(films.Film{JobID: wallet.ID}, remedyTopUp)
	if len(opened) != 1 || opened[0] != f.URL+"/wallet" {
		t.Fatalf("opened %v", opened)
	}
	plan := refused(media.QuotaPlan)
	a.library.Upsert(plan)
	if r, ok := a.FailureRemedy(films.Film{JobID: plan.ID}); ok && len(r.Actions) > 0 && r.Actions[0].ID == remedyTopUp {
		t.Fatalf("spent plan offers a top-up: %+v", r)
	}
	tools := a.pipeline.(media.Tools)
	tools.Translator.BaseURL = "https://api.openai.com/v1"
	a.pipeline = tools
	if r, ok := a.FailureRemedy(films.Film{JobID: wallet.ID}); ok && len(r.Actions) > 0 && r.Actions[0].ID == remedyTopUp {
		t.Fatalf("another service offers EveryAPI's top-up: %+v", r)
	}
}

// everyapiRefusedJob is a job whose translation EveryAPI refused over money with reason as its quota_reason (media.QuotaBalance, media.QuotaPlan, media.QuotaKeyCap), as its 403 reads in the job's error.
func everyapiRefusedJob(reason string) core.Job {
	body := `{"error":{"code":"insufficient_user_quota","quota_reason":"` + reason + `"}}`
	return core.Job{ID: "job-" + reason, Source: "https://example.com/v", Stage: core.StageFailed, Err: &media.StageError{Stage: media.StageTranslate, Err: errors.New("translation API returned 403 Forbidden: " + body)}}
}

// TestEveryAPIPlanExhaustedOffersMembership checks that the card of a job refused because the plan's allowance is spent says so and offers 查看会员, which opens Settings › 会员, and 重试, while Kando Cloud's last answer says the Kando account's Kando Plus allowance is spent too, and once the settings window has that section; before it has, without that answer, and for another service's job, the card offers neither 查看会员 nor 充值.
func TestEveryAPIPlanExhaustedOffersMembership(t *testing.T) {
	f := newFakeEveryAPI(t)
	a, _, _ := everyapiTestApp(t, f, &memoryVault{items: map[string]string{}}, "")
	plan := everyapiRefusedJob(media.QuotaPlan)
	a.library.Upsert(plan)
	film := films.Film{JobID: plan.ID}
	saved := everyapiPlusShown
	t.Cleanup(func() { everyapiPlusShown = saved })
	everyapiPlusShown = func() bool { return true }
	offersPlus := func() bool {
		r, ok := a.FailureRemedy(film)
		return ok && slices.ContainsFunc(r.Actions, func(act films.RemedyAction) bool { return act.ID == remedyPlus || act.ID == remedyTopUp })
	}
	if offersPlus() {
		t.Fatal("offered 会员 without an answer about Kando Plus")
	}
	plusTestKnown(a, kandocloud.Plus{Active: true, Allowance: kandocloud.Allowance{TotalUSD: 5, UsedUSD: 2}})
	if offersPlus() {
		t.Fatal("offered 会员 with Kando Plus's allowance left")
	}
	plusTestKnown(a, kandocloud.Plus{Active: true, Allowance: kandocloud.Allowance{TotalUSD: 5, UsedUSD: 5}})
	everyapiPlusShown = func() bool { return false }
	if offersPlus() {
		t.Fatal("offered 会员 before the settings window has it")
	}
	everyapiPlusShown = func() bool { return true }
	m := testlocale.Messages()
	r, ok := a.FailureRemedy(film)
	if !ok || r.Headline != m.EveryAPIPlanExhausted() || len(r.Actions) != 2 || r.Actions[0].ID != remedyPlus || r.Actions[0].Label != m.EveryAPIViewPlus() || !r.Actions[0].Primary || r.Actions[1].ID != remedyRetry {
		t.Fatalf("spent plan: %+v, %v", r, ok)
	}
	a.RunRemedy(film, remedyPlus)
	// Until the settings window has 会员, OpenSettings opens 通用 in its place, which is why the card does not offer it then.
	want := sectionid.Plus
	if !settings.Known(want) {
		want = settings.SectionGeneral
	}
	wantSettings(t, a, want)
	wallet := everyapiRefusedJob(media.QuotaBalance)
	a.library.Upsert(wallet)
	if r, _ := a.FailureRemedy(films.Film{JobID: wallet.ID}); len(r.Actions) == 0 || r.Actions[0].ID != remedyTopUp {
		t.Fatalf("empty wallet: %+v", r)
	}
	tools := a.pipeline.(media.Tools)
	tools.Translator.BaseURL = "https://api.openai.com/v1"
	a.pipeline = tools
	if r, ok := a.FailureRemedy(film); ok && slices.ContainsFunc(r.Actions, func(act films.RemedyAction) bool { return act.ID == remedyPlus }) {
		t.Fatalf("another service offers 会员: %+v", r)
	}
}

// TestEveryAPIPlanExhaustedTellsPhonesNothing locks what a phone and the control socket are told of a job EveryAPI refused because the plan's allowance is spent: the phone gets the code of an AI service that refused the account with no message, and Hint, which the control socket and the desktop's message bar say, is what it says of any account out of credit. Neither carries the card's words of plans and membership in any language, a price or a link.
func TestEveryAPIPlanExhaustedTellsPhonesNothing(t *testing.T) {
	f := newFakeEveryAPI(t)
	a, _, _ := everyapiTestApp(t, f, &memoryVault{items: map[string]string{}}, "")
	saved := everyapiPlusShown
	t.Cleanup(func() { everyapiPlusShown = saved })
	everyapiPlusShown = func() bool { return true }
	job := everyapiRefusedJob(media.QuotaPlan)
	a.library.Upsert(job)
	var got psync.Job
	onEngine(a, func() { got = a.phoneJobOf(job) })
	if fl := got.Failure; fl == nil || fl.Code != psync.FailAIUnavailable || fl.Message != "" || fl.Remedy != psync.RemedyDesktop {
		t.Fatalf("the phone's failure %+v", got.Failure)
	}
	m := remoteMessages()
	hint, section := jobfailure.Hint(m, statusText(m, job), jobfailure.Of(job))
	if hint != m.PrecheckTranslateQuota() || section != sectionid.AI {
		t.Fatalf("Hint %q %q", hint, section)
	}
	told, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{string(told), hint} {
		for _, lang := range locales.Interface {
			lm := locales.In(lang)
			for _, words := range []string{lm.EveryAPIPlanExhausted(), lm.EveryAPIViewPlus(), lm.EveryAPITopUp(), lm.SettingsPhoneRelayHosted(), lm.SettingsPhoneRelayHostedNeedsPlus(), lm.SettingsPhoneRelayHostedSubscribe(), lm.SettingsPhoneRelayHostedUsage("1.2 GB", "50 GB"), lm.SettingsPhoneRelayHostedLapsed(), lm.SettingsPhoneRelayHostedFull(), lm.SettingsPhoneRelayHostedSignIn(), lm.SettingsPhoneRelayHostedUnavailable()} {
				if strings.Contains(said, words) {
					t.Errorf("%q says %s's %q", said, lang, words)
				}
			}
		}
	}
	// The job's own link is in what the phone is told; why it failed names no price, in any of the currencies the catalogs write, and no link.
	for _, why := range []string{got.Failure.Message, hint} {
		if everyapiPrice.MatchString(why) || strings.Contains(why, "://") {
			t.Errorf("%q names a price or a link", why)
		}
	}
}

// everyapiPrice matches a price as the catalogs write one: a currency sign, or a number followed by 元, 円 or 원.
var everyapiPrice = regexp.MustCompile(`[$¥￥₩€£]|[0-9][0-9.,]*\s*(元|円|원)`)

// TestEveryAPIPlanExhaustedIsNotOutOfCredit checks that a film left untranslated because the plan's allowance is spent is not taken for an empty wallet, as one that failed is not, while one left untranslated because the wallet is empty is.
func TestEveryAPIPlanExhaustedIsNotOutOfCredit(t *testing.T) {
	untranslated := func(reason string) core.Job {
		body := `{"error":{"code":"insufficient_user_quota","quota_reason":"` + reason + `"}}`
		return core.Job{ID: "job-" + reason, Stage: core.StageComplete, TranslationErr: "translation API returned 403 Forbidden: " + body}
	}
	if everyapiOutOfCredit(untranslated(media.QuotaPlan)) {
		t.Error("an untranslated film of a spent plan is out of credit")
	}
	if !everyapiOutOfCredit(untranslated(media.QuotaBalance)) {
		t.Error("an untranslated film of an empty wallet is not out of credit")
	}
	if everyapiOutOfCredit(everyapiRefusedJob(media.QuotaPlan)) {
		t.Error("a failed job of a spent plan is out of credit")
	}
}

// TestEveryAPIStaleSignInKeepsNothing checks the sign-in that was stopped while EveryAPI was already giving it tokens: the user cancels it and signs in again, the new sign-in finishes, and only then does the old one get its tokens. The old one keeps nothing where the sign-in is kept and gives its tokens back to EveryAPI, and the new sign-in stays the one the store and the pipeline hold.
func TestEveryAPIStaleSignInKeepsNothing(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	browseTo(t)
	release := make(chan struct{})
	entered := make(chan struct{})
	var calls atomic.Int32
	old := f.signIn()
	saved := everyapiLogin
	everyapiLogin = func(ctx context.Context, cfg everyapi.Config, b everyapi.Browser) (everyapi.Tokens, error) {
		if calls.Add(1) == 1 {
			// EveryAPI had answered already: the stop comes too late for this exchange.
			close(entered)
			<-release
			return old, nil
		}
		return saved(ctx, cfg, b)
	}
	t.Cleanup(func() { everyapiLogin = saved })
	a, tt, updates := everyapiTestApp(t, f, vault, "")
	page := settingsOpenAt(a, tt, settings.SectionAI)
	page.Press("id:settings-everyapi-signin")
	<-entered
	page.Press("id:settings-everyapi-cancel")
	page.Press("id:settings-everyapi-signin")
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.signedIn })
	current := vault.get(everyapiAccountRefresh)
	if current == "" || current == old.Refresh {
		t.Fatalf("the new sign-in was not kept: %v", vault.items)
	}
	close(release)
	revoked := func() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.revokedTokens[old.Refresh] }
	deadline := time.After(10 * time.Second)
	for !revoked() {
		select {
		case fn := <-updates:
			apply(tt, a, fn)
		case <-time.After(20 * time.Millisecond):
		case <-deadline:
			t.Fatal("the stopped sign-in did not give its tokens back")
		}
	}
	if got := vault.get(everyapiAccountRefresh); got != current {
		t.Fatalf("the store holds %q, want the new sign-in's %q", got, current)
	}
	endpoint, err := pipelineTranslator(a).Credential(context.Background(), false)
	if err != nil || endpoint.APIKey != vault.get(everyapiAccountKey) || endpoint.APIKey == old.Key || !a.everyapi.signedIn {
		t.Fatalf("credential %+v, %v", endpoint, err)
	}
}

// TestEveryAPISignInAgainIsCheckedAgain checks that signing in again after the sidebar's check found Kando's own sign-in failing, as one not found in the secure store, drops that answer: the new sign-in is checked, and the sidebar and the palette no longer say the old one is missing.
func TestEveryAPISignInAgainIsCheckedAgain(t *testing.T) {
	f := newFakeEveryAPI(t)
	vault := &memoryVault{items: map[string]string{}}
	a, tt, updates := everyapiTestApp(t, f, vault, "")
	tools := toolsInstalled
	tools.WhisperModel = filepath.Join(t.TempDir(), "ggml-base.bin")
	if err := os.WriteFile(tools.WhisperModel, []byte("model"), 0o644); err != nil {
		t.Fatal(err)
	}
	tools.Translator = media.ChatTranslator{BaseURL: media.EveryAPIBaseURL, Model: media.EveryAPIModel}
	a.pipeline = tools.UseEveryAPICLI()
	a.restoreEveryAPI(savedSettings{savedEveryAPI: savedEveryAPI{EveryAPISignedIn: true}})
	a.everyapiLoad()
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.loaded })
	a.checkReadiness(true)
	waitUntil(t, tt, a, updates, func() bool { return a.side.ready.signInDone })
	if err := a.signInFailed(pipelineTranslator(a)); !errors.Is(err, media.ErrEveryAPILoginMissing) {
		t.Fatalf("the missing sign-in checked as %v", err)
	}

	everyapiSignedInWith(a, f.signIn())
	waitUntil(t, tt, a, updates, func() bool { return a.side.ready.signInDone && !a.everyapi.summaryLoading })
	if err := a.signInFailed(pipelineTranslator(a)); err != nil {
		t.Fatalf("after signing in again the sign-in still checks as %v", err)
	}
	if a.side.ready.status.State != sidebar.Ready {
		t.Fatalf("readiness after signing in again: %+v", a.side.ready.status)
	}
}

// keyModeApp is everyapiTestApp with EveryAPI's own servers, where the AI service's key's account is asked, f too, and key, when set, typed on the AI page, f giving it the account's balance.
func keyModeApp(t *testing.T, f *fakeEveryAPI, vault *memoryVault, cli, key string) (*app, *nsgotest.App, chan func()) {
	t.Helper()
	a, tt, updates := everyapiTestApp(t, f, vault, cli)
	service := everyapiServiceAPI
	everyapiServiceAPI = f.URL
	t.Cleanup(func() { everyapiServiceAPI = service })
	if key != "" {
		f.mu.Lock()
		f.keys[key] = true
		f.mu.Unlock()
		*a.LLMKey() = key
		a.ApplyLLM()
	}
	return a, tt, updates
}

// The four things that pay for EveryAPI: Kando's own sign-in, which the AI page signs in and out with; an API Key typed, whose account the AI page shows by its balance alone, with 改为在看懂内登录; the same key from the environment, which Kando cannot forget, so nothing is offered; and the everyapi program's sign-in, which is offered to be replaced too.
func TestEveryAPIKeyModes(t *testing.T) {
	const key = "sk-pasted-0123456789abcdef"
	msgs := testlocale.Messages()
	f := newFakeEveryAPI(t)
	a, tt, updates := keyModeApp(t, f, &memoryVault{items: map[string]string{}}, "", "")
	page := settingsOpenAt(a, tt, settings.SectionAI)
	if a.everyapiKeyMode() != settings.KeyModeLogin || !page.Exists("id:settings-everyapi-signin") || page.Exists("id:settings-everyapi-key") {
		t.Fatalf("Kando's own sign-in: mode %v, %q", a.everyapiKeyMode(), page.Texts())
	}

	// A key typed while the AI page shows asks for its account at once.
	f.mu.Lock()
	f.keys[key] = true
	f.mu.Unlock()
	*a.LLMKey() = key
	a.ApplyLLM()
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.keySum.have })
	refresh(tt, a)
	if acc := a.everyapiAccount(); acc.KeyMode != settings.KeyModeKey || acc.SignedIn || acc.Balance != "$12.40" {
		t.Fatalf("a key: %+v", acc)
	}
	if !hasText(page, msgs.EveryAPIAccountLine("Mika", "$12.40")) || page.Exists("id:settings-everyapi-signin") || page.Exists("id:settings-everyapi-signout") || !page.Exists("id:settings-everyapi-topup") {
		t.Fatalf("a key on the AI page: %q", page.Texts())
	}
	page = settingsOpenAt(a, tt, settings.SectionAI)
	if !page.Exists("id:settings-everyapi-switch") || !hasText(page, msgs.EveryAPIAccountLine("Mika", "$12.40")) {
		t.Fatalf("a key offered to be replaced: %q", page.Texts())
	}

	// The same key from the environment: shown, never offered to be replaced.
	t.Setenv("EVERYAPI_API_KEY", key)
	refresh(tt, a)
	if a.everyapiKeyMode() != settings.KeyModeEnv || page.Exists("id:settings-everyapi-switch") || !hasText(page, msgs.EveryAPIAccountLine("Mika", "$12.40")) {
		t.Fatalf("a key from the environment: mode %v, %q", a.everyapiKeyMode(), page.Texts())
	}
	a.everyapiSwitchToSignIn()
	if a.everyapi.switchAsking {
		t.Fatal("a key from the environment asked to sign in instead")
	}

	// The everyapi program's sign-in, without a key.
	f2 := newFakeEveryAPI(t)
	b, btt, _ := keyModeApp(t, f2, &memoryVault{items: map[string]string{}}, "/opt/bin/everyapi", "")
	bpage := settingsOpenAt(b, btt, settings.SectionAI)
	if b.everyapiKeyMode() != settings.KeyModeCLI || !bpage.Exists("id:settings-everyapi-switch") || !hasText(bpage, msgs.EveryAPIUsingCLI()) {
		t.Fatalf("the everyapi program: mode %v, %q", b.everyapiKeyMode(), bpage.Texts())
	}
	bpage = settingsOpenAt(b, btt, settings.SectionAI)
	if !bpage.Exists("id:settings-everyapi-key") || bpage.Exists("id:settings-everyapi-signin") {
		t.Fatalf("the everyapi program on the AI page: %q", bpage.Texts())
	}
}

// 改为在看懂内登录 with a key typed asks first, and 取消 changes nothing; 继续 signs in, and only once the sign-in is held both keys saved for EveryAPI go, the one in use and the one kept for when EveryAPI is chosen again, and settings.json keeps neither. A sign-in that fails keeps them.
func TestEveryAPISwitchFromKey(t *testing.T) {
	const key = "sk-pasted-0123456789abcdef"
	msgs := testlocale.Messages()
	f := newFakeEveryAPI(t)
	browseTo(t)
	a, tt, updates := keyModeApp(t, f, &memoryVault{items: map[string]string{}}, "", key)
	a.prefs.llmServices = map[string]savedLLMService{everyapiPreset: {BaseURL: media.EveryAPIBaseURL, Model: media.EveryAPIModel, APIKey: "sk-older-0123456789abcdef"}}
	page := settingsOpenAt(a, tt, settings.SectionAI)
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	if !page.Exists("id:settings-everyapi-switch-confirm") || !hasText(page, msgs.EveryAPISwitchKeyMessage()) || a.everyapi.signingIn || !a.modalOpen() {
		t.Fatalf("asking: modal %v, %q", a.modalOpen(), page.Texts())
	}
	page.Press("id:settings-everyapi-switch-cancel")
	refresh(tt, a)
	if a.everyapi.switchAsking || a.everyapi.signingIn || pipelineTranslator(a).APIKey != key || a.modalOpen() {
		t.Fatalf("取消 changed something: asking %v, signing in %v, key %q, modal %v", a.everyapi.switchAsking, a.everyapi.signingIn, pipelineTranslator(a).APIKey, a.modalOpen())
	}
	keptBoth := func(what string) {
		t.Helper()
		if a.everyapi.signedIn || a.everyapi.switchPending || pipelineTranslator(a).APIKey != key || a.prefs.llmServices[everyapiPreset].APIKey == "" {
			t.Fatalf("%s: signed in %v, pending %v, key %q, kept %+v", what, a.everyapi.signedIn, a.everyapi.switchPending, pipelineTranslator(a).APIKey, a.prefs.llmServices)
		}
	}

	// Leaving the page while it asks closes the question and gives back the modal flag; the page opens again without it.
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	apply(tt, a, func() { a.prefs.open = false })
	if a.everyapi.switchAsking || a.modalOpen() {
		t.Fatalf("the page closed while asking: asking %v, modal %v", a.everyapi.switchAsking, a.modalOpen())
	}
	page = settingsOpenAt(a, tt, settings.SectionAI)
	if page.Exists("id:settings-everyapi-switch-confirm") || !page.Exists("id:settings-everyapi-switch") {
		t.Fatalf("reopened after closing while asking: %q", page.Texts())
	}

	// A sign-in stopped with the sign-in row's 取消, or by offline mode coming on, keeps both keys and leaves the page on the key.
	saved := everyapiLogin
	everyapiLogin = func(ctx context.Context, _ everyapi.Config, _ everyapi.Browser) (everyapi.Tokens, error) {
		<-ctx.Done()
		return everyapi.Tokens{}, ctx.Err()
	}
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	page.Press("id:settings-everyapi-switch-ok")
	refresh(tt, a)
	if !a.everyapi.signingIn || !a.everyapi.switchPending || !page.Exists("id:settings-everyapi-cancel") {
		t.Fatalf("signing in: signing in %v, pending %v, %q", a.everyapi.signingIn, a.everyapi.switchPending, page.Texts())
	}
	page.Press("id:settings-everyapi-cancel")
	refresh(tt, a)
	keptBoth("stopped with 取消")
	if a.everyapi.signingIn || a.everyapi.switchFailed || !page.Exists("id:settings-everyapi-switch") || page.Exists("id:settings-everyapi-signin") {
		t.Fatalf("after 取消: signing in %v, failed %v, %q", a.everyapi.signingIn, a.everyapi.switchFailed, page.Texts())
	}
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	page.Press("id:settings-everyapi-switch-ok")
	refresh(tt, a)
	apply(tt, a, func() { a.privacySetOffline(true) })
	waitUntil(t, tt, a, updates, func() bool { return !a.everyapi.signingIn })
	keptBoth("stopped by offline mode")
	if a.everyapi.switchFailed || page.Exists("id:settings-everyapi-switch") {
		t.Fatalf("offline: failed %v, %q", a.everyapi.switchFailed, page.Texts())
	}
	apply(tt, a, func() { a.privacySetOffline(false) })

	// A sign-in that fails keeps both keys, and the AI page stays on Kando's own sign-in, saying why, until it closes; it opens again on the key.
	everyapiLogin = func(context.Context, everyapi.Config, everyapi.Browser) (everyapi.Tokens, error) {
		return everyapi.Tokens{}, everyapi.ErrDenied
	}
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	page.Press("id:settings-everyapi-switch-ok")
	waitUntil(t, tt, a, updates, func() bool { return !a.everyapi.signingIn })
	everyapiLogin = saved
	keptBoth("a failed sign-in")
	refresh(tt, a)
	if !a.everyapi.switchFailed || !page.Exists("id:settings-everyapi-signin") || page.Exists("id:settings-everyapi-key") {
		t.Fatalf("after a failed sign-in: failed %v, %q", a.everyapi.switchFailed, page.Texts())
	}
	apply(tt, a, func() { a.prefs.open = false })
	page = settingsOpenAt(a, tt, settings.SectionAI)
	if a.everyapi.switchFailed || page.Exists("id:settings-everyapi-signin") || !page.Exists("id:settings-everyapi-switch") || !hasText(page, msgs.EveryAPIAccountLine("Mika", "$12.40")) {
		t.Fatalf("reopened after a failed sign-in: failed %v, %q", a.everyapi.switchFailed, page.Texts())
	}

	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	page.Press("id:settings-everyapi-switch-ok")
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.signedIn })
	tr := pipelineTranslator(a)
	if tr.APIKey != "" || tr.CredentialSource != media.CredentialLogin || *a.LLMKey() != "" || a.prefs.llmServices[everyapiPreset].APIKey != "" || a.prefs.llmServices[everyapiPreset].Model != media.EveryAPIModel {
		t.Fatalf("signed in: key %q, source %v, field %q, kept %+v", tr.APIKey, tr.CredentialSource, *a.LLMKey(), a.prefs.llmServices)
	}
	var s savedSettings
	a.saveLLM(&s)
	if s.LLMAPIKey != "" || s.LLMServices[everyapiPreset].APIKey != "" {
		t.Fatalf("settings.json keeps %q, %+v", s.LLMAPIKey, s.LLMServices)
	}
	if a.everyapiKeyMode() != settings.KeyModeLogin {
		t.Fatalf("mode after switching: %v", a.everyapiKeyMode())
	}
}

// 改为在看懂内登录 is not offered, and asks nothing, in offline mode, or while the environment names an EveryAPI key other than the one typed, which Kando cannot forget and which would come back in front of the sign-in; offline mode coming on while it asks has 继续 sign nothing in.
func TestEveryAPISwitchRefused(t *testing.T) {
	const key = "sk-pasted-0123456789abcdef"
	f := newFakeEveryAPI(t)
	a, tt, _ := keyModeApp(t, f, &memoryVault{items: map[string]string{}}, "", key)
	page := settingsOpenAt(a, tt, settings.SectionAI)
	refuses := func(t *testing.T, what string) {
		t.Helper()
		refresh(tt, a)
		if page.Exists("id:settings-everyapi-switch") {
			t.Fatalf("%s: offered, %q", what, page.Texts())
		}
		a.everyapiSwitchToSignIn()
		if a.everyapi.switchAsking || a.modalOpen() {
			t.Fatalf("%s: asked", what)
		}
	}

	apply(tt, a, func() { a.privacySetOffline(true) })
	refuses(t, "offline")
	apply(tt, a, func() { a.privacySetOffline(false) })

	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	apply(tt, a, func() { a.privacySetOffline(true) })
	page.Press("id:settings-everyapi-switch-ok")
	refresh(tt, a)
	if a.everyapi.signingIn || a.everyapi.switchAsking || a.modalOpen() || pipelineTranslator(a).APIKey != key {
		t.Fatalf("继续 offline: signing in %v, asking %v, modal %v, key %q", a.everyapi.signingIn, a.everyapi.switchAsking, a.modalOpen(), pipelineTranslator(a).APIKey)
	}
	apply(tt, a, func() { a.privacySetOffline(false) })

	for _, env := range []string{"EVERYAPI_API_KEY", "KANDO_LLM_API_KEY"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, "sk-environment-0123456789abcdef")
			if a.everyapiKeyMode() != settings.KeyModeKey {
				t.Fatalf("mode %v, want the typed key", a.everyapiKeyMode())
			}
			refuses(t, env)
		})
	}
	refresh(tt, a)
	if !page.Exists("id:settings-everyapi-switch") {
		t.Fatalf("without the environment's key: %q", page.Texts())
	}
}

// Signed in already with a key typed, which comes first: 改为在看懂内登录 says the key goes and the sign-in pays, and 继续 forgets the key without signing in again.
func TestEveryAPISwitchWhileSignedIn(t *testing.T) {
	const key = "sk-pasted-0123456789abcdef"
	msgs := testlocale.Messages()
	f := newFakeEveryAPI(t)
	tokens := f.signIn()
	vault := &memoryVault{items: map[string]string{everyapiAccountKey: tokens.Key, everyapiAccountRefresh: tokens.Refresh}}
	a, tt, updates := keyModeApp(t, f, vault, "", "")
	a.restoreEveryAPI(savedSettings{savedEveryAPI: savedEveryAPI{EveryAPISignedIn: true, EveryAPIName: "Mika"}})
	a.everyapiLoad()
	waitUntil(t, tt, a, updates, func() bool { return a.everyapi.loaded && a.everyapi.cred != nil })
	f.mu.Lock()
	f.keys[key] = true
	f.mu.Unlock()
	*a.LLMKey() = key
	a.ApplyLLM()
	page := settingsOpenAt(a, tt, settings.SectionAI)
	page.Press("id:settings-everyapi-switch")
	refresh(tt, a)
	if !hasText(page, msgs.EveryAPISwitchSignedInMessage()) {
		t.Fatalf("asking: %q", page.Texts())
	}
	page.Press("id:settings-everyapi-switch-ok")
	refresh(tt, a)
	if a.everyapi.signingIn || pipelineTranslator(a).APIKey != "" || pipelineTranslator(a).CredentialSource != media.CredentialLogin || page.Exists("id:settings-everyapi-switch") {
		t.Fatalf("switched: signing in %v, translator %+v, %q", a.everyapi.signingIn, pipelineTranslator(a), page.Texts())
	}
}
