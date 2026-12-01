package settings

import (
	"fmt"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/live"
	"kando/apps/kando/locales"
	"kando/apps/kando/settings/form"
	"kando/apps/kando/theme"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"
)

// PlusMode is where the EveryAPI account Settings › 会员 shows comes from (PlusAccount.Mode).
type PlusMode uint8

const (
	// PlusSignIn is Kando's own EveryAPI sign-in, whether Kando holds one or not, which the page shows as the AI page's account row does (PlusAccount.EveryAPI).
	PlusSignIn PlusMode = iota
	// PlusOffline is offline mode, in which the page asks EveryAPI nothing and shows nothing it said before.
	PlusOffline
	// PlusKey is an API Key entered for EveryAPI on the AI page, PlusCLI the everyapi command-line program's sign-in, and PlusEnv a key from KANDO_LLM_API_KEY or EVERYAPI_API_KEY; Kando Plus is asked with them while Kando holds no sign-in of its own.
	PlusKey
	PlusCLI
	PlusEnv
)

// PlusLink is one of the pages of the law an offer of Kando Plus links to (PlusAccount.Plus.Offer), which App.PlusOpenLink opens.
type PlusLink uint8

const (
	PlusTerms PlusLink = iota
	PlusTokushoho
	PlusRefund
)

// PlusAccount is what Settings › 会员 shows: the EveryAPI account Kando Plus is asked with, and Kando Plus as EveryAPI last said. Mode says where the account comes from, EveryAPI is Kando's own sign-in for PlusSignIn, and OtherService is set while the AI service is not EveryAPI, so the allowance is not used. ServiceKey is PlusKey or PlusEnv while Kando's own sign-in is held, and answers for Kando Plus, but the AI service's EveryAPI pays with a key, which comes first (media.Tools.UseEveryAPICLI) and uses no allowance; PlusSignIn otherwise. Asks is set while there is a credential to ask Kando Plus with, and only then the Kando Plus card shows. Key is the AI service's EveryAPI account while a key or the everyapi program's sign-in pays for it, as the AI page shows it, with its balance (EveryAPIAccount.KeyMode). EnvKey is set while the environment names an EveryAPI key (KANDO_LLM_API_KEY or EVERYAPI_API_KEY), which Kando cannot forget, so signing in in Kando instead is not offered. Known is an answer for that credential, Plus what it said; Checking an ask under way, and Failed the last ask failing, at CheckedAt, which leaves a known answer stale. Now is the time the page reads the dates against.
type PlusAccount struct {
	Mode         PlusMode
	EveryAPI     EveryAPIAccount
	OtherService bool
	ServiceKey   PlusMode
	Key          EveryAPIAccount
	EnvKey       bool
	Asks         bool
	Checking     bool
	Known        bool
	Failed       bool
	CheckedAt    time.Time
	Plus         everyapi.Plus
	Now          time.Time
}

// active reports whether the account has Kando Plus, as the last answer said.
func (x PlusAccount) active() bool { return x.Known && x.Plus.Active }

// grace reports whether Kando Plus ended and the grace after it, in which the hosted storage only reads, still runs.
func (x PlusAccount) grace() bool { return x.Known && x.Plus.Grace(x.Now) }

// ended reports whether Kando Plus ended and the grace after it ran out.
func (x PlusAccount) ended() bool {
	return x.Known && !x.Plus.Active && !x.Plus.GraceUntil.IsZero() && !x.Plus.Grace(x.Now)
}

// urgeTopUp reports whether 充值 is the account row's primary button: Kando Plus's allowance this period is spent and the wallet, which pays for what is translated until it renews, is low. Only while Kando's own sign-in pays, as a key or another AI service does not draw on the allowance.
func (x PlusAccount) urgeTopUp() bool {
	return x.active() && x.Plus.AIAllowance.Exhausted() && x.EveryAPI.SignedIn && x.EveryAPI.Low && x.ServiceKey == PlusSignIn && !x.OtherService
}

// keyMode is how the AI service's EveryAPI pays when that is not Kando's own sign-in, a key or the everyapi program's sign-in, and PlusSignIn when it is, or offline.
func (x PlusAccount) keyMode() PlusMode {
	if x.ServiceKey != PlusSignIn {
		return x.ServiceKey
	}
	return x.Mode
}

