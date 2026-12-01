package settings

import (
	"slices"
	"testing"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/locales/testlocale"
)

// plusNow is the time the 会员 page tests read the dates against.
var plusNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)

// plusOffer is an offer as EveryAPI gives one, with its price, its allowance and the pages of the law.
func plusOffer() *everyapi.Offer {
	tax, allowance := true, 5.0
	return &everyapi.Offer{PlanID: 7, PlanName: "Kando Plus", PriceDisplay: "$4.99", TaxIncluded: &tax, BillingPeriod: "month", AllowanceUSD: &allowance,
		RelayQuotaBytes: 10 << 30, LegalSeller: "Example Seller", TermsURL: "https://example.com/terms", TokushohoURL: "https://example.com/tokushoho",
		RefundURL: "https://example.com/refund", PurchaseURL: "https://example.com/buy"}
}

// plusSignedIn is the 会员 page's account signed in with Kando's own sign-in, the AI service EveryAPI, Kando Plus as plus says.
func plusSignedIn(plus everyapi.Plus) PlusAccount {
	return PlusAccount{Mode: PlusSignIn, EveryAPI: EveryAPIAccount{Shown: true, SignedIn: true, Name: "Mika", Balance: "$12.40"}, Asks: true, Known: true, Plus: plus, Now: plusNow}
}

