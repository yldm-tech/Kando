package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	"kando/apps/kando/everyapi"
	"kando/apps/kando/settings"
	"kando/packages/media"
)

// What pays for the AI service while it is EveryAPI (settings.KeyMode): Kando's own sign-in, an API Key entered on the AI page, a key from the environment, or the everyapi program's sign-in. The AI page shows a key's or the program's account by its balance alone, which is asked with that credential at EveryAPI's own servers (everyapiServiceAPI), as Settings › AI 服务 opens and again as the AI service changes while it shows. The AI page offers to sign in in Kando instead (改为在看懂内登录): it asks first, then signs in, and only once the sign-in is held forgets the API Keys saved for EveryAPI, so a sign-in that fails or is stopped changes nothing, and a key typed before never stands in front of the sign-in that took this computer's one key. Nothing is offered while the environment names a key, as Kando cannot forget it and it would come back in front of the sign-in.

// everyapiServiceAPI is EveryAPI's API the AI service's EveryAPI key is asked with: the AI service is EveryAPI only at EveryAPI's own servers (media.EveryAPIBaseURL), which issued that key, so it goes there whatever API Kando's own sign-in is configured for. Tests point it at a fake EveryAPI.
var everyapiServiceAPI = everyapi.DefaultAPIBase

// everyapiPreset is EveryAPI's preset id (settings.Presets), under which settings.json keeps its key while another AI service is in use (savedLLM.LLMServices).
const everyapiPreset = "everyapi"

// everyapiKeySummary is the balance of the account a key or the everyapi program's sign-in pays for the AI service with, as EveryAPI last said: sum once have, for the credential with; loading while it is asked, err why the last ask failed; gen numbers the asks, so an answer about a credential no longer held is dropped.
type everyapiKeySummary struct {
	sum     everyapi.Summary
	have    bool
	loading bool
	err     error
	gen     int
	with    everyapiKeyCred
}

// everyapiKeyCred is the credential a balance was asked with: the key, or "" with the everyapi program's sign-in as its source. It is compared in memory only, never saved or logged.
type everyapiKeyCred struct {
	key    string
	source media.CredentialSource
}

// everyapiKeyMode is what pays for the AI service while it is EveryAPI: its key, from the environment or the AI page, before any sign-in (media.Tools.UseEveryAPICLI); without a key, the everyapi program's sign-in while Kando holds none and the last check of it did not fail; Kando's own sign-in, held or not, otherwise, and for any other AI service. UI thread only.
func (a *app) everyapiKeyMode() settings.KeyMode {
	tools, ok := a.pipeline.(media.Tools)
	t := tools.Translator
	switch {
	case !ok || t.BaseURL != media.EveryAPIBaseURL:
		return settings.KeyModeLogin
	case t.APIKey != "" && everyapi.EnvKey(t.APIKey):
		return settings.KeyModeEnv
	case t.APIKey != "":
		return settings.KeyModeKey
	case t.CredentialSource == media.CredentialCLI && a.signInFailed(t) == nil:
		return settings.KeyModeCLI
	}
	return settings.KeyModeLogin
}

// everyapiKeyCredNow is the credential that pays for the AI service now, for a key or the everyapi program's sign-in. UI thread only.
func (a *app) everyapiKeyCredNow() everyapiKeyCred {
	tools, _ := a.pipeline.(media.Tools)
	return everyapiKeyCred{key: tools.Translator.APIKey, source: tools.Translator.CredentialSource}
}

// everyapiKeyAccount is the account of mode, a key or the everyapi program's sign-in, as the AI page shows it: its name and balance once EveryAPI said them for the credential held now.
func (a *app) everyapiKeyAccount(mode settings.KeyMode) settings.EveryAPIAccount {
	k := &a.everyapi.keySum
	e := &a.everyapi
	acc := settings.EveryAPIAccount{Shown: true, KeyMode: mode, Offline: a.privacy.offline, Name: "EveryAPI", Loading: k.loading,
		Switchable: a.everyapiSwitchable(), SignInHeld: e.cred != nil && e.loaded && !e.missing}
	if k.with != a.everyapiKeyCredNow() || a.privacy.offline {
		return acc
	}
	if k.have {
		acc.Balance, acc.Low = everyapiMoney(k.sum), k.sum.Low()
		if k.sum.Name != "" {
			acc.Name = k.sum.Name
		}
	}
	acc.BalanceFailed = !k.loading && k.err != nil && !k.have
	return acc
}

// everyapiKeyShown reports whether the page that shows the key's account is open: Settings › AI 服务.
func (a *app) everyapiKeyShown() bool { return a.everyapi.pageOpen }

// everyapiKeyFollow asks for the key's account again as the AI service's settings were applied while a page that shows it is open, so another key shows its own balance. One ask runs at a time; one that lands about a credential no longer held asks again (everyapiKeyLanded).
func (a *app) everyapiKeyFollow() {
	if a.everyapiKeyShown() {
		a.everyapiRefreshKey()
	}
}

