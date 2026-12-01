package main

import (
	"context"
	"errors"
	"log"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/relayhost"
	"kando/packages/media"
)

// Kando Plus as the app knows it, shared by everything that follows it: the hosted relay of 手机同步 (state_phonesync_relay_host.go) and Settings › 会员, with the line about it on the AI 服务 page (state_plus_page.go). EveryAPI is the only record of it: the app keeps the last answer of GET /api/kando/plus in memory, to show and to enable what needs Plus, never on disk, and EveryAPI enforces everything itself. Offline mode asks nothing.
//
// It asks with the key plusKey picks: Kando's own EveryAPI sign-in while Kando holds one, whatever the AI service is, and otherwise the AI service's key while that is EveryAPI, the key entered or the everyapi program's sign-in. Kando's own sign-in is asked with at EveryAPI's API as the sign-in is configured (everyapiUI.cfg, settings.json's everyAPIBaseURL), which issued it; the AI service's key only at EveryAPI's own servers (plusServiceAPI), whose endpoint the AI service uses, so a key typed for translation never goes to another host settings.json names. An answer counts only while that credential is still the one held (plusCred), so signing out, or another key, leaves Plus unknown at once, without asking.
//
// When: with Kando's own sign-in, once the window is ready (or once the sign-in is read from the secure store, which applies the AI service) and each time the AI service's settings were applied (llmChanged: a sign-in, a sign-out, another key). Any credential, the entered key or the everyapi program's too, is asked with when an area asks (plusCheck), as the 手机同步 page opening with the relay on or Settings › 会员 opening; the automatic asks leave those alone, so a launch neither runs the everyapi program nor sends a key typed for translation anywhere it was not sent before.

// plusCheckFor bounds one ask of Kando Plus.
const plusCheckFor = 30 * time.Second

// plusServiceAPI is EveryAPI's API the AI service's EveryAPI key is asked with: the AI service is EveryAPI only at EveryAPI's own servers (media.EveryAPIBaseURL), which issued that key, so it goes there whatever API Kando's own sign-in is configured for. Tests point it at a fake EveryAPI.
var plusServiceAPI = everyapi.DefaultAPIBase

// plusBackoff is how long the app asks nothing more after EveryAPI answered that it asked too often (everyapi.ErrRateLimited).
const plusBackoff = time.Minute

// plusState is Kando Plus as EveryAPI last said.
type plusState struct {
	// plus is the last answer, known once one came, for the credential with. err is why the last ask failed, nil when it did not; a failure that is not about the credential keeps the last answer, stale, which plusUsable does not count.
	plus  everyapi.Plus
	known bool
	err   error
	with  plusCred
	// checking is an ask under way, asking with its credential, again another asked for meanwhile, which runs once it lands, as the credential may have changed since. checkedAt is when the last one landed; gen counts them, so an area that follows each answer (phoneHostFollow) sees a new one.
	checking  bool
	asking    plusCred
	again     bool
	checkedAt time.Time
	gen       int
	// retryAt is when the app may ask again after EveryAPI answered 429.
	retryAt time.Time
	now     func() time.Time
	// answeredAt is when the last answer that did not fail landed, which the 会员 page shows once a later ask failed.
	answeredAt time.Time
	// shown is Settings › 会员 showing at the last afterChange, so it asks as the page opens. awaitUntil is how long, after 开通 or 管理 sent the user to EveryAPI's dashboard, the page asks again every plusPollEvery while it shows, in case the dashboard's way back (kando://plus) does not reach Kando; awaitFrom is when those asks began, awaitMark the answer shown then, which they stop once it changes, and pollStop stops the next of them.
	shown      bool
	awaitFrom  time.Time
	awaitUntil time.Time
	awaitMark  plusMark
	pollStop   func() bool
}

func newPlusState() plusState { return plusState{now: time.Now} }

// plusHooks: Kando's own sign-in is asked about once the window is ready, unless it is still being read from the secure store, whose reading applies the AI service once done; and again each time the AI service's settings were applied. Settings › 会员 asks with any credential as it opens (plusFollowPage), and so does the link EveryAPI's dashboard comes back to Kando with once Kando Plus was bought or managed (plusOpenLinks).
func (a *app) plusHooks() areaHooks {
	return areaHooks{
		ready:       a.plusAuto,
		llmChanged:  a.plusAuto,
		afterChange: a.plusFollowPage,
		openLinks:   a.plusOpenLinks,
	}
}

// plusAuto asks while Kando holds its own sign-in, read from where it is kept.
func (a *app) plusAuto() {
	if a.everyapi.cred != nil && a.everyapi.loaded {
		a.plusCheck()
	}
}

// plusUsable reports whether the last answer, for the credential held now and not stale, is that the account has Kando Plus. Whatever Plus enables follows it, so an ask that failed, or none yet, leaves it disabled.
func (a *app) plusUsable() bool { return a.plusFresh() && a.plus.plus.Active }

// plusFresh reports whether the last answer is for the credential held now and the last ask did not fail. UI thread only.
func (a *app) plusFresh() bool {
	return a.plus.known && a.plus.err == nil && a.plus.with == a.plusCred()
}

