package main

import (
	"errors"
	"net/url"
	"time"

	"kando/apps/kando/desktop"
	"kando/apps/kando/everyapi"
	"kando/apps/kando/live"
	"kando/apps/kando/locales"
	"kando/apps/kando/settings"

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

// plusFollowPage asks for Kando Plus, with whatever credential is held, and for the balance of Kando's own sign-in and of the key or the everyapi program's sign-in that pays for the AI service, as Settings › 会员 opens, once each time it does; the asks run off the engine's goroutine. Leaving the page stops the asks that follow 开通 or 管理, closes the question 改为在看懂内登录 asks and forgets that the sign-in it started failed. It reports whether that changed what the page reads.
func (a *app) plusFollowPage() bool {
	p := &a.plus
	open := a.prefs.open && a.SettingsSection() == settings.SectionPlus
	if open == p.shown {
		return false
	}
	p.shown = open
	if !open {
		a.plusStopPoll()
		// The question and a failed sign-in it started are about this visit: the page opens next time on what pays for the AI service then.
		asked, failed := a.everyapi.switchAsking, a.everyapi.switchFailed
		a.everyapiCloseSwitch()
		a.everyapi.switchFailed = false
		return asked || failed
	}
	checking, loading, keyLoading := p.checking, a.everyapi.summaryLoading, a.everyapi.keySum.loading
	a.plusCheck()
	a.everyapiRefresh()
	a.everyapiRefreshKey()
	return p.checking != checking || a.everyapi.summaryLoading != loading || a.everyapi.keySum.loading != keyLoading
}

// plusOpenLinks takes kando://plus, the link EveryAPI's dashboard opens once Kando Plus was bought or managed (everyapi.ReturnLink): Kando comes to the front on Settings › 会员, and Kando Plus is asked about again, here while the page already shows, else by the page opening (plusFollowPage), so one ask is sent. Any other link is left alone.
func (a *app) plusOpenLinks(links []string) {
	for _, link := range links {
		if !everyapi.ReturnLink(link) {
			continue
		}
		shown := a.plus.shown
		a.OpenSettings(settings.SectionPlus)
		if shown {
			a.plusCheck()
		}
		a.remoteRaise()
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

// plusAccount is what Settings › 会员 shows (settings.PlusAccount): offline mode, which shows nothing EveryAPI said; Kando's own sign-in, held, being signed in to, or the one 改为在看懂内登录 started having failed, until the next sign-in or the page closes, which Kando Plus is asked with whatever the AI service is once it is held; or, without it, the AI service's EveryAPI key, from the AI page or the environment, or the everyapi program's sign-in (everyapiKeyMode). The AI service pays with a key before Kando's own sign-in (media.Tools.UseEveryAPICLI), so a key held beside the sign-in, or beside the sign-in 改为在看懂内登录 started, is ServiceKey, which uses no allowance, and which Kando Plus is asked with until the sign-in is held. Key is that key's account, with its balance. UI thread only.
func (a *app) plusAccount() settings.PlusAccount {
	p, e := &a.plus, &a.everyapi
	x := settings.PlusAccount{EveryAPI: a.everyapiSignInState(), OtherService: !a.everyapiProvider(), EnvKey: everyapiEnvKeySet(), Now: p.now()}
	if a.privacy.offline {
		x.Mode = settings.PlusOffline
		return x
	}
	mode := a.everyapiKeyMode()
	keyed := plusModeOf(mode)
	if keyed != settings.PlusSignIn {
		x.Key = a.everyapiKeyAccount(mode)
	}
	switch {
	case e.cred != nil || e.signedIn || e.signingIn || e.switchFailed:
		held := e.cred != nil && e.loaded && !e.missing
		x.Mode, x.Asks, x.ServiceKey = settings.PlusSignIn, held || (e.cred == nil && keyed != settings.PlusSignIn), keyed
	case keyed != settings.PlusSignIn:
		x.Mode, x.Asks = keyed, true
	default:
		x.Mode = settings.PlusSignIn
	}
	x.Checking, x.Failed, x.CheckedAt = p.checking, p.err != nil, p.answeredAt
	x.Plus, x.Known = a.plusShown()
	return x
}

// plusModeOf is the 会员 page's name for what pays for the AI service: PlusSignIn for Kando's own sign-in.
func plusModeOf(mode settings.KeyMode) settings.PlusMode {
	switch mode {
	case settings.KeyModeKey:
		return settings.PlusKey
	case settings.KeyModeCLI:
		return settings.PlusCLI
	case settings.KeyModeEnv:
		return settings.PlusEnv
	}
	return settings.PlusSignIn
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

// plusAwait has Settings › 会员 ask again every plusPollEvery, for plusPollFor, while it shows, until the answer changes from the one shown now.
func (a *app) plusAwait() {
	p := &a.plus
	a.plusStopPoll()
	p.awaitFrom, p.awaitUntil = p.now(), p.now().Add(plusPollFor)
	plus, _ := a.plusShown()
	p.awaitMark = plusMarkOf(plus)
	p.pollStop = a.cx.AfterFunc(plusPollEvery, live.Do(a, a.plusPoll))
}

// plusMark is what of Kando Plus buying or managing it changes, which ends the asks plusAwait made once an answer differs.
type plusMark struct {
	active              bool
	renewsAt, expiresAt time.Time
	manageURL           string
}

func plusMarkOf(plus everyapi.Plus) plusMark {
	return plusMark{plus.Active, plus.RenewsAt, plus.ExpiresAt, plus.ManageURL}
}

// plusPoll is one of the asks plusAwait has made: it asks, and has the next one made, while the page shows, plusPollFor has not passed, the answer is still the one shown when they began and EveryAPI did not answer an ask since then that Kando asks too often; any of those ends them.
func (a *app) plusPoll() {
	p := &a.plus
	p.pollStop = nil
	now := p.now()
	limited := errors.Is(p.err, everyapi.ErrRateLimited) && !p.checkedAt.Before(p.awaitFrom)
	changed := a.plusFresh() && plusMarkOf(p.plus) != p.awaitMark
	if !p.shown || !now.Before(p.awaitUntil) || now.Before(p.retryAt) || limited || changed || a.cx == nil {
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
