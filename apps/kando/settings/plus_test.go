package settings

import (
	"slices"
	"testing"
	"time"

	"kando/apps/kando/kandocloud"
	"kando/apps/kando/locales/testlocale"

	"github.com/nsgo-dev/nsgo/core"
)

// plusNow is the time the 会员 page tests read the dates against.
var plusNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)

// plusOffer is the plan as Kando Cloud offers it.
func plusOffer() *kandocloud.Offer {
	return &kandocloud.Offer{Price: "4.99", Currency: "USD", IntervalUnit: "month", IntervalCount: 1, AllowanceUSD: 5, HostedQuotaBytes: 10 << 30}
}

// plusLifetimeOffer is Kando Plus lifetime as Kando Cloud offers it.
func plusLifetimeOffer() *kandocloud.Offer {
	return &kandocloud.Offer{Plan: kandocloud.PlanLifetime, Price: "49.99", Currency: "USD", HostedQuotaBytes: 10 << 30}
}

// plusSignedIn is the 会员 page's account signed in as Mika, Kando Plus as plus says.
func plusSignedIn(plus kandocloud.Plus) PlusAccount {
	return PlusAccount{Account: KandoAccount{SignedIn: true, Name: "Mika", Email: "mika@example.com"}, Known: true, Plus: plus, Now: plusNow}
}