// plusCred is the credential plusKey asks with: EveryAPI's API, and Kando's own sign-in while Kando holds one (login), else the AI service's endpoint, its key, whether a sign-in stands in for the key and which one, the everyapi program's or Kando's own (media.CredentialSource). It is compared in memory, so an answer, or the hosted relay running (phoneHost.cred), follows the credential it was got with; nothing is derived from the key, and it is never saved or logged.
type plusCred struct {
	api       string
	login     *everyapiCred
	base, key string
	signIn    bool
	source    media.CredentialSource
}

// plusCred is the credential held now. UI thread only, as it reads the pipeline.
func (a *app) plusCred() plusCred {
	c := plusCred{api: a.everyapi.cfg.APIBase}
	if c.login = a.everyapi.cred; c.login != nil {
		return c
	}
	c.api = plusServiceAPI
	tools, _ := a.pipeline.(media.Tools)
	t := tools.Translator
	c.base, c.key, c.signIn, c.source = t.BaseURL, t.APIKey, t.Credential != nil, t.CredentialSource
	return c
}

// plusKey is the EveryAPI API and key Kando Plus and the hosted relay ask with, the key asked anew (renew) once after EveryAPI refused it: Kando's own sign-in while Kando holds one, whatever the AI service, at the API it is configured for; else, while the AI service is EveryAPI, its key when one is entered, or the everyapi program's sign-in, at plusServiceAPI; else none (relayhost.ErrNoKey). UI thread only, as it reads the pipeline; what it returns is safe on any goroutine.
func (a *app) plusKey() (api string, key func(ctx context.Context, renew bool) (string, error)) {
	if cred := a.everyapi.cred; cred != nil {
		return a.everyapi.cfg.APIBase, func(ctx context.Context, renew bool) (string, error) {
			endpoint, err := cred.login(ctx, nil)
			if err == nil && renew {
				endpoint, err = cred.login(ctx, &endpoint)
			}
			if err != nil {
				return "", errors.Join(relayhost.ErrNoKey, err)
			}
			return endpoint.APIKey, nil
		}
	}
	tools, ok := a.pipeline.(media.Tools)
	none := func(context.Context, bool) (string, error) { return "", relayhost.ErrNoKey }
	if !ok || tools.Translator.BaseURL != media.EveryAPIBaseURL {
		return plusServiceAPI, none
	}
	if key := tools.Translator.APIKey; key != "" {
		return plusServiceAPI, func(context.Context, bool) (string, error) { return key, nil }
	}
	if credential := tools.Translator.Credential; credential != nil {
		return plusServiceAPI, func(ctx context.Context, renew bool) (string, error) {
			endpoint, err := credential(ctx, renew)
			if err != nil {
				return "", errors.Join(relayhost.ErrNoKey, err)
			}
			return endpoint.APIKey, nil
		}
	}
	return plusServiceAPI, none
}

// plusCheck asks EveryAPI for the account's Kando Plus off the engine's goroutine; the answer lands through update (plusLanded). Offline mode sends nothing, an ask under way has this one run once it lands, and none is sent until plusBackoff passed after a 429.
func (a *app) plusCheck() {
	p := &a.plus
	if a.privacy.offline {
		return
	}
	if p.checking {
		p.again = true
		return
	}
	if p.now().Before(p.retryAt) {
		return
	}
	p.checking, p.asking = true, a.plusCred()
	cfg, update, net := a.everyapi.cfg, a.update, a.privacyContext()
	api, key := a.plusKey()
	cfg.APIBase = api
	go func() {
		ctx, cancel := context.WithTimeout(net, plusCheckFor)
		defer cancel()
		plus, err := everyapi.FetchPlusWith(ctx, cfg, key)
		if errors.Is(err, everyapi.ErrNoKey) {
			err = relayhost.ErrNoKey
		}
		update(func() { a.plusLanded(plus, err) })
	}()
}

// plusLanded keeps what an ask found, unless another was asked for meanwhile, which may hold another credential: that one runs now and its answer is kept instead. No key, or one EveryAPI refuses, is no account to speak of: the last answer goes. Any other failure keeps it, stale. A 429 holds the next ask back for plusBackoff, the one asked for meanwhile too, which then waits for the next occasion to ask; this one's answer is kept, failed, until then.
func (a *app) plusLanded(plus everyapi.Plus, err error) {
	p := &a.plus
	p.checking = false
	if errors.Is(err, everyapi.ErrRateLimited) {
		p.retryAt = p.now().Add(plusBackoff)
	}
	if p.again {
		p.again = false
		a.plusCheck()
		if p.checking {
			return
		}
	}
	p.checkedAt = p.now()
	p.gen++
	switch {
	case err == nil:
		p.plus, p.known, p.err, p.with = plus, true, nil, p.asking
		p.answeredAt = p.checkedAt
	case errors.Is(err, relayhost.ErrNoKey), errors.Is(err, everyapi.ErrSignedOut):
		p.plus, p.known, p.err, p.with = everyapi.Plus{}, false, err, p.asking
	default:
		if !errors.Is(err, context.Canceled) {
			log.Printf("everyapi: asking for Kando Plus failed: %v", err)
		}
		p.err = err
	}
}
