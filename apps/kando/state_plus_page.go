package main

import (
	"errors"
	"net/url"
	"os"
	"time"

	"kando/apps/kando/desktop"
	"kando/apps/kando/everyapi"
	"kando/apps/kando/live"
	"kando/apps/kando/locales"
	"kando/apps/kando/settings"
	"kando/packages/media"

	"github.com/nsgo-dev/nsgo/core"
)

// Settings › 会员 (settings/plus.go): the EveryAPI account Kando Plus is asked with, and Kando Plus as EveryAPI last said (state_plus.go). It shows the account however Kando holds it: its own sign-in, which the page signs in and out as the AI page does, or the AI service's EveryAPI key or the everyapi program's sign-in. Buying and managing Kando Plus happen on EveryAPI's dashboard, in the browser, which comes back with kando://plus (plusOpenLinks); until then, and for at most plusPollFor, the page asks again every plusPollEvery while it shows. Offline mode asks nothing and shows nothing EveryAPI said.

// plusPollEvery and plusPollFor are how often, and for how long, Settings › 会员 asks again after 开通 or 管理 sent the user to EveryAPI's dashboard.
const (
	plusPollEvery = time.Minute
	plusPollFor   = 10 * time.Minute
)

// plusKeys: 会员… in the app menu opens Settings › 会员. It has no key, so the menu bar is the only place it shows.
func (a *app) plusKeys(cx *core.Scope) []shortcut {
	return []shortcut{{Group: groupApp, Label: locales.PlusMenu(cx), Run: func() { a.OpenSettings(settings.SectionPlus) }}}
}

// plusFollowPage asks for Kando Plus, with whatever credential is held, and for the balance of Kando's own sign-in, as Settings › 会员 opens, once each time it does; the asks run off the engine's goroutine. Leaving the page stops the asks that follow 开通 or 管理. It reports whether that changed what the page reads.
func (a *app) plusFollowPage() bool {
	p := &a.plus
	open := a.prefs.open && a.SettingsSection() == settings.SectionPlus
	if open == p.shown {
		return false
	}
	p.shown = open
	if !open {
		a.plusStopPoll()
		return false
	}
	checking, loading := p.checking, a.everyapi.summaryLoading
	a.plusCheck()
	a.everyapiRefresh()
	return p.checking != checking || a.everyapi.summaryLoading != loading
}

// plusOpenLinks takes kando://plus, the link EveryAPI's dashboard opens once Kando Plus was bought or managed (everyapi.ReturnLink): Settings › 会员 opens, and Kando Plus is asked about again. Any other link is left alone.
func (a *app) plusOpenLinks(links []string) {
	for _, link := range links {
		if !everyapi.ReturnLink(link) {
			continue
		}
		a.OpenSettings(settings.SectionPlus)
		a.plusCheck()
		return
	}
}

// plusShown is the last answer about Kando Plus while it is for the credential held now, stale or not, and whether there is one. UI thread only.
func (a *app) plusShown() (everyapi.Plus, bool) {
	p := &a.plus
	if !p.known || p.with != a.plusCred() {
		return everyapi.Plus{}, false
	}
	return p.plus, true
}

// plusEnvKey reports whether key, the AI service's EveryAPI key, came from the environment rather than from the AI page: KANDO_LLM_API_KEY or EVERYAPI_API_KEY, which the settings never change.
func plusEnvKey(key string) bool {
	return key != "" && (key == os.Getenv("KANDO_LLM_API_KEY") || key == os.Getenv("EVERYAPI_API_KEY"))
}

