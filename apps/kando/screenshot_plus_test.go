package main

import (
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/kandocloud"
	"kando/apps/kando/settings"
	"kando/packages/media"
)

// TestScreenshotsPlus renders Settings › 会员 (screenshot_settings_test.go's shootSettings): signed out of the Kando account; signing in, while the browser is out; signed in without Kando Plus, with the monthly plan and lifetime Kando Cloud offers, while 买断's checkout is asked for, after that ask failed, with the checkout sheet over the page, whose page, at an address that resolves nowhere, does not load, so in a real window the sheet says so, and with nothing on sale yet; with Kando Plus renewing, part of its AI allowance used; with the allowance used up; with the next period to pay; in the grace after it ended; with Kando Plus lifetime, offered the monthly plan for the AI allowance, and with the monthly plan too; and offline. Then the AI 服务 page paid with an API Key, which now offers 改为在看懂内登录 itself, and the question it asks first. Nothing asks Kando Cloud: the account and the answers are made up, and the page counts as open already, so opening it asks nothing.
func TestScreenshotsPlus(t *testing.T) {
	f := newScreenshotFixture(t)
	shown, models, turbo := settingsShotFolders(t, f)
	shootSettings(t, f, settings.SectionPlus, "settings-plus-signed-out", shown, models, turbo, shotPlusSignedOut)
	shootSettings(t, f, settings.SectionPlus, "settings-plus-signing-in", shown, models, turbo, func(a *app) { shotPlusSignedOut(a); a.kando.signingIn = true })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-free", shown, models, turbo, func(a *app) {
		shotPlus(a, kandocloud.Plus{Offer: shotPlusOffer(), LifetimeOffer: shotPlusLifetimeOffer()})
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-buying", shown, models, turbo, func(a *app) {
		shotPlus(a, kandocloud.Plus{Offer: shotPlusOffer(), LifetimeOffer: shotPlusLifetimeOffer()})
		a.plus.buying = kandocloud.PlanLifetime
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-buy-failed", shown, models, turbo, func(a *app) {
		shotPlus(a, kandocloud.Plus{Offer: shotPlusOffer(), LifetimeOffer: shotPlusLifetimeOffer()})
		a.plus.buyErr = kandocloud.ErrUnavailable
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-checkout", shown, models, turbo, func(a *app) {
		shotPlus(a, kandocloud.Plus{Offer: shotPlusOffer(), LifetimeOffer: shotPlusLifetimeOffer()})
		a.plus.checkout = "https://pay.invalid/c/1"
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-not-on-sale", shown, models, turbo, func(a *app) { shotPlus(a, kandocloud.Plus{}) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-active", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(1.20)) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-exhausted", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(5.20)) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-pay-due", shown, models, turbo, func(a *app) {
		plus := shotPlusActive(1.20)
		plus.RenewsAt, plus.PayURL = time.Time{}, "https://pay.example.com/i/1"
		shotPlus(a, plus)
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-grace", shown, models, turbo, func(a *app) {
		shotPlus(a, kandocloud.Plus{PlanName: "Kando Plus", ExpiresAt: shotPlusNow.Add(-2 * 24 * time.Hour), GraceUntil: shotPlusNow.Add(5 * 24 * time.Hour), DeleteAt: shotPlusNow.Add(35 * 24 * time.Hour),
			Hosted: kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}, Offer: shotPlusOffer()})
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-lifetime", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusLifetime()) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-lifetime-monthly", shown, models, turbo, func(a *app) {
		plus, monthly := shotPlusLifetime(), shotPlusActive(1.20)
		plus.Offer, plus.MonthlyActive, plus.MonthlyExpiresAt, plus.RenewsAt = nil, true, monthly.RenewsAt, monthly.RenewsAt
		plus.Allowance, plus.ManageURL, plus.SubscriptionStatus = monthly.Allowance, monthly.ManageURL, monthly.SubscriptionStatus
		shotPlus(a, plus)
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-offline", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(1.20)); a.privacy.offline = true })
	shootSettings(t, f, settings.SectionAI, "settings-ai-key", shown, models, turbo, shotAIKey)
	shootSettings(t, f, settings.SectionAI, "settings-ai-switch", shown, models, turbo, func(a *app) { shotAIKey(a); a.everyapiSwitchToSignIn() })
}

