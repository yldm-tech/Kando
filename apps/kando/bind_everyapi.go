package main

import "kando/apps/kando/settings"

// The EveryAPI sign-in as Settings › AI 服务 and the first-run guide read and use it (settings.App, onboarding.App), and Settings › 会员's question about signing in in Kando in place of a key (state_everyapi_key.go).

func (a *app) EveryAPIAccount() settings.EveryAPIAccount { return a.everyapiAccount() }
func (a *app) EveryAPISignIn()                           { a.everyapiSignIn() }
func (a *app) EveryAPIUseCode()                          { a.everyapiUseCode() }
func (a *app) EveryAPICancelSignIn()                     { a.everyapiCancelSignIn() }
func (a *app) EveryAPISignOut()                          { a.everyapiSignOut() }
func (a *app) EveryAPITopUp()                            { a.everyapiTopUp() }
func (a *app) EveryAPISwitching() bool                   { return a.everyapi.switchAsking }
func (a *app) EveryAPISwitchToSignIn()                   { a.everyapiSwitchToSignIn() }
func (a *app) AnswerEveryAPISwitch(yes bool)             { a.everyapiAnswerSwitch(yes) }