// everyapiRefreshKey asks EveryAPI's own servers, off the engine's goroutine, what the account of the key or the everyapi program's sign-in that pays for the AI service has, unless Kando's own sign-in pays, offline mode is on, or it is asked already. The program's key EveryAPI refuses is asked anew once, as a request's is.
func (a *app) everyapiRefreshKey() {
	k := &a.everyapi.keySum
	if a.everyapiKeyMode() == settings.KeyModeLogin || k.loading || a.privacy.offline {
		return
	}
	tools, _ := a.pipeline.(media.Tools)
	t := tools.Translator
	k.gen++
	gen, with := k.gen, a.everyapiKeyCredNow()
	k.loading = true
	cfg, update, net := a.everyapi.cfg, a.update, a.privacyContext()
	cfg.APIBase = everyapiServiceAPI
	key, credential := t.APIKey, t.Credential
	go func() {
		ctx, cancel := context.WithTimeout(net, 20*time.Second)
		defer cancel()
		var s everyapi.Summary
		var err error
		for renew := range 2 {
			use := key
			if use == "" {
				var endpoint media.Endpoint
				if credential == nil {
					err = everyapi.ErrNoKey
					break
				}
				if endpoint, err = credential(ctx, renew == 1); err != nil {
					break
				}
				use = endpoint.APIKey
			}
			s, err = everyapi.FetchSummary(ctx, cfg, use)
			if !errors.Is(err, everyapi.ErrSignedOut) || key != "" {
				break
			}
		}
		update(func() { a.everyapiKeyLanded(gen, with, s, err) })
	}()
}

// everyapiKeyLanded keeps what the ask gen found about with, and asks again when the credential changed meanwhile while a page that shows it is open.
func (a *app) everyapiKeyLanded(gen int, with everyapiKeyCred, s everyapi.Summary, err error) {
	k := &a.everyapi.keySum
	if gen != k.gen {
		return
	}
	k.loading = false
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			log.Printf("everyapi: asking what the AI service's key's account has failed: %v", err)
		}
		if k.with != with {
			k.sum, k.have = everyapi.Summary{}, false
		}
		k.err, k.with = err, with
	} else {
		k.sum, k.have, k.err, k.with = s, true, nil, with
	}
	if with != a.everyapiKeyCredNow() {
		a.everyapiKeyFollow()
	}
}

// everyapiSwitchable reports whether the AI page may offer to sign in in Kando in place of what pays for the AI service: an API Key entered on the AI page or the everyapi program's sign-in, not in offline mode, not while a sign-in is under way, and not while the environment names an EveryAPI key (KANDO_LLM_API_KEY or EVERYAPI_API_KEY), which Kando cannot forget and which would come back in front of the sign-in, now or at the next start (restoreLLM). UI thread only.
func (a *app) everyapiSwitchable() bool {
	mode := a.everyapiKeyMode()
	return (mode == settings.KeyModeKey || mode == settings.KeyModeCLI) && !a.privacy.offline && !a.everyapi.signingIn && !everyapiEnvKeySet()
}

// everyapiEnvKeySet reports whether the environment names a key the AI service's EveryAPI would use: KANDO_LLM_API_KEY or EVERYAPI_API_KEY.
func everyapiEnvKeySet() bool {
	return os.Getenv("KANDO_LLM_API_KEY") != "" || os.Getenv("EVERYAPI_API_KEY") != ""
}

// everyapiSwitchToSignIn has the AI page ask to confirm signing in in Kando in place of an API Key or the everyapi program's sign-in, holding the window's modal flag until it is answered, unless the switch is not offered now (everyapiSwitchable).
func (a *app) everyapiSwitchToSignIn() {
	e := &a.everyapi
	if !a.everyapiSwitchable() {
		return
	}
	e.switchAsking = true
	if e.switchRelease == nil {
		e.switchRelease = a.holdModal()
	}
}

// everyapiCloseSwitch closes the question and gives back its modal flag.
func (a *app) everyapiCloseSwitch() {
	e := &a.everyapi
	e.switchAsking = false
	if e.switchRelease != nil {
		e.switchRelease()
		e.switchRelease = nil
	}
}

// everyapiAnswerSwitch closes the question; yes signs in, while the switch is still offered, and the sign-in forgets the API Keys saved for EveryAPI once it is held (everyapiSignedIn). Kando holding its sign-in already forgets them now.
func (a *app) everyapiAnswerSwitch(yes bool) {
	e := &a.everyapi
	if !e.switchAsking {
		return
	}
	a.everyapiCloseSwitch()
	if !yes || !a.everyapiSwitchable() {
		return
	}
	if e.cred != nil && e.loaded && !e.missing {
		a.everyapiForgetKeys()
		if err := a.saveSettings(); err != nil {
			a.saveErr = a.messages().SettingsAISaveFailed(err.Error())
		}
		a.areasLLMChanged()
		return
	}
	a.everyapiSignIn()
	e.switchPending = e.signingIn
}

// everyapiForgetKeys forgets the API Keys saved for EveryAPI: the one EveryAPI uses now, and the one settings.json keeps under EveryAPI's id for when it is chosen again. The AI service then pays with Kando's own sign-in; the switch is never offered while the environment names a key (everyapiSwitchable), so none comes back in front of it. It neither saves nor tells the areas; the caller does both.
func (a *app) everyapiForgetKeys() {
	if s, ok := a.prefs.llmServices[everyapiPreset]; ok && s.APIKey != "" {
		s.APIKey = ""
		a.prefs.llmServices[everyapiPreset] = s
	}
	tools, ok := a.pipeline.(media.Tools)
	if !ok || tools.Translator.BaseURL != media.EveryAPIBaseURL || tools.Translator.APIKey == "" || everyapi.EnvKey(tools.Translator.APIKey) {
		return
	}
	a.llmForgetTest()
	a.prefs.llmEdited = time.Now()
	tools.Translator.APIKey = ""
	a.syncLLM(tools.UseEveryAPICLI())
}