// keyed reports whether the AI service's EveryAPI pays with a key or the everyapi program's sign-in, which use no Kando Plus allowance.
func (x PlusAccount) keyed() bool {
	m := x.keyMode()
	return m == PlusKey || m == PlusCLI || m == PlusEnv
}

// switchable reports whether the page offers to sign in in Kando in place of what pays for the AI service now: an API Key entered on the AI page or the everyapi program's sign-in, never while the environment names a key, which Kando cannot forget, and not while a sign-in is under way.
func (x PlusAccount) switchable() bool {
	m := x.keyMode()
	return x.Mode != PlusOffline && (m == PlusKey || m == PlusCLI) && !x.EnvKey && !x.EveryAPI.SigningIn
}

// offer is the plan the account can buy while it has no Kando Plus, nil when there is none to show.
func (x PlusAccount) offer() *everyapi.Offer {
	if !x.Known || x.Plus.Active {
		return nil
	}
	return x.Plus.Offer
}

// plusMoney writes an amount of US dollars as the page shows it.
func plusMoney(usd float64) string { return fmt.Sprintf("$%.2f", usd) }

// plus is the 会员 page: the EveryAPI account, Kando Plus as EveryAPI last said, and, while the account has no Kando Plus and EveryAPI offers it, what it adds and what it costs, with the seller and the pages of the law. What is free stays as visible as what is bought.
type plus struct{ s screen }

// Render implements core.Node.
func (p plus) Render(cx *core.Scope) core.Node {
	a := p.s.a
	acc := live.Func(a, a.PlusAccount)
	status := core.Show{When: func() bool { x := acc(); return x.Mode != PlusOffline && x.Asks }, Then: func(cx *core.Scope) core.Node { return plusStatus(cx, a, acc) }}
	compare := core.Show{When: func() bool { x := acc(); return x.Mode != PlusOffline && x.offer() != nil }, Then: func(cx *core.Scope) core.Node { return plusCompare(cx, a, acc) }}
	return form.Page(plusAccountCard(cx, a, acc), form.Note(plusAccountNote(cx, acc), 0), status, compare, plusSwitchDialog{a})
}

