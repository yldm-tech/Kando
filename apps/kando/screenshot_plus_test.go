package main

import (
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/settings"
	"kando/packages/media"
)

// TestScreenshotsPlus renders Settings › 会员 (screenshot_settings_test.go's shootSettings): signed out of EveryAPI; signed in without Kando Plus, with the plan EveryAPI offers; with Kando Plus renewing, part of its AI allowance used; with the allowance used up, and so with the wallet low, which makes 充值 the account's primary button; with Kando Plus active but an API Key for the AI service, which pays with it; and the AI 服务 page's line about it, which the key hides. Then an API Key alone, without Kando's own sign-in: 会员 with its balance and 改为在看懂内登录, the question that asks first, and the AI 服务 page showing the key's account by its balance. Nothing asks EveryAPI: the answer is made up, and the page counts as open already, so opening it asks nothing.
func TestScreenshotsPlus(t *testing.T) {
	f := newScreenshotFixture(t)
	shown, models, turbo := settingsShotFolders(t, f)
	shootSettings(t, f, settings.SectionPlus, "settings-plus-signed-out", shown, models, turbo, shotPlusSignedOut)
	shootSettings(t, f, settings.SectionPlus, "settings-plus-free", shown, models, turbo, func(a *app) { shotPlus(a, everyapi.Plus{Offer: shotPlusOffer()}) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-active", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(600_000)) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-exhausted", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(2_600_000)) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-exhausted-low", shown, models, turbo, func(a *app) {
		shotPlus(a, shotPlusActive(2_600_000))
		a.everyapi.summary.Balance = 0.40
	})
	shootSettings(t, f, settings.SectionPlus, "settings-plus-key", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(600_000)); shotPlusKey(a) })
	shootSettings(t, f, settings.SectionAI, "settings-ai-plus", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(600_000)) })
	shootSettings(t, f, settings.SectionAI, "settings-ai-plus-key", shown, models, turbo, func(a *app) { shotPlus(a, shotPlusActive(600_000)); shotPlusKey(a) })
	shootSettings(t, f, settings.SectionPlus, "settings-plus-key-only", shown, models, turbo, shotPlusKeyOnly)
	shootSettings(t, f, settings.SectionPlus, "settings-plus-switch", shown, models, turbo, func(a *app) { shotPlusKeyOnly(a); a.everyapiSwitchToSignIn() })
	shootSettings(t, f, settings.SectionAI, "settings-ai-key", shown, models, turbo, shotPlusKeyOnly)
}

// shotPlusNow is the day the scenes of 会员 read their dates against.
var shotPlusNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)

// shotPlusSignedOut is EveryAPI as the AI service without a key, Kando not signed in and no everyapi program on the computer.
func shotPlusSignedOut(a *app) {
	tools, ok := a.pipeline.(media.Tools)
	if !ok {
		return
	}
	tools.EveryAPI = ""
	a.syncLLM(tools.UseEveryAPICLI())
	a.plus.shown = true
}

// shotPlus shows Kando signed in to EveryAPI as Mika, with plus as EveryAPI's last answer about Kando Plus, for that sign-in.
func shotPlus(a *app, plus everyapi.Plus) {
	shotEveryAPISignedIn(a, 12.40)
	p := &a.plus
	p.now = func() time.Time { return shotPlusNow }
	p.plus, p.known, p.err, p.with = plus, true, nil, a.plusCred()
	p.checkedAt, p.answeredAt = shotPlusNow, shotPlusNow
	p.shown = true
}

// shotPlusKey gives EveryAPI, the AI service, a made-up API Key beside Kando's own sign-in, which the AI service pays with first, and its account's balance as EveryAPI said it.
func shotPlusKey(a *app) {
	tools, ok := a.pipeline.(media.Tools)
	if !ok {
		return
	}
	tools.Translator.APIKey = "sk-example-0123456789abcdef"
	a.syncLLM(tools.UseEveryAPICLI())
	a.everyapi.keySum = everyapiKeySummary{sum: everyapi.Summary{Name: "Mika", Balance: 8.20, Currency: "USD"}, have: true, with: a.everyapiKeyCredNow()}
}

// shotPlusKeyOnly is EveryAPI, the AI service, paid with a made-up API Key, without Kando's own sign-in and no everyapi program, with Kando Plus not active for that key and the key's balance, as EveryAPI last said. Both pages count as open already, so nothing asks.
func shotPlusKeyOnly(a *app) {
	shotPlusSignedOut(a)
	shotPlusKey(a)
	p := &a.plus
	p.now = func() time.Time { return shotPlusNow }
	p.plus, p.known, p.err, p.with = everyapi.Plus{}, true, nil, a.plusCred()
	p.checkedAt, p.answeredAt = shotPlusNow, shotPlusNow
	a.everyapi.pageOpen = true
}

// shotPlusActive is Kando Plus renewing in 20 days, with $5 of AI allowance this period of which used is spent, in quota units, and 1.2 GB of its 10 GB hosted storage used.
func shotPlusActive(used int64) everyapi.Plus {
	return everyapi.Plus{Active: true, PlanName: "Kando Plus", RenewsAt: shotPlusNow.Add(20 * 24 * time.Hour), ManageURL: "https://example.com/manage",
		AIAllowance: everyapi.Allowance{Total: 2_500_000, Used: used, QuotaPerUnit: 500_000},
		Relay:       everyapi.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
}

// shotPlusOffer is a plan as EveryAPI offers it, with a made-up price and seller.
func shotPlusOffer() *everyapi.Offer {
	tax, allowance := true, 5.0
	return &everyapi.Offer{PlanID: 7, PlanName: "Kando Plus", PriceDisplay: "$4.99", TaxIncluded: &tax, BillingPeriod: "month", AllowanceUSD: &allowance,
		RelayQuotaBytes: 10 << 30, LegalSeller: "Example Seller", TermsURL: "https://example.com/terms", TokushohoURL: "https://example.com/tokushoho",
		RefundURL: "https://example.com/refund", PurchaseURL: "https://example.com/buy"}
}