// The 会员 page through the states of its account: offline mode shows nothing EveryAPI said and links to 隐私; signed out it offers 登录; an account that needs a top-up first offers 充值; a key or the everyapi program says the key uses no allowance; another AI service links to AI 服务.
func TestPlusPageAccount(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = PlusAccount{Mode: PlusOffline, Plus: everyapi.Plus{Active: true}, Known: true, Now: plusNow}
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists(whole(msgs.PlusOffline())) || app.Exists("id:settings-plus-status") || app.Exists("id:settings-everyapi-signin") {
		t.Fatalf("offline: %q", app.Texts())
	}
	app.Press("id:settings-plus-privacy")
	if a.section != SectionPrivacy {
		t.Fatalf("隐私… opened %q", a.section)
	}
	a.section = SectionPlus
	change(app, a, func() { a.plus = PlusAccount{Mode: PlusSignIn, EveryAPI: EveryAPIAccount{Shown: true}, Now: plusNow} })
	if !app.Exists("id:settings-everyapi-signin") || app.Exists("id:settings-plus-status") || app.Exists("id:settings-plus-compare-ai") {
		t.Fatalf("signed out: %q", app.Texts())
	}
	app.Press("id:settings-everyapi-signin")
	change(app, a, func() { a.plus.EveryAPI.Problem = EveryAPINeedsTopUp })
	if !app.Exists(whole(msgs.EveryAPIFailedPaid())) || !app.Exists("id:settings-plus-topup") {
		t.Fatalf("needs a top-up: %q", app.Texts())
	}
	app.Press("id:settings-plus-topup")
	change(app, a, func() { a.plus.EveryAPI.Problem = EveryAPISlotsFull })
	if !app.Exists(whole(msgs.EveryAPIFailedSlots())) || app.Exists("id:settings-plus-topup") || app.Exists("id:settings-plus-status") {
		t.Fatalf("slots full: %q", app.Texts())
	}
	change(app, a, func() { a.plus = PlusAccount{Mode: PlusKey, Asks: true, Known: true, Now: plusNow} })
	if !app.Exists(whole(msgs.PlusUsingKey())) || !app.Exists(whole(msgs.PlusKeyUsageNote())) || !app.Exists("id:settings-plus-status") {
		t.Fatalf("a key: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Mode = PlusCLI })
	if !app.Exists(whole(msgs.PlusUsingCLI())) {
		t.Fatalf("the everyapi program: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Mode = PlusEnv })
	if !app.Exists(whole(msgs.PlusUsingEnv())) {
		t.Fatalf("a key from the environment: %q", app.Texts())
	}
	// Kando's own sign-in answers for Kando Plus, but the AI service pays with a key, which comes first: the key's row shows under the account, with the note.
	change(app, a, func() { a.plus = plusSignedIn(everyapi.Plus{}); a.plus.ServiceKey = PlusEnv })
	if !app.Exists(whole(msgs.EveryAPIAccountLine("Mika", "$12.40"))) || !app.Exists(whole(msgs.PlusUsingEnv())) || !app.Exists(whole(msgs.PlusKeyUsageNote())) || !app.Exists("id:settings-plus-status") {
		t.Fatalf("a sign-in and a key: %q", app.Texts())
	}
	change(app, a, func() { a.plus = plusSignedIn(everyapi.Plus{}); a.plus.OtherService = true })
	if !app.Exists(whole(msgs.PlusOtherService())) || !app.Exists(whole(msgs.EveryAPIAccountLine("Mika", "$12.40"))) || !app.Exists("id:settings-plus-status") {
		t.Fatalf("another AI service: %q", app.Texts())
	}
	app.Press("id:settings-plus-open-ai")
	if a.section != SectionAI || !slices.Equal(a.calls[len(a.calls)-3:], []string{"everyapi sign in", "everyapi top up", "section " + SectionAI}) {
		t.Fatalf("section %q, calls %q", a.section, a.calls)
	}
}

// Kando Plus's states on the 会员 page: not subscribed with the offer, its price and the pages of the law, 开通 opening it; not subscribed without an offer; active and renewing with the allowance and the hosted storage, 管理; ending without renewing; unlimited; used up; the hosted storage full; the grace after it ended, with 重新开通; ended; and the last ask failing, with 重试.
func TestPlusPageStates(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = plusSignedIn(everyapi.Plus{Offer: plusOffer()})
	app := start(t, a)
	msgs := testlocale.Messages()
	for _, text := range []string{msgs.PlusFree(), msgs.PlusPurchasePrice("$4.99", "month"), msgs.PlusPerPeriod("$5.00", "month"), "10.0 GB",
		msgs.PlusPriceTaxIncluded(msgs.PlusPerPeriod("$4.99", "month")), msgs.PlusSoldByRenewal("Example Seller", "month"), msgs.PlusFreeNote()} {
		if !app.Exists(whole(text)) {
			t.Fatalf("free with an offer: no %q in %q", text, app.Texts())
		}
	}
	app.Press("id:settings-plus-purchase")
	app.Press("id:settings-plus-terms")
	app.Press("id:settings-plus-tokushoho")
	app.Press("id:settings-plus-refund")
	if !slices.Equal(a.calls, []string{"plus purchase", "plus link 0", "plus link 1", "plus link 2"}) {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.Offer = nil })
	if !app.Exists(whole(msgs.PlusFree())) || app.Exists("id:settings-plus-purchase") || app.Exists("id:settings-plus-compare-ai") {
		t.Fatalf("free without an offer: %q", app.Texts())
	}
	renews := plusNow.Add(20 * 24 * time.Hour)
	active := everyapi.Plus{Active: true, RenewsAt: renews, ManageURL: "https://example.com/manage", Offer: plusOffer(),
		AIAllowance: everyapi.Allowance{Total: 3_500_000, Used: 600_000, Rollover: 1_000_000, QuotaPerUnit: 500_000},
		Relay:       everyapi.Usage{QuotaBytes: 10 << 30, UsedBytes: 1288490188}}
	change(app, a, func() { a.plus = plusSignedIn(active) })
	for _, text := range []string{msgs.PlusRenews(renews), msgs.PlusAllowanceUsedRollover("$1.20", "$7.00", "$2.00"), msgs.PlusRelayUsed("1.2 GB", "10.0 GB")} {
		if !app.Exists(whole(text)) {
			t.Fatalf("active: no %q in %q", text, app.Texts())
		}
	}
	if !app.Exists("id:settings-plus-allowance-bar") || app.Exists("id:settings-plus-purchase") || app.Exists("id:settings-plus-compare-ai") {
		t.Fatalf("active: %q", app.Texts())
	}
	app.Press("id:settings-plus-manage")
	if a.calls[len(a.calls)-1] != "plus manage" {
		t.Fatalf("calls %q", a.calls)
	}
	change(app, a, func() { a.plus.Plus.RenewsAt, a.plus.Plus.ExpiresAt = time.Time{}, renews })
	if !app.Exists(whole(msgs.PlusExpires(renews))) {
		t.Fatalf("not renewing: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.AIAllowance.Total = 0 })
	if !app.Exists(whole(msgs.PlusAllowanceUnlimited())) || app.Exists("id:settings-plus-allowance-bar") {
		t.Fatalf("unlimited: %q", app.Texts())
	}
	change(app, a, func() {
		a.plus.Plus.RenewsAt = renews
		a.plus.Plus.AIAllowance = everyapi.Allowance{Total: 2_500_000, Used: 2_600_000, QuotaPerUnit: 500_000}
	})
	if !app.Exists(whole(msgs.PlusAllowanceExhausted(renews))) || !app.Exists("id:settings-plus-allowance-bar") {
		t.Fatalf("used up: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus.Relay.UsedBytes = 10 << 30 })
	if !app.Exists(whole(msgs.PlusRelayFull())) {
		t.Fatalf("storage full: %q", app.Texts())
	}
	until, deleted := plusNow.Add(5*24*time.Hour), plusNow.Add(35*24*time.Hour)
	change(app, a, func() {
		a.plus = plusSignedIn(everyapi.Plus{GraceUntil: until, DeleteAt: deleted, Offer: plusOffer(), Relay: everyapi.Usage{QuotaBytes: 10 << 30, UsedBytes: 1 << 30}})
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
	change(app, a, func() {
		a.plus = PlusAccount{Mode: PlusSignIn, EveryAPI: a.plus.EveryAPI, Asks: true, Failed: true, Now: plusNow}
	})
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

// The AI page's line about Kando Plus: active with what is left, not subscribed, none until EveryAPI said and none while the AI service pays with a key; 详情 opens 会员.
func TestPlusAISummary(t *testing.T) {
	a := newFakeApp()
	a.section = SectionAI
	a.provider = "everyapi"
	a.account = EveryAPIAccount{Shown: true, SignedIn: true, Name: "Mika", Balance: "$12.40"}
	a.plus = plusSignedIn(everyapi.Plus{Active: true, AIAllowance: everyapi.Allowance{Total: 2_500_000, Used: 600_000, QuotaPerUnit: 500_000}})
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists(whole(msgs.PlusAISummaryLeft("$3.80"))) {
		t.Fatalf("active: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Plus = everyapi.Plus{} })
	if !app.Exists(whole(msgs.PlusAISummaryFree())) {
		t.Fatalf("free: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Known = false })
	if app.Exists("id:settings-llm-plus") {
		t.Fatalf("unknown: %q", app.Texts())
	}
	// A key, beside the sign-in or in its place, uses no allowance, so the line says nothing about the AI service.
	change(app, a, func() { a.plus.Known, a.plus.ServiceKey = true, PlusKey })
	if app.Exists("id:settings-llm-plus") {
		t.Fatalf("a key beside the sign-in: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Mode, a.plus.ServiceKey = PlusKey, PlusSignIn })
	if app.Exists("id:settings-llm-plus") {
		t.Fatalf("a key: %q", app.Texts())
	}
	change(app, a, func() { a.plus.Mode = PlusSignIn })
	app.Press("id:settings-llm-plus-open")
	if a.section != SectionPlus {
		t.Fatalf("详情 opened %q", a.section)
	}
}

// 改为在看懂内登录 shows for an API Key typed and for the everyapi program's sign-in, beside Kando's own sign-in too, and never for a key from the environment, offline or while a sign-in is under way; it asks first, saying what the switch does for each, and 取消 or 继续 answers.
func TestPlusPageSwitch(t *testing.T) {
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = PlusAccount{Mode: PlusKey, Asks: true, Key: EveryAPIAccount{Shown: true, KeyMode: KeyModeKey, Balance: "$3.00"}, Now: plusNow}
	app := start(t, a)
	msgs := testlocale.Messages()
	if !app.Exists("id:settings-plus-switch") || !app.Exists(whole(msgs.PlusUsingKeyBalance("$3.00"))) {
		t.Fatalf("a key: %q", app.Texts())
	}
	app.Press("id:settings-plus-switch")
	app.Settle()
	if !app.Exists("id:settings-plus-switch-confirm") || !app.Exists(whole(msgs.PlusSwitchKeyMessage())) {
		t.Fatalf("asking about a key: %q", app.Texts())
	}
	app.Press("id:settings-plus-switch-cancel")
	app.Settle()
	if app.Exists("id:settings-plus-switch-confirm") || a.calls[len(a.calls)-1] != "everyapi switch false" {
		t.Fatalf("取消: %q", a.calls)
	}
	change(app, a, func() { a.plus.Mode, a.plus.Key.KeyMode = PlusCLI, KeyModeCLI })
	app.Press("id:settings-plus-switch")
	app.Settle()
	if !app.Exists(whole(msgs.PlusSwitchCLIMessage())) {
		t.Fatalf("asking about the everyapi program: %q", app.Texts())
	}
	app.Press("id:settings-plus-switch-ok")
	app.Settle()
	if a.calls[len(a.calls)-1] != "everyapi switch true" {
		t.Fatalf("继续: %q", a.calls)
	}
	change(app, a, func() { a.plus = plusSignedIn(everyapi.Plus{}); a.plus.ServiceKey = PlusKey })
	if !app.Exists("id:settings-plus-switch") {
		t.Fatalf("a key beside the sign-in: %q", app.Texts())
	}
	app.Press("id:settings-plus-switch")
	app.Settle()
	if !app.Exists(whole(msgs.PlusSwitchSignedInMessage())) {
		t.Fatalf("asking beside the sign-in: %q", app.Texts())
	}
	app.Press("id:settings-plus-switch-cancel")
	app.Settle()
	for _, x := range []PlusAccount{
		{Mode: PlusEnv, Asks: true, Now: plusNow},
		{Mode: PlusOffline, Now: plusNow},
		{Mode: PlusKey, Asks: true, EnvKey: true, Now: plusNow},
		{Mode: PlusSignIn, ServiceKey: PlusKey, EveryAPI: EveryAPIAccount{Shown: true, SigningIn: true}, Now: plusNow},
	} {
		change(app, a, func() { a.plus = x })
		if app.Exists("id:settings-plus-switch") {
			t.Fatalf("offered for %+v: %q", x, app.Texts())
		}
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

// 充值 is the account's primary button only while Kando Plus's allowance is spent and the wallet that pays meanwhile is low, and only while Kando's own sign-in pays.
func TestPlusUrgesTopUp(t *testing.T) {
	spent := everyapi.Plus{Active: true, AIAllowance: everyapi.Allowance{Total: 2_500_000, Used: 2_600_000, QuotaPerUnit: 500_000}}
	low := func(x PlusAccount) PlusAccount { x.EveryAPI.Low = true; return x }
	for _, c := range []struct {
		name string
		x    PlusAccount
		want bool
	}{
		{"spent and low", low(plusSignedIn(spent)), true},
		{"spent, wallet fine", plusSignedIn(spent), false},
		{"allowance left", low(plusSignedIn(everyapi.Plus{Active: true, AIAllowance: everyapi.Allowance{Total: 2_500_000, Used: 600_000, QuotaPerUnit: 500_000}})), false},
		{"unlimited", low(plusSignedIn(everyapi.Plus{Active: true})), false},
		{"no Kando Plus", low(plusSignedIn(everyapi.Plus{AIAllowance: spent.AIAllowance})), false},
		{"a key pays", func() PlusAccount { x := low(plusSignedIn(spent)); x.ServiceKey = PlusKey; return x }(), false},
		{"another service", func() PlusAccount { x := low(plusSignedIn(spent)); x.OtherService = true; return x }(), false},
	} {
		if got := c.x.urgeTopUp(); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	a := newFakeApp()
	a.section = SectionPlus
	a.plus = low(plusSignedIn(spent))
	app := start(t, a)
	app.Press("id:settings-everyapi-topup")
	if a.calls[len(a.calls)-1] != "everyapi top up" {
		t.Fatalf("calls %q", a.calls)
	}
}