// plusAccountCard is the EveryAPI account: offline, a link to 隐私; with Kando's own sign-in or none, the AI page's account row, with 充值 while EveryAPI asks for a top-up before Kando may sign in; with a key or the everyapi program, where the key comes from and its balance, with 改为在看懂内登录 unless the key is from the environment, which also shows under Kando's own sign-in while the AI service pays with a key. While the AI service is not EveryAPI a row says so, with a link to AI 服务.
func plusAccountCard(cx *core.Scope, a App, acc func() PlusAccount) core.Node {
	mode := func() PlusMode { return acc().Mode }
	offline := core.Show{When: func() bool { return mode() == PlusOffline }, Then: func(cx *core.Scope) core.Node {
		return form.Row{Title: locales.EveryAPIAccount(cx), Subtitle: locales.PlusOffline(cx), TestID: "settings-plus-offline",
			Trailing: []core.Node{form.Button{Text: locales.PlusOpenPrivacy(cx), TestID: "settings-plus-privacy", OnPress: live.Do(a, func() { a.SetSettingsSection(SectionPrivacy) })}}}
	}}
	signIn := core.Show{When: func() bool { return mode() == PlusSignIn }, Then: func(cx *core.Scope) core.Node {
		topUp := core.Show{When: func() bool { x := acc().EveryAPI; return !x.SignedIn && x.Problem == EveryAPINeedsTopUp }, Then: func(cx *core.Scope) core.Node {
			return form.Button{Text: locales.EveryAPITopUp(cx), TestID: "settings-plus-topup", OnPress: live.Do(a, a.EveryAPITopUp)}
		}}
		return everyAPIAccountRow(cx, a, func() EveryAPIAccount {
			x := acc()
			e := x.EveryAPI
			e.UrgeTopUp = x.urgeTopUp()
			return e
		}, topUp)
	}}
	key := core.Show{When: func() bool { return acc().keyed() }, Then: func(cx *core.Scope) core.Node {
		switchIn := core.Show{When: func() bool { return acc().switchable() }, Then: func(cx *core.Scope) core.Node {
			return form.Button{Text: locales.PlusSwitchToSignIn(cx), TestID: "settings-plus-switch", OnPress: live.Do(a, a.EveryAPISwitchToSignIn)}
		}}
		row := form.Row{Title: locales.EveryAPIAccount(cx), TestID: "settings-plus-key", SubtitleFunc: func() string { return plusKeyLine(cx, acc()) }, Trailing: []core.Node{switchIn}}
		// Under Kando's own sign-in, the row is the AI service's, which pays with the key.
		return core.Show{When: func() bool { return mode() == PlusSignIn }, Then: func(cx *core.Scope) core.Node {
			return core.Group([]core.Node{form.Separator(true), form.Row{Title: locales.PlusAIService(cx), TestID: "settings-plus-key", SubtitleFunc: row.SubtitleFunc, Trailing: row.Trailing}})
		}, Else: func(*core.Scope) core.Node { return row }}
	}}
	other := core.Show{When: func() bool { x := acc(); return x.Mode != PlusOffline && x.OtherService }, Then: func(cx *core.Scope) core.Node {
		return core.Group([]core.Node{form.Separator(true), form.Row{Title: locales.PlusAIService(cx), Subtitle: locales.PlusOtherService(cx), TestID: "settings-plus-other-service",
			Trailing: []core.Node{form.Button{Text: locales.PlusOpenAI(cx), TestID: "settings-plus-open-ai", OnPress: live.Do(a, func() { a.SetSettingsSection(SectionAI) })}}}})
	}}
	// The page opens with the card, whose rows name the account, 6 points lower than one that opens with a section label, as the AI page does.
	card := form.Card(offline, signIn, key, other)
	card.Style.Margin = core.Edges{Top: 6}
	return card
}

// plusKeyLine is where what pays for the AI service comes from, a key entered, the environment or the everyapi program, with its balance once EveryAPI said it.
func plusKeyLine(cx *core.Scope, x PlusAccount) string {
	balance := x.Key.Balance
	switch m := x.keyMode(); {
	case m == PlusCLI && balance != "":
		return locales.PlusUsingCLIBalance(cx, balance)
	case m == PlusCLI:
		return locales.PlusUsingCLI(cx)
	case m == PlusEnv && balance != "":
		return locales.PlusUsingEnvBalance(cx, balance)
	case m == PlusEnv:
		return locales.PlusUsingEnv(cx)
	case balance != "":
		return locales.PlusUsingKeyBalance(cx, balance)
	}
	return locales.PlusUsingKey(cx)
}

// plusSwitchDialog confirms signing in in Kando in place of the AI service's EveryAPI key or the everyapi program's sign-in, saying what that does: the API Keys saved for EveryAPI are forgotten once the sign-in is held, the key itself stays valid at EveryAPI, where it is revoked, and the sign-in takes this computer's one key. 取消 is the default, so Return changes nothing.
type plusSwitchDialog struct{ a App }

// Render implements core.Node.
func (d plusSwitchDialog) Render(cx *core.Scope) core.Node {
	a := d.a
	acc := live.Func(a, a.PlusAccount)
	yes := live.Do(a, func() { a.AnswerEveryAPISwitch(true) })
	no := live.Do(a, func() { a.AnswerEveryAPISwitch(false) })
	return core.Show{When: live.Func(a, a.EveryAPISwitching), Then: func(cx *core.Scope) core.Node {
		return ui.AlertDialog{
			TestID:    "settings-plus-switch-confirm",
			Open:      func() bool { return true },
			TitleFunc: func() string { return locales.PlusSwitchTitle(cx) },
			DescriptionFunc: func() string {
				x := acc()
				switch {
				case x.keyMode() == PlusCLI:
					return locales.PlusSwitchCLIMessage(cx)
				case x.EveryAPI.SignedIn:
					return locales.PlusSwitchSignedInMessage(cx)
				}
				return locales.PlusSwitchKeyMessage(cx)
			},
			Actions: []ui.AlertAction{
				{TextFunc: func() string { return locales.PlusSwitchCancel(cx) }, Variant: ui.ButtonSecondary, Role: core.AlertCancel, Default: true, OnPress: no, TestID: "settings-plus-switch-cancel"},
				{TextFunc: func() string { return locales.PlusSwitchContinue(cx) }, OnPress: yes, TestID: "settings-plus-switch-ok"},
			},
		}
	}}
}