// plusAccount is what Settings › 会员 shows (settings.PlusAccount): offline mode, which shows nothing EveryAPI said; Kando's own sign-in, held or not, which Kando Plus is asked with whatever the AI service is; or, without it, the AI service's EveryAPI key, from the AI page or the environment, or the everyapi program's sign-in. UI thread only.
func (a *app) plusAccount() settings.PlusAccount {
	p, e := &a.plus, &a.everyapi
	x := settings.PlusAccount{EveryAPI: a.everyapiSignInState(), OtherService: !a.everyapiProvider(), Now: p.now()}
	if a.privacy.offline {
		x.Mode = settings.PlusOffline
		return x
	}
	tools, _ := a.pipeline.(media.Tools)
	t := tools.Translator
	switch {
	case e.cred != nil || e.signedIn:
		x.Mode, x.Asks = settings.PlusSignIn, e.cred != nil && e.loaded && !e.missing
	case t.BaseURL == media.EveryAPIBaseURL && t.APIKey != "":
		x.Mode, x.Asks = settings.PlusKey, true
		if plusEnvKey(t.APIKey) {
			x.Mode = settings.PlusEnv
		}
	case t.BaseURL == media.EveryAPIBaseURL && t.CredentialSource == media.CredentialCLI:
		x.Mode, x.Asks = settings.PlusCLI, true
	default:
		x.Mode = settings.PlusSignIn
	}
	x.Checking, x.Failed, x.CheckedAt = p.checking, p.err != nil, p.answeredAt
	x.Plus, x.Known = a.plusShown()
	return x
}

// plusPurchase opens the page of EveryAPI's dashboard where the plan offered is bought, and plusManage the one where Kando Plus is managed; Kando then asks again while the page shows (plusAwait).
func (a *app) plusPurchase() {
	if plus, ok := a.plusShown(); ok && !plus.Active && plus.Offer != nil {
		a.plusOpen(plus.Offer.PurchaseURL, true)
	}
}

func (a *app) plusManage() {
	if plus, ok := a.plusShown(); ok && plus.Active {
		a.plusOpen(plus.ManageURL, true)
	}
}

// plusOpenLink opens one of the offer's pages of the law in the browser.
func (a *app) plusOpenLink(which settings.PlusLink) {
	plus, ok := a.plusShown()
	if !ok || plus.Offer == nil {
		return
	}
	o := plus.Offer
	switch which {
	case settings.PlusTerms:
		a.plusOpen(o.TermsURL, false)
	case settings.PlusTokushoho:
		a.plusOpen(o.TokushohoURL, false)
	case settings.PlusRefund:
		a.plusOpen(o.RefundURL, false)
	}
}

// plusOpen opens link, an http or https address EveryAPI gave, in the browser, saying where it is when no app opened it; await has Kando ask again while the page shows, as after buying or managing Kando Plus.
func (a *app) plusOpen(link string, await bool) {
	u, err := url.Parse(link)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || a.cx == nil {
		return
	}
	desktop.OpenURL(a.cx, link, live.On(a, func(opened bool) {
		if !opened {
			a.warn(a.messages().PlusOpenFailed(link), "")
		}
	}))
	if await {
		a.plusAwait()
	}
}

// plusRetry asks for Kando Plus again now, unless EveryAPI asked to wait (plusBackoff).
func (a *app) plusRetry() { a.plusCheck() }

// plusAwait has Settings › 会员 ask again every plusPollEvery, for plusPollFor, while it shows.
func (a *app) plusAwait() {
	p := &a.plus
	a.plusStopPoll()
	p.awaitUntil = p.now().Add(plusPollFor)
	p.pollStop = a.cx.AfterFunc(plusPollEvery, live.Do(a, a.plusPoll))
}

// plusPoll is one of the asks plusAwait has made: it asks, and has the next one made, while the page shows, plusPollFor has not passed and EveryAPI did not answer the last ask that Kando asks too often, which ends them.
func (a *app) plusPoll() {
	p := &a.plus
	p.pollStop = nil
	now := p.now()
	if !p.shown || !now.Before(p.awaitUntil) || now.Before(p.retryAt) || errors.Is(p.err, everyapi.ErrRateLimited) || a.cx == nil {
		p.awaitUntil = time.Time{}
		return
	}
	a.plusCheck()
	p.pollStop = a.cx.AfterFunc(plusPollEvery, live.Do(a, a.plusPoll))
}

// plusStopPoll stops the asks plusAwait made.
func (a *app) plusStopPoll() {
	p := &a.plus
	if p.pollStop != nil {
		p.pollStop()
		p.pollStop = nil
	}
	p.awaitUntil = time.Time{}
}