// shotAIKey is EveryAPI, the AI service, paid with a made-up API Key, without Kando's own EveryAPI sign-in and no everyapi program, with the key's balance as EveryAPI last said; the AI page, which offers 改为在看懂内登录 there, counts as open already, so nothing asks.
func shotAIKey(a *app) {
	tools, ok := a.pipeline.(media.Tools)
	if !ok {
		return
	}
	tools.EveryAPI = ""
	tools.Translator.APIKey = "sk-example-0123456789abcdef"
	a.syncLLM(tools.UseEveryAPICLI())
	a.everyapi.keySum = everyapiKeySummary{sum: everyapi.Summary{Name: "Mika", Balance: 8.20, Currency: "USD"}, have: true, with: a.everyapiKeyCredNow()}
	a.everyapi.pageOpen = true
}

// shotPlusNow is the day the scenes of 会员 read their dates against.
var shotPlusNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)

// shotPlusSignedOut is Kando without a Kando account, the page open already.
func shotPlusSignedOut(a *app) {
	a.plus.now = func() time.Time { return shotPlusNow }
	a.plus.shown, a.kando.shown = true, true
}

// shotPlus shows Kando signed in to a made-up Kando account, with plus as Kando Cloud's last answer about its Kando Plus.
func shotPlus(a *app, plus kandocloud.Plus) {
	shotPlusSignedOut(a)
	cred := newKandoCred()
	cred.ready(nil, errKandoMissing)
	k := &a.kando
	k.cred, k.signedIn, k.loaded, k.name, k.email = cred, true, true, "Mika", "mika@example.com"
	p := &a.plus
	p.plus, p.known, p.err, p.with, p.followed = plus, true, nil, cred, cred
	p.checkedAt, p.answeredAt = shotPlusNow, shotPlusNow
}

// shotPlusActive is Kando Plus renewing in 20 days, with $5 of AI allowance this period of which usedUSD is spent, and 1.2 GB of its 10 GB of Kando Hosted used.
func shotPlusActive(usedUSD float64) kandocloud.Plus {
	renews := shotPlusNow.Add(20 * 24 * time.Hour)
	return kandocloud.Plus{Active: true, PlanName: "Kando Plus", RenewsAt: renews, ExpiresAt: renews, ManageURL: "https://kando.yldm.ai/account/manage/", SubscriptionStatus: "active",
		Allowance: kandocloud.Allowance{TotalUSD: 5, UsedUSD: usedUSD, ResetsAt: renews},
		Hosted:    kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
}

// shotPlusLifetime is Kando Plus lifetime bought the day before, without the monthly plan, which is offered for the AI allowance, and 1.2 GB of its 10 GB of Kando Hosted used.
func shotPlusLifetime() kandocloud.Plus {
	return kandocloud.Plus{Active: true, PlanName: "Kando Plus", Lifetime: true, LifetimeSince: shotPlusNow.Add(-24 * time.Hour), Offer: shotPlusOffer(),
		Hosted: kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
}

// shotPlusLifetimeOffer is Kando Plus lifetime as Kando Cloud offers it, at a made-up price.
func shotPlusLifetimeOffer() *kandocloud.Offer {
	return &kandocloud.Offer{Plan: kandocloud.PlanLifetime, Price: "49.99", Currency: "USD", HostedQuotaBytes: 10 << 30}
}

// shotPlusOffer is the plan as Kando Cloud offers it, at a made-up price.
func shotPlusOffer() *kandocloud.Offer {
	return &kandocloud.Offer{Price: "4.99", Currency: "USD", IntervalUnit: "month", IntervalCount: 1, AllowanceUSD: 5, HostedQuotaBytes: 10 << 30}
}