// plusAccountNote is the footnote under the account: that a key or the everyapi program's sign-in, when the AI service pays with one, uses no Kando Plus allowance, and what EveryAPI records of what the account uses.
func plusAccountNote(cx *core.Scope, acc func() PlusAccount) func() string {
	return func() string {
		x := acc()
		switch {
		case x.Mode == PlusOffline:
			return ""
		case x.keyed():
			return locales.PlusKeyUsageNote(cx)
		}
		return locales.PlusUsageNote(cx)
	}
}

// plusStatus is the Kando Plus card: its state with 开通 or 管理, this period's AI allowance and the hosted storage while it is active, and when the last ask failed, when the answer shown is from, with 重试.
func plusStatus(cx *core.Scope, a App, acc func() PlusAccount) core.Node {
	statusLine := func() string {
		x := acc()
		pl := x.Plus
		switch {
		case !x.Known && x.Failed && !x.Checking:
			return locales.PlusCheckFailed(cx)
		case !x.Known:
			return locales.PlusChecking(cx)
		case pl.Active && !pl.RenewsAt.IsZero():
			return locales.PlusRenews(cx, pl.RenewsAt)
		case pl.Active && !pl.ExpiresAt.IsZero():
			return locales.PlusExpires(cx, pl.ExpiresAt)
		case pl.Active:
			return locales.PlusActive(cx)
		case x.grace() && !pl.DeleteAt.IsZero():
			return locales.PlusGrace(cx, pl.GraceUntil, pl.DeleteAt)
		case x.grace():
			return locales.PlusGraceNoDelete(cx, pl.GraceUntil)
		case x.ended():
			return locales.PlusEnded(cx)
		}
		return locales.PlusFree(cx)
	}
	purchase := core.Show{When: func() bool { o := acc().offer(); return o != nil && o.PurchaseURL != "" }, Then: func(cx *core.Scope) core.Node {
		return ui.Button{Size: ui.SizeSmall, TestID: "settings-plus-purchase", OnPress: live.Do(a, a.PlusPurchase), TextFunc: func() string {
			x := acc()
			o := x.offer()
			switch {
			case o == nil:
				return ""
			case x.grace() || x.ended():
				return locales.PlusPurchaseAgain(cx)
			case o.PriceDisplay != "":
				return locales.PlusPurchasePrice(cx, o.PriceDisplay, o.BillingPeriod)
			}
			return locales.PlusPurchase(cx)
		}}
	}}
	manage := core.Show{When: func() bool { x := acc(); return x.active() && x.Plus.ManageURL != "" }, Then: func(cx *core.Scope) core.Node {
		return form.Button{Text: locales.PlusManage(cx), TestID: "settings-plus-manage", OnPress: live.Do(a, a.PlusManage)}
	}}
	retry := core.Show{When: func() bool { x := acc(); return x.Failed && !x.Checking }, Then: func(cx *core.Scope) core.Node {
		return form.Button{Text: locales.PlusRetry(cx), TestID: "settings-plus-retry", OnPress: live.Do(a, a.PlusRetry)}
	}}
	allowance := core.Show{When: func() bool { return acc().active() }, Then: func(cx *core.Scope) core.Node {
		return core.Group([]core.Node{form.Separator(true), plusAllowanceRow(cx, acc)})
	}}
	relay := core.Show{When: func() bool { x := acc(); return (x.active() || x.grace()) && x.Plus.Relay.QuotaBytes > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.Group([]core.Node{form.Separator(true), form.Row{Title: locales.PlusRelay(cx), TestID: "settings-plus-relay", SubtitleFunc: func() string {
			r := acc().Plus.Relay
			if acc().Plus.RelayFull() {
				return locales.PlusRelayFull(cx)
			}
			return locales.PlusRelayUsed(cx, byteSize(r.UsedBytes), byteSize(r.QuotaBytes))
		}}})
	}}
	stale := core.Show{When: func() bool { x := acc(); return x.Known && x.Failed && !x.CheckedAt.IsZero() }, Then: func(cx *core.Scope) core.Node {
		return form.Note(func() string { return locales.PlusStale(cx, acc().CheckedAt) }, 0)
	}}
	card := form.Card(
		form.Row{Title: locales.PlusName(cx), SubtitleFunc: statusLine, TestID: "settings-plus-status", Trailing: []core.Node{retry, manage, purchase}},
		allowance,
		relay,
	)
	// Its first row is titled Kando Plus, so the card goes without a label above it.
	card.Style.Margin = core.Edges{Top: 12}
	return core.Group([]core.Node{card, stale})
}

