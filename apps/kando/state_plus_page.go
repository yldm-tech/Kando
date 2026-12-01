package main

import (
	"errors"
	"net/url"
	"time"

	"kando/apps/kando/kandocloud"
	"kando/apps/kando/live"
	"kando/apps/kando/locales"
	"kando/apps/kando/settings"
	"kando/packages/media"

	"github.com/nsgo-dev/nsgo/core"
)

// Settings › 会员 (settings/plus.go): the Kando account (state_kandoaccount.go), which the page signs in and out, and Kando Plus as Kando Cloud last said (state_plus.go). Subscribing, buying lifetime and paying happen in a sheet over the page (state_plus_checkout.go), or on the account site in the browser where the platform has no web view; managing happens on the account site, which comes back with kando://plus (plusOpenLinks); until then, and for at most plusPollFor, the page asks again every plusPollEvery while it shows. Offline mode asks nothing and shows nothing Kando Cloud said.

// plusPollEvery and plusPollFor are how often, and for how long, Settings › 会员 asks again after 订阅, 买断, 付款 or 管理 sent the user to the account site.
const (
	plusPollEvery = time.Minute
	plusPollFor   = 10 * time.Minute
)

// plusKeys: 会员… in the app menu opens Settings › 会员. It has no key, so the menu bar is the only place it shows.
func (a *app) plusKeys(cx *core.Scope) []shortcut {
	return []shortcut{{Group: groupApp, Label: locales.PlusMenu(cx), Run: func() { a.OpenSettings(settings.SectionPlus) }}}
}

// plusFollowPage asks for Kando Plus as Settings › 会员 opens, once each time it does, off the engine's goroutine. Leaving the page stops the asks that follow 订阅, 付款 or 管理, and closes the checkout sheet. It reports whether that changed what the page reads.
func (a *app) plusFollowPage() bool {
	p := &a.plus
	open := a.prefs.open && a.SettingsSection() == settings.SectionPlus
	if open == p.shown {
		return false
	}
	p.shown = open
	if !open {
		a.plusStopPoll()
		a.plusCheckoutDrop()
		return false
	}
	checking := p.checking
	a.plusCheck()
	return p.checking != checking
}

// plusOpenLinks takes kando://plus, the link the account site opens once Kando Plus was subscribed to, paid or managed (kandocloud.ReturnLink): Kando comes to the front on Settings › 会员, and Kando Plus is asked about again, here while the page already shows, else by the page opening (plusFollowPage), so one ask is sent. Any other link is left alone.
func (a *app) plusOpenLinks(links []string) {
	for _, link := range links {
		if !kandocloud.ReturnLink(link) {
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

// plusShown is the last answer about Kando Plus while it is for the account held now, stale or not, and whether there is one. UI thread only.
func (a *app) plusShown() (kandocloud.Plus, bool) {
	p := &a.plus
	if !p.known || p.with == nil || p.with != a.kando.cred {
		return kandocloud.Plus{}, false
	}
	return p.plus, true
}

// plusAccount is what Settings › 会员 shows (settings.PlusAccount): the Kando account, and in offline mode nothing Kando Cloud said. UI thread only.
func (a *app) plusAccount() settings.PlusAccount {
	p := &a.plus
	x := settings.PlusAccount{Account: a.kandoAccountState(), Now: p.now()}
	if a.privacy.offline {
		return x
	}
	x.Checking, x.Failed, x.CheckedAt = p.checking, p.err != nil, p.answeredAt
	x.Plus, x.Known = a.plusShown()
	x.Buying, x.BuyProblem = a.plus.buying, a.plusBuyProblem()
	return x
}

// plusSubscribe buys the monthly plan while it is offered: to an account without Kando Plus, or to a lifetime member for its AI allowance (plusBuy).
func (a *app) plusSubscribe() {
	if plus, ok := a.plusShown(); ok && !plus.MonthlyActive && plus.Offer != nil {
		a.plusBuy(kandocloud.PlanMonthly)
	}
}

// plusBuyLifetime buys Kando Plus lifetime while it is offered (plusBuy).
func (a *app) plusBuyLifetime() {
	if plus, ok := a.plusShown(); ok && !plus.Lifetime && plus.LifetimeOffer != nil {
		a.plusBuy(kandocloud.PlanLifetime)
	}
}

// plusManage opens the account site's page where Kando Plus is managed: the one Kando Cloud named, else the site's own.
func (a *app) plusManage() {
	plus, ok := a.plusShown()
	if !ok || !plus.Active || plus.ManageURL == "" {
		return
	}
	link := plus.ManageURL
	if !plusLinkOK(link) {
		link = a.kando.cfg.ManageSite()
	}
	a.plusOpen(link)
}

// plusPay opens the page where the period that is due is paid, as Kando Cloud named it: in the checkout sheet (state_plus_checkout.go), or in the browser where the platform has no web view.
func (a *app) plusPay() {
	plus, ok := a.plusShown()
	switch {
	case !ok || !plusLinkOK(plus.PayURL) || a.plus.checkout != "":
	case a.plusInApp():
		a.plusCheckoutOpen(plus.PayURL)
	default:
		a.plusOpen(plus.PayURL)
	}
}

// plusLinkOK reports whether link is one the page opens: https, or http on this computer for a server under test.
func plusLinkOK(link string) bool {
	u, err := url.Parse(link)
	return err == nil && u.Host != "" && (u.Scheme == "https" || (u.Scheme == "http" && media.LocalEndpoint(link)))
}

// plusOpen opens link in the browser, saying where it is when no app opened it (plusOpenExternal), and has Kando ask again while the page shows (plusAwait).
func (a *app) plusOpen(link string) {
	if !plusLinkOK(link) || a.cx == nil {
		return
	}
	a.plusOpenExternal(link)
	a.plusAwait()
}

// plusRetry asks for Kando Plus again now, unless Kando Cloud asked to wait (plusBackoff).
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

// plusMark is what of Kando Plus subscribing, buying lifetime, paying or managing it changes, which ends the asks plusAwait made once an answer differs.
type plusMark struct {
	active, lifetime, monthly    bool
	renewsAt, expiresAt          time.Time
	manageURL, payURL, subStatus string
}

func plusMarkOf(plus kandocloud.Plus) plusMark {
	return plusMark{plus.Active, plus.Lifetime, plus.MonthlyActive, plus.RenewsAt, plus.ExpiresAt, plus.ManageURL, plus.PayURL, plus.SubscriptionStatus}
}

// plusPoll is one of the asks plusAwait has made: it asks, and has the next one made, while the page shows, plusPollFor has not passed, the answer is still the one shown when they began and Kando Cloud did not answer an ask since then that Kando asks too often; any of those ends them.
func (a *app) plusPoll() {
	p := &a.plus
	p.pollStop = nil
	now := p.now()
	limited := errors.Is(p.err, kandocloud.ErrRateLimited) && !p.checkedAt.Before(p.awaitFrom)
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