// The 会员 page through the states of the Kando account: offline mode shows nothing Kando Cloud said and links to 隐私; signed out it offers 使用 Google 登录; signing in, 取消; each failure says why; signed in it names the account, with 退出登录, and shows Kando Plus. Nothing on it names EveryAPI.
func TestPlusPageAccount(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = PlusAccount{Account: KandoAccount{Offline: true, SignedIn: true}, Now: plusNow}
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists(whole(msgs.PlusOffline())) || app.Exists("id:settings-plus-status") || app.Exists("id:settings-plus-signin") || app.Exists("id:settings-plus-signout") {
		t.Fatalf("offline: %q", app.Texts())
	}
	app.Press("id:settings-plus-privacy")
	if a.section != SectionPrivacy {
		t.Fatalf("隐私… opened %q", a.section)
	}
	a.section = SectionPlus
	change(app, a, func() { a.plus = PlusAccount{Now: plusNow} })
	if !app.Exists(whole(msgs.PlusKandoAccount())) || !app.Exists(whole(msgs.PlusSignedOutNote())) || !app.Exists("id:settings-plus-signin") || app.Exists("id:settings-plus-status") || app.Exists("id:settings-plus-compare-ai") {
		t.Fatalf("signed out: %q", app.Texts())
	}
	app.Press("id:settings-plus-signin")
	change(app, a, func() { a.plus.Account.SigningIn = true })
	if !app.Exists(whole(msgs.PlusSigningIn())) || !app.Exists("id:settings-plus-cancel") || app.Exists("id:settings-plus-signin") {
		t.Fatalf("signing in: %q", app.Texts())
	}
	app.Press("id:settings-plus-cancel")
	for problem, text := range map[KandoProblem]string{
		KandoMissing: msgs.PlusSignInMissing(), KandoBrowserClosed: msgs.PlusSignInBrowser(), KandoDenied: msgs.PlusSignInDenied(),
		KandoTimedOut: msgs.PlusSignInTimedOut(), KandoEnded: msgs.PlusSignInEnded(), KandoFailed: msgs.PlusSignInFailed(),
	} {
		change(app, a, func() { a.plus = PlusAccount{Account: KandoAccount{Problem: problem}, Now: plusNow} })
		if !app.Exists(whole(text)) || !app.Exists("id:settings-plus-signin") {
			t.Fatalf("problem %d: %q", problem, app.Texts())
		}
	}
	change(app, a, func() { a.plus = PlusAccount{Account: KandoAccount{Loading: true}, Now: plusNow} })
	if !app.Exists(whole(msgs.PlusAccountLoading())) {
		t.Fatalf("loading: %q", app.Texts())
	}
	change(app, a, func() { a.plus = plusSignedIn(kandocloud.Plus{}) })
	if !app.Exists(whole(msgs.PlusAccountNameEmail("Mika", "mika@example.com"))) || !app.Exists("id:settings-plus-signout") || !app.Exists("id:settings-plus-status") || app.Exists("id:settings-plus-signin") {
		t.Fatalf("signed in: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Account.Name = "" })
	if !app.Exists(whole("mika@example.com")) {
		t.Fatalf("no name: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Account.NotSaved = true })
	if !app.Exists(whole(msgs.PlusAccountNotSaved())) {
		t.Fatalf("not saved: %q", app.Texts())
	}
	app.Press("id:settings-plus-signout")
	if !slices.Equal(a.calls[len(a.calls)-3:], []string{"kando sign in", "kando cancel", "kando sign out"}) {
		t.Fatalf("calls %q", a.calls)
	}
	for _, text := range app.Texts() {
		if text == "EveryAPI" || slices.Contains([]string{msgs.EveryAPIAccount(), msgs.EveryAPITopUp()}, text) {
			t.Fatalf("the page names EveryAPI: %q", app.Texts())
		}
	}
}

// Kando Plus's states on the 会员 page: not subscribed with the offer and its price, 订阅 opening the account site; not subscribed with nothing on sale; active and renewing with the allowance, its reset day and Kando Hosted, 管理; a period to pay, 付款; the renewal's payment failed; ending without renewing; used up; Kando Hosted full; the grace after it ended, with 重新开通; ended; and the last ask failing, with 重试.
func TestPlusPageStates(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = plusSignedIn(kandocloud.Plus{Offer: plusOffer()})
	app := start(t, a)
	msgs := testlocale.Messages()
	for _, text := range []string{msgs.PlusFree(), msgs.PlusPurchasePrice("$4.99", "month"), msgs.PlusPerPeriod("$5.00", "month"), "10.0 GB", msgs.PlusPerPeriod("$4.99", "month"), msgs.PlusFreeNote()} {
		if !app.Exists(whole(text)) {
			t.Fatalf("free with an offer: no %q in %q", text, app.Texts())
		}
	}
	app.Press("id:settings-plus-subscribe")
	if !slices.Equal(a.calls, []string{"plus subscribe"}) {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.Offer = nil })
	if !app.Exists(whole(msgs.PlusFree())) || !app.Exists(whole(msgs.PlusNotOnSale())) || app.Exists("id:settings-plus-subscribe") || app.Exists("id:settings-plus-compare-ai") {
		t.Fatalf("free with nothing on sale: %q", app.Texts())
	}
	renews := plusNow.Add(20 * 24 * time.Hour)
	active := kandocloud.Plus{Active: true, RenewsAt: renews, ExpiresAt: renews, ManageURL: "https://kando.yldm.ai/account/manage/", SubscriptionStatus: "active",
		Allowance: kandocloud.Allowance{TotalUSD: 5, UsedUSD: 1.2, ResetsAt: renews},
		Hosted:    kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
	change(app, a, func() { a.plus = plusSignedIn(active) })
	for _, text := range []string{msgs.PlusRenews(renews), msgs.PlusAllowanceUsedResets("$1.20", "$5.00", renews), msgs.PlusRelayUsed("1.2 GB", "10.0 GB")} {
		if !app.Exists(whole(text)) {
			t.Fatalf("active: no %q in %q", text, app.Texts())
		}
	}
	if !app.Exists("id:settings-plus-allowance-bar") || app.Exists("id:settings-plus-subscribe") || app.Exists("id:settings-plus-pay") || app.Exists("id:settings-plus-compare-ai") || app.Exists(whole(msgs.PlusNotOnSale())) {
		t.Fatalf("active: %q", app.Texts())
	}
	app.Press("id:settings-plus-manage")
	if a.calls[len(a.calls)-1] != "plus manage" {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.PayURL, a.plus.Plus.RenewsAt = "https://pay.example.com/i/1", time.Time{} })
	if !app.Exists(whole(msgs.PlusPayDue(renews))) || !app.Exists("id:settings-plus-pay") {
		t.Fatalf("a period to pay: %q", app.Texts())
	}
	app.Press("id:settings-plus-pay")
	if a.calls[len(a.calls)-1] != "plus pay" {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.PayURL, a.plus.Plus.SubscriptionStatus = "", "past_due" })
	if !app.Exists(whole(msgs.PlusPastDue(renews))) || app.Exists("id:settings-plus-pay") {
		t.Fatalf("past due: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.SubscriptionStatus = "canceled" })
	if !app.Exists(whole(msgs.PlusExpires(renews))) {
		t.Fatalf("not renewing: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.Allowance = kandocloud.Allowance{TotalUSD: 5, UsedUSD: 5.2, ResetsAt: renews} })
	if !app.Exists(whole(msgs.PlusAllowanceExhausted(renews))) || !app.Exists("id:settings-plus-allowance-bar") {
		t.Fatalf("used up: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.Allowance = kandocloud.Allowance{} })
	if app.Exists("id:settings-plus-allowance") {
		t.Fatalf("no allowance: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.Hosted.UsedBytes = 10 << 30 })
	if !app.Exists(whole(msgs.PlusRelayFull())) {
		t.Fatalf("storage full: %q", app.Texts())
	}
	until, deleted := plusNow.Add(5*24*time.Hour), plusNow.Add(35*24*time.Hour)
	change(app, a, func() {
		a.plus = plusSignedIn(kandocloud.Plus{GraceUntil: until, DeleteAt: deleted, Offer: plusOffer(), Hosted: kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1 << 30}})
	})
	if !app.Exists(whole(msgs.PlusGrace(until, deleted))) || !app.Exists(whole(msgs.PlusPurchaseAgain())) || !app.Exists("id:settings-plus-relay") {
		t.Fatalf("grace: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Now = deleted })
	if !app.Exists(whole(msgs.PlusEnded())) || !app.Exists(whole(msgs.PlusPurchaseAgain())) || app.Exists("id:settings-plus-relay") {
		t.Fatalf("ended: %q", app.Texts())
	}
	checked := plusNow.Add(-time.Hour)
	change(app, a, func() { a.plus = plusSignedIn(active); a.plus.Failed, a.plus.CheckedAt = true, checked })
	if !app.Exists(whole(msgs.PlusRenews(renews))) || !app.Exists(whole(msgs.PlusStale(checked))) || !app.Exists("id:settings-plus-retry") {
		t.Fatalf("stale: %q", app.Texts())
	}
	app.Press("id:settings-plus-retry")
	change(app, a, func() { a.plus = PlusAccount{Account: a.plus.Account, Failed: true, Now: plusNow} })
	if !app.Exists(whole(msgs.PlusCheckFailed())) || !app.Exists("id:settings-plus-retry") {
		t.Fatalf("failed: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Failed, a.plus.Checking = false, true })
	if !app.Exists(whole(msgs.PlusChecking())) || app.Exists("id:settings-plus-retry") {
		t.Fatalf("checking: %q", app.Texts())
	}
	if a.calls[len(a.calls)-1] != "plus retry" {
		t.Fatalf("calls %q", a.calls)
	}
}

// Kando Plus lifetime on the 会员 page: without Kando Plus, 买断 beside 订阅, which now names the monthly plan, and the compare card in two columns, 月付 and 买断, lifetime without an AI allowance, which a note right below 买断 says while the monthly plan is on sale beside it; a lifetime member is 永久会员 with no end date, Kando Hosted, and the monthly plan offered for the AI allowance with 订阅; one with the monthly plan too has the allowance as a subscriber does, and nothing offered.
func TestPlusPageLifetime(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = plusSignedIn(kandocloud.Plus{Offer: plusOffer(), LifetimeOffer: plusLifetimeOffer()})
	app := start(t, a)
	msgs := testlocale.Messages()
	for _, text := range []string{msgs.PlusFree(), msgs.PlusSubscribePrice("$4.99", "month"), msgs.PlusBuyLifetimePrice("$49.99"), msgs.PlusCompareMonthly(), msgs.PlusCompareLifetime(), msgs.PlusPerPeriod("$5.00", "month"), msgs.PlusPerPeriod("$4.99", "month"), "$49.99", msgs.PlusFreeNote()} {
		if !app.Exists(whole(text)) {
			t.Fatalf("free with both offers: no %q in %q", text, app.Texts())
		}
	}
	if app.Exists(whole(msgs.PlusPurchasePrice("$4.99", "month"))) || !app.Exists("id:settings-plus-compare-ai-value-lifetime") || !app.Exists("id:settings-plus-compare-relay-value-lifetime") {
		t.Fatalf("free with both offers: %q", app.Texts())
	}
	// That lifetime includes no AI allowance is said right below 买断, before the compare card.
	texts := app.Texts()
	buy, note, compare := slices.Index(texts, msgs.PlusBuyLifetimePrice("$49.99")), slices.Index(texts, msgs.PlusLifetimeNoAI()), slices.Index(texts, msgs.PlusCompare())
	if buy < 0 || note < buy || compare < note {
		t.Fatalf("free with both offers: no %q between 买断 and the compare card in %q", msgs.PlusLifetimeNoAI(), texts)
	}
	app.Press("id:settings-plus-lifetime")
	app.Press("id:settings-plus-subscribe")
	if !slices.Equal(a.calls, []string{"plus buy lifetime", "plus subscribe"}) {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.Offer = nil })
	if !app.Exists("id:settings-plus-lifetime") || app.Exists("id:settings-plus-subscribe") || !app.Exists("id:settings-plus-compare-price") || app.Exists(whole(msgs.PlusNotOnSale())) || app.Exists(whole(msgs.PlusLifetimeNoAI())) {
		t.Fatalf("free with lifetime alone on sale: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.Offer, a.plus.Plus.LifetimeOffer = plusOffer(), nil })
	if !app.Exists(whole(msgs.PlusPurchasePrice("$4.99", "month"))) || app.Exists("id:settings-plus-lifetime") || app.Exists("id:settings-plus-compare-plans") || app.Exists("id:settings-plus-compare-ai-value-lifetime") || app.Exists(whole(msgs.PlusLifetimeNoAI())) {
		t.Fatalf("free with the monthly plan alone on sale, as an older Kando Cloud offers it: %q", app.Texts())
	}

	lifetime := kandocloud.Plus{Active: true, PlanName: "Kando Plus", Lifetime: true, LifetimeSince: plusNow.Add(-24 * time.Hour), Offer: plusOffer(),
		Hosted: kandocloud.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
	change(app, a, func() { a.plus = plusSignedIn(lifetime) })
	for _, text := range []string{msgs.PlusLifetime(), msgs.PlusRelayUsed("1.2 GB", "10.0 GB"), msgs.PlusCompareAI(), msgs.PlusMonthlyAI("$5.00", "month"), msgs.PlusSubscribePrice("$4.99", "month")} {
		if !app.Exists(whole(text)) {
			t.Fatalf("lifetime: no %q in %q", text, app.Texts())
		}
	}
	if app.Exists("id:settings-plus-allowance") || app.Exists("id:settings-plus-lifetime") || app.Exists("id:settings-plus-compare-ai") || app.Exists("id:settings-plus-manage") || app.Exists("id:settings-plus-pay") || app.Exists(whole(msgs.PlusLifetimeNoAI())) {
		t.Fatalf("lifetime: %q", app.Texts())
	}
	app.Press("id:settings-plus-subscribe")
	if a.calls[len(a.calls)-1] != "plus subscribe" {
		t.Fatalf("calls %q", a.calls)
	}

	renews := plusNow.Add(20 * 24 * time.Hour)
	change(app, a, func() {
		a.plus.Plus.MonthlyActive, a.plus.Plus.MonthlyExpiresAt, a.plus.Plus.RenewsAt, a.plus.Plus.Offer = true, renews, renews, nil
		a.plus.Plus.Allowance = kandocloud.Allowance{TotalUSD: 5, UsedUSD: 1.2, ResetsAt: renews}
		a.plus.Plus.ManageURL, a.plus.Plus.SubscriptionStatus = "https://kando.yldm.ai/account/manage/", "active"
	})
	for _, text := range []string{msgs.PlusLifetime(), msgs.PlusAllowanceUsedResets("$1.20", "$5.00", renews), msgs.PlusRelayUsed("1.2 GB", "10.0 GB")} {
		if !app.Exists(whole(text)) {
			t.Fatalf("lifetime and monthly: no %q in %q", text, app.Texts())
		}
	}
	if !app.Exists("id:settings-plus-allowance-bar") || !app.Exists("id:settings-plus-manage") || app.Exists("id:settings-plus-monthly-ai") || app.Exists("id:settings-plus-subscribe") || app.Exists("id:settings-plus-lifetime") {
		t.Fatalf("lifetime and monthly: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.PayURL = "https://pay.example.com/i/1" })
	if !app.Exists(whole(msgs.PlusLifetime())) || !app.Exists("id:settings-plus-pay") {
		t.Fatalf("lifetime with the monthly plan's period to pay: %q", app.Texts())
	}
}

// 改为在看懂内登录, on the AI page's row of a key's account, shows while the app offers it; it asks first, saying what the switch does for a key, for the everyapi program and beside Kando's own sign-in, and 取消 or 继续 answers.
func TestAIPageSwitch(t *testing.T) {
	a := newFakeApp()
	a.section = SectionAI
	a.provider = "everyapi"
	a.account = EveryAPIAccount{Shown: true, KeyMode: KeyModeKey, Name: "Mika", Balance: "$3.00", Switchable: true}
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists("id:settings-everyapi-switch") {
		t.Fatalf("a key: %q", app.Texts())
	}
	app.Press("id:settings-everyapi-switch")
	app.Settle()
	if !app.Exists("id:settings-everyapi-switch-confirm") || !app.Exists(whole(msgs.EveryAPISwitchKeyMessage())) {
		t.Fatalf("asking about a key: %q", app.Texts())
	}
	app.Press("id:settings-everyapi-switch-cancel")
	app.Settle()
	if app.Exists("id:settings-everyapi-switch-confirm") || a.calls[len(a.calls)-1] != "everyapi switch false" {
		t.Fatalf("取消: %q", a.calls)
	}
	change(app, a, func() { a.account.KeyMode = KeyModeCLI })
	app.Press("id:settings-everyapi-switch")
	app.Settle()
	if !app.Exists(whole(msgs.EveryAPISwitchCLIMessage())) {
		t.Fatalf("asking about the everyapi program: %q", app.Texts())
	}
	app.Press("id:settings-everyapi-switch-ok")
	app.Settle()
	if a.calls[len(a.calls)-1] != "everyapi switch true" {
		t.Fatalf("继续: %q", a.calls)
	}
	change(app, a, func() { a.account.KeyMode, a.account.SignInHeld = KeyModeKey, true })
	app.Press("id:settings-everyapi-switch")
	app.Settle()
	if !app.Exists(whole(msgs.EveryAPISwitchSignedInMessage())) {
		t.Fatalf("asking beside the sign-in: %q", app.Texts())
	}
	app.Press("id:settings-everyapi-switch-cancel")
	app.Settle()
	change(app, a, func() { a.account.Switchable = false })
	if app.Exists("id:settings-everyapi-switch") {
		t.Fatalf("offered while it is not: %q", app.Texts())
	}
}

// The AI page while a key or the everyapi program's sign-in pays shows that account's balance with 充值, and nothing to sign in or out with; Kando's own sign-in keeps its row.
func TestAIPageKeyAccount(t *testing.T) {
	a := newFakeApp()
	a.section = SectionAI
	a.provider = "everyapi"
	a.account = EveryAPIAccount{Shown: true, KeyMode: KeyModeKey, Name: "Mika", Balance: "$3.00"}
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists("id:settings-everyapi-key") || !app.Exists(whole(msgs.EveryAPIAccountLine("Mika", "$3.00"))) || !app.Exists("id:settings-everyapi-topup") || app.Exists("id:settings-everyapi-signin") || app.Exists("id:settings-everyapi-account") {
		t.Fatalf("a key: %q", app.Texts())
	}
	change(app, a, func() { a.account = EveryAPIAccount{Shown: true, KeyMode: KeyModeCLI, Name: "EveryAPI"} })
	if !app.Exists(whole(msgs.EveryAPIUsingCLI())) || app.Exists("id:settings-everyapi-topup") || app.Exists("id:settings-everyapi-signin") {
		t.Fatalf("the everyapi program: %q", app.Texts())
	}
	change(app, a, func() {
		a.account = EveryAPIAccount{Shown: true, KeyMode: KeyModeEnv, Name: "EveryAPI", BalanceFailed: true}
	})
	if !app.Exists(whole(msgs.EveryAPIBalanceFailed("EveryAPI"))) {
		t.Fatalf("a key from the environment: %q", app.Texts())
	}
	change(app, a, func() { a.account = EveryAPIAccount{Shown: true} })
	if !app.Exists("id:settings-everyapi-signin") || app.Exists("id:settings-everyapi-key") {
		t.Fatalf("Kando's own sign-in: %q", app.Texts())
	}
}

// While its checkout is asked for, the button that buys a plan waits; a failed ask says why under the card. The checkout sheet shows the payment page in a web view, whose navigations reach the app, says when the page did not load, and closes with 关闭 or Escape, not with a press beside it; 在浏览器中打开 goes on in the browser.
func TestPlusCheckoutSheet(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = plusSignedIn(kandocloud.Plus{Offer: plusOffer(), LifetimeOffer: plusLifetimeOffer()})
	app := start(t, a)
	msgs := testlocale.Messages()
	if app.Exists("id:settings-plus-checkout") {
		t.Fatalf("the sheet shows before anything was bought: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Buying = kandocloud.PlanLifetime })
	app.Press("id:settings-plus-lifetime")
	if slices.Contains(a.calls, "plus buy lifetime") {
		t.Fatal("买断 bought again while its checkout was asked for")
	}
	app.Press("id:settings-plus-subscribe")
	if !slices.Contains(a.calls, "plus subscribe") {
		t.Fatal("订阅 waited for the lifetime checkout")
	}
	for problem, text := range map[PlusBuyProblem]string{PlusBuyFailed: msgs.PlusBuyFailed(), PlusBuyRateLimited: msgs.PlusBuyRateLimited(), PlusBuyOwned: msgs.PlusBuyOwned()} {
		change(app, a, func() { a.plus.Buying, a.plus.BuyProblem = "", problem })
		if !app.Exists(whole(text)) {
			t.Errorf("problem %d: %q", problem, app.Texts())
		}
	}
	change(app, a, func() { a.plus.BuyProblem = PlusBuyNoProblem })
	if app.Exists(whole(msgs.PlusBuyFailed())) {
		t.Fatalf("a problem stayed: %q", app.Texts())
	}

	const link = "https://pay.example.com/c/1"
	change(app, a, func() { a.plusCheckout = link })
	if !app.Exists("id:settings-plus-checkout") || app.FindMounted("id:settings-plus-checkout-page").Web.Source.Src != link || app.Exists(whole(msgs.PlusCheckoutLoadFailed())) {
		t.Fatalf("the sheet: %q", app.Texts())
	}
	app.Navigate("id:settings-plus-checkout-page", core.WebNavigation{URL: link + "/3ds"})
	if !slices.Contains(a.plusNavigated, link+"/3ds") {
		t.Fatalf("navigated %q", a.plusNavigated)
	}
	change(app, a, func() { a.plusCheckoutFailed = true })
	if !app.Exists(whole(msgs.PlusCheckoutLoadFailed())) {
		t.Fatalf("failed: %q", app.Texts())
	}
	app.Press("id:settings-plus-checkout-browser")
	app.Press("id:settings-plus-checkout-close")
	if !slices.Contains(a.calls, "plus checkout browser") || !slices.Contains(a.calls, "plus checkout close") {
		t.Fatalf("calls %q", a.calls)
	}
	a.calls = nil
	app.Key("escape")
	if !slices.Contains(a.calls, "plus checkout close") {
		t.Fatalf("Escape: calls %q", a.calls)
	}
	change(app, a, func() { a.plusCheckout = "" })
	if app.Exists("id:settings-plus-checkout") {
		t.Fatalf("closed: %q", app.Texts())
	}
}