// plusAllowanceRow is this period's AI allowance: how much of it is used, of which part rolled over from the last period, with a bar; that it is used up, in the accent, until it resets, as AI is paid from the wallet until then; or that there is no limit.
func plusAllowanceRow(cx *core.Scope, acc func() PlusAccount) core.Node {
	allowance := func() everyapi.Allowance { return acc().Plus.AIAllowance }
	line := func() string {
		x := acc()
		al := x.Plus.AIAllowance
		switch {
		case al.Unlimited():
			return locales.PlusAllowanceUnlimited(cx)
		case al.Exhausted() && !x.Plus.RenewsAt.IsZero():
			return locales.PlusAllowanceExhausted(cx, x.Plus.RenewsAt)
		case al.Exhausted():
			return locales.PlusAllowanceExhaustedUndated(cx)
		case al.Rollover > 0:
			return locales.PlusAllowanceUsedRollover(cx, plusMoney(al.USD(al.Used)), plusMoney(al.USD(al.Total)), plusMoney(al.USD(al.Rollover)))
		}
		return locales.PlusAllowanceUsed(cx, plusMoney(al.USD(al.Used)), plusMoney(al.USD(al.Total)))
	}
	bar := core.Show{When: func() bool { return !allowance().Unlimited() }, Then: func(cx *core.Scope) core.Node {
		k := theme.Of(cx)
		fill := core.View{TestID: "settings-plus-allowance-fill", Style: core.Style{Height: core.Pct(100)}, StyleFunc: func() core.Style {
			al := allowance()
			share := float32(1)
			if al.Total > 0 && al.Used < al.Total {
				share = float32(al.Used) / float32(al.Total)
			}
			color := theme.Accent
			if al.Exhausted() {
				color = theme.StatusWarn
			}
			return core.Style{Width: core.Pct(share * 100), Background: color}
		}}
		return core.View{TestID: "settings-plus-allowance-bar", Role: core.RoleImage, LabelFunc: line,
			Style: core.Style{Width: core.Pt(140), Height: core.Pt(8), CornerRadius: 4, Overflow: core.Hidden, FlexShrink: core.NoShrink}, StyleFunc: ui.Filled(func() core.Color { return k.Shade(0.08) }),
			Children: []core.Node{fill}}
	}}
	return form.Row{Title: locales.PlusAllowance(cx), SubtitleFunc: line, TestID: "settings-plus-allowance", Trailing: []core.Node{bar}}
}

