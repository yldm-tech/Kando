package main

import (
	"kando/apps/kando/settings"

	"github.com/nsgo-dev/nsgo/core"
)

// Settings › 会员's reads and actions (settings.App), from state_plus_page.go. The page reads them in its bindings and calls the actions from its handlers, which tell the revision, so none of them calls Changed itself.

func (a *app) PlusAccount() settings.PlusAccount { return a.plusAccount() }
func (a *app) PlusSubscribe()                    { a.plusSubscribe() }
func (a *app) PlusBuyLifetime()                  { a.plusBuyLifetime() }
func (a *app) PlusManage()                       { a.plusManage() }
func (a *app) PlusPay()                          { a.plusPay() }
func (a *app) PlusRetry()                        { a.plusRetry() }

func (a *app) PlusCheckout() (string, bool)                     { return a.plus.checkout, a.plus.checkoutFailed }
func (a *app) PlusCheckoutNavigated(nav core.WebNavigation)     { a.plusCheckoutNavigated(nav) }
func (a *app) PlusCheckoutOpenWindow(req core.WebWindowRequest) { a.plusCheckoutOpenWindow(req) }
func (a *app) PlusCheckoutFailed(err error)                     { a.plusCheckoutFailed(err) }
func (a *app) PlusCheckoutClose()                               { a.plusCheckoutClose() }
func (a *app) PlusCheckoutInBrowser()                           { a.plusCheckoutInBrowser() }