// plusCompare is what Kando Plus adds and what it costs, as EveryAPI offers it to this account: its AI allowance, its hosted storage and its price, with taxes as EveryAPI says, that everything else stays free, and who sells it, how it renews and the pages of the law.
func plusCompare(cx *core.Scope, a App, acc func() PlusAccount) core.Node {
	offer := func() everyapi.Offer {
		if o := acc().offer(); o != nil {
			return *o
		}
		return everyapi.Offer{}
	}
	value := func(text func() string, id string) []core.Node {
		return []core.Node{core.Func(func(cx *core.Scope) core.Node {
			return core.Text{TestID: id, ContentFunc: text, MaxLines: 1, Style: core.Style{FontSize: 13, LineHeight: 18}, StyleFunc: ui.Colored(ui.ColorsOf(cx).Text)}
		})}
	}
	dash := func(s string) string {
		if s == "" {
			return "—"
		}
		return s
	}
	allowance := func() string {
		o := offer()
		if o.AllowanceUSD == nil {
			return dash("")
		}
		return locales.PlusPerPeriod(cx, plusMoney(*o.AllowanceUSD), o.BillingPeriod)
	}
	relay := func() string {
		if q := offer().RelayQuotaBytes; q > 0 {
			return byteSize(q)
		}
		return dash("")
	}
	price := func() string {
		o := offer()
		switch {
		case o.PriceDisplay == "":
			return dash("")
		case o.TaxIncluded != nil && *o.TaxIncluded:
			return locales.PlusPriceTaxIncluded(cx, locales.PlusPerPeriod(cx, o.PriceDisplay, o.BillingPeriod))
		}
		return locales.PlusPerPeriod(cx, o.PriceDisplay, o.BillingPeriod)
	}
	link := func(text string, which PlusLink, url func(everyapi.Offer) string, id string) core.Node {
		return core.Show{When: func() bool { return url(offer()) != "" }, Then: func(*core.Scope) core.Node {
			return ui.Button{Text: text, Variant: ui.ButtonGhost, Size: ui.SizeSmall, TestID: id, OnPress: live.Do(a, func() { a.PlusOpenLink(which) })}
		}}
	}
	legal := form.Row{Title: locales.PlusLegal(cx), TestID: "settings-plus-legal",
		SubtitleFunc: func() string {
			o := offer()
			if o.LegalSeller == "" {
				return locales.PlusRenewal(cx, o.BillingPeriod)
			}
			return locales.PlusSoldByRenewal(cx, o.LegalSeller, o.BillingPeriod)
		},
		Trailing: []core.Node{
			link(locales.PlusTerms(cx), PlusTerms, func(o everyapi.Offer) string { return o.TermsURL }, "settings-plus-terms"),
			link(locales.PlusTokushoho(cx), PlusTokushoho, func(o everyapi.Offer) string { return o.TokushohoURL }, "settings-plus-tokushoho"),
			link(locales.PlusRefund(cx), PlusRefund, func(o everyapi.Offer) string { return o.RefundURL }, "settings-plus-refund"),
		}}
	card := form.Card(
		form.Row{Title: locales.PlusCompareAI(cx), TestID: "settings-plus-compare-ai", Trailing: value(allowance, "settings-plus-compare-ai-value")},
		form.Separator(true),
		form.Row{Title: locales.PlusCompareRelay(cx), TestID: "settings-plus-compare-relay", Trailing: value(relay, "settings-plus-compare-relay-value")},
		form.Separator(true),
		form.Row{Title: locales.PlusComparePrice(cx), TestID: "settings-plus-compare-price", Trailing: value(price, "settings-plus-compare-price-value")},
		form.Separator(true),
		legal,
	)
	return core.Group([]core.Node{form.Label(locales.PlusCompare(cx), 12), card, form.Note(func() string { return locales.PlusFreeNote(cx) }, 0)})
}

// plusSummaryRow is the AI page's line about Kando Plus, under the EveryAPI account, once EveryAPI said whether the account has it and while the AI service pays with Kando's own sign-in, which uses the allowance: active with what is left of this period's allowance, or not subscribed; 详情 opens 会员.
func plusSummaryRow(cx *core.Scope, a App) core.Node {
	acc := live.Func(a, a.PlusAccount)
	line := func() string {
		x := acc()
		al := x.Plus.AIAllowance
		switch {
		case !x.active():
			return locales.PlusAISummaryFree(cx)
		case al.Unlimited():
			return locales.PlusAISummaryUnlimited(cx)
		case al.Exhausted():
			return locales.PlusAISummaryExhausted(cx)
		}
		return locales.PlusAISummaryLeft(cx, plusMoney(al.USD(al.Total-al.Used)))
	}
	return form.Row{Title: locales.PlusName(cx), SubtitleFunc: line, TestID: "settings-llm-plus",
		Trailing: []core.Node{form.Button{Text: locales.PlusAIDetails(cx), TestID: "settings-llm-plus-open", OnPress: live.Do(a, func() { a.SetSettingsSection(SectionPlus) })}}}
}
