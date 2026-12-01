package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"time"

	"kando/apps/kando/cloud"
	"kando/apps/kando/locales"
	"kando/apps/kando/phonesync"
	"kando/apps/kando/relayhost"
	"kando/apps/kando/settings"
)

// 看懂托管 (relayhost/): with Kando Plus, the storage relay goes through Kando Hosted, Kando Cloud's storage, rather than the bucket of 账号与上传, its 看懂托管 switch on the 手机同步 page (settings.json's phoneRelayHosted) chosen. It asks Kando Cloud for keys to that storage with the Kando account's sign-in (state_kandoaccount.go). Whether the account has Plus is the app's shared answer (state_plus.go): the switch turns on only while plusUsable, so it stays off while the last ask failed. Kando Cloud decides everything: whether the account has Plus, the 7-day grace after it ends, the quota. Kando follows what it says: a full storage has the films go as subtitles only until there is room again (phoneHostFull), and writes stopped, once Plus and its grace ended, have the relay go back to the bucket of 账号与上传, or to the local network alone, until Plus is active again; nothing in the hosted storage is deleted.
//
// Kando Cloud does not hand out keys to Kando Hosted yet (POST /v1/hosted/credentials is still to be built), so 看懂托管 is not offered (phoneHostOffered): its switch says so and does not turn on, and a relay saved with it on runs in the bucket of 账号与上传 until it is.

// phoneHostOffered is whether Kando Cloud hands out keys to Kando Hosted, so 看懂托管 may be turned on. It does not yet; the tests of 看懂托管 turn it on against a fake Kando Cloud that does.
var phoneHostOffered = false

// phoneHostPoll is how often the relay polls the hosted bucket (relayhost.Poll). Tests shorten it.
var phoneHostPoll = relayhost.Poll

// phoneHost is 看懂托管 as the app keeps it.
type phoneHost struct {
	// on is 看懂托管 chosen, which settings.json keeps.
	on bool
	// lapsed is Kando Cloud having stopped the account's writes, as once Kando Plus and the grace after it ended: the relay went back to the bucket of 账号与上传 until Plus is active again.
	lapsed bool
	// shown is the page showing at the last afterChange, so Plus is checked as the page opens; plusSeen the last of Kando Plus's answers (plusState.gen) the relay followed, so Plus active again after it lapsed has the relay go back to 看懂托管 once for each answer.
	shown    bool
	plusSeen int
	// cred is the Kando account the hosted bucket made its last asks with.
	cred *kandoCred
	// state is what the hosted bucket of the running relay last found asking for its key, known once it asked.
	state      relayhost.State
	stateKnown bool
}

// savedPhoneRelayHost is 看懂托管's part of settings.json.
type savedPhoneRelayHost struct {
	PhoneRelayHosted bool `json:"phoneRelayHosted,omitempty"`
}

func (s *savedPhoneRelayHost) clean() {}

// phoneHostHooks saves and takes back the switch, and checks Plus as the 手机同步 page opens.
func (a *app) phoneHostHooks() areaHooks {
	return areaHooks{
		save: func(saved *savedSettings) {
			saved.savedPhoneRelayHost = savedPhoneRelayHost{PhoneRelayHosted: a.phone.host.on}
		},
		restore: func(saved savedSettings) {
			a.phone.host.on = saved.PhoneRelayHosted
		},
		afterChange: a.phoneHostFollow,
	}
}

// phoneHostInUse reports whether the relay goes through 看懂托管 now: offered, chosen, and its writes not stopped.
func (a *app) phoneHostInUse() bool {
	return phoneHostOffered && a.phone.host.on && !a.phone.host.lapsed
}

// phoneHostFull reports whether the hosted storage the relay runs in is full, so the films go as subtitles only.
func (a *app) phoneHostFull() bool { return a.phoneHostInUse() && a.phone.host.state.Full }

// phoneHostClient asks Kando Cloud with the Kando account's access token, renewed once after Kando Cloud refused it; no account is relayhost.ErrNoKey. UI thread only; what it returns is safe on any goroutine.
func (a *app) phoneHostClient() *relayhost.Client {
	cred, base := a.kando.cred, a.kando.cfg.Base
	return &relayhost.Client{Base: base, Key: func(ctx context.Context, renew bool) (string, error) {
		if cred == nil {
			return "", relayhost.ErrNoKey
		}
		session, err := cred.wait(ctx)
		if err != nil {
			return "", errors.Join(relayhost.ErrNoKey, err)
		}
		rejected := ""
		if renew {
			rejected = session.Tokens().Access
		}
		access, err := session.Access(ctx, rejected)
		if err != nil {
			return "", errors.Join(relayhost.ErrNoKey, err)
		}
		return access, nil
	}}
}

// phoneHostBucket is the hosted bucket of the start numbered gen, which tells the app what Kando Cloud says as it renews its key.
func (a *app) phoneHostBucket(gen int) *relayhost.Bucket {
	a.phone.host.cred = a.kando.cred
	return relayhost.NewBucket(a.phoneHostClient(), nil, a.phoneHostTold(gen))
}

// phoneHostTold is what the hosted bucket of the start numbered gen tells, on its own goroutine, posted to the app when it says something else than the time before. Writes stopped, or Kando Cloud saying the account has no Plus, has the relay go back to the bucket of 账号与上传 (phoneRelayFollow restarts it); the storage full, or no more, has the films go with their videos or without at once.
func (a *app) phoneHostTold(gen int) func(relayhost.State) {
	update := a.update
	told, last := false, ""
	return func(s relayhost.State) {
		text := strconv.FormatInt(s.Quota, 10) + "/" + strconv.FormatInt(s.Used, 10) + "/" + strconv.FormatBool(s.Writes) + "/" + strconv.FormatBool(s.Full)
		if s.Err != nil {
			text += "/" + s.Err.Error()
		}
		if told && text == last {
			return
		}
		told, last = true, text
		update(func() {
			if gen != a.phone.gen {
				return
			}
			videos := a.phoneFilmsVideos()
			a.phone.host.state, a.phone.host.stateKnown = s, true
			if errors.Is(s.Err, relayhost.ErrPlusRequired) || (s.Err == nil && !s.Writes) {
				log.Printf("phonesync: relay: Kando Plus ended; the hosted relay takes no more writes")
				a.phone.host.lapsed = true
			}
			if s.Full && !a.phone.host.lapsed {
				log.Printf("phonesync: relay: the hosted storage is full; the films go as subtitles only")
			}
			if srv := a.phone.server; srv != nil && videos != a.phoneFilmsVideos() {
				srv.SetFilms(a.phoneFilmsVideos(), a.phoneFilmsCleanAfter())
			}
		})
	}
}

// phoneHostSet chooses 看懂托管 (on), which only Kando Plus turns on, and only once it is offered, or the bucket of 账号与上传, and saves that. While the relay runs, it moves there as 换一个存储 does (phoneRelayMove), handing the phones over so those away from this network follow; with nowhere to hand them over to, as the bucket of 账号与上传 not set up, Phone Sync just starts again with the relay where it now goes.
func (a *app) phoneHostSet(on bool) {
	h := &a.phone.host
	if on == h.on || (on && (!a.plusUsable() || !phoneHostOffered)) || a.phone.films.moving {
		return
	}
	use := func() {
		h := &a.phone.host
		h.on, h.lapsed = on, false
		h.state, h.stateKnown = relayhost.State{}, false
	}
	if on == a.phoneHostInUse() {
		// Turned off after its Plus ended: the relay already went back.
		use()
		a.Save()
		return
	}
	from := a.storageKind()
	if a.phoneHostInUse() {
		from = phoneHostKind
	}
	switch {
	case a.phone.server == nil || a.phone.relaySig == "":
	case on:
		b := a.phoneHostBucket(a.phone.gen)
		a.phoneRelayMove(phoneHostKind, from, b, b.LinksUntil, nil, use)
		return
	case storeReady(a.currentStore()):
		bucket, err := cloud.OpenBucket(a.currentStore())
		a.phoneRelayMove(a.storageKind(), from, phonesync.RelayBucket(bucket), nil, err, use)
		return
	}
	use()
	a.Save()
	a.phoneRelayRestart()
}

// phoneHostSubscribe opens Settings › 会员, where Kando Plus is bought. The 手机同步 page checks Plus again as it opens next.
func (a *app) phoneHostSubscribe() {
	a.OpenSettings(settings.SectionPlus)
	a.phone.host.shown = false
}

// phoneHostFollow checks Plus (plusCheck) as the 手机同步 page opens with the relay on, or the relay is turned on there, as 看懂托管 shows then, off the UI thread, unless 离线模式 is on; the check's answer changes what the page reads when it lands. Each answer of Kando Plus, whoever asked for it, that says Plus is active again after it lapsed has the relay go back to 看懂托管 (phoneHostResume), once for that answer, and then reports a change.
func (a *app) phoneHostFollow() bool {
	h := &a.phone.host
	showing := a.phone.relay && a.prefs.open && a.SettingsSection() == settings.SectionPhone
	if showing != h.shown {
		h.shown = showing
		if showing {
			a.plusCheck()
		}
	}
	if h.plusSeen == a.plus.gen {
		return false
	}
	h.plusSeen = a.plus.gen
	if !h.lapsed || !a.plusUsable() || !phoneHostOffered {
		return false
	}
	a.phoneHostResume()
	return true
}

// phoneHostResume has the relay go back to 看懂托管 once Plus is active again after it lapsed. With the relay running in the bucket of 账号与上传, which still takes writes, it moves there as the switch does (phoneRelayMove), so the phones away from this network follow; a move that fails leaves it where it is, and the next check tries again. With the relay nowhere, as with no bucket of 账号与上传 set up, Phone Sync just starts again there (phoneRelayFollow). While another move hands the phones over, it waits for the next check rather than cutting that move short.
func (a *app) phoneHostResume() {
	if a.phone.films.moving {
		return
	}
	resume := func() {
		h := &a.phone.host
		h.lapsed = false
		h.state, h.stateKnown = relayhost.State{}, false
	}
	if a.phone.server == nil || a.phone.relaySig == "" {
		resume()
		return
	}
	b := a.phoneHostBucket(a.phone.gen)
	a.phoneRelayMove(phoneHostKind, a.storageKind(), b, b.LinksUntil, nil, resume)
}

// phoneHostStatus adds 看懂托管 to the relay as the 手机同步 page shows it, in m's language.
func (a *app) phoneHostStatus(m locales.Messages, r *settings.PhoneRelay) {
	h := a.phone.host
	// A key Kando Cloud gave with writes is Plus too, or its grace, before the page checked.
	r.Hosted, r.HostedLapsed, r.HostedUnavailable = h.on, h.on && h.lapsed, !phoneHostOffered
	r.Plus = a.plusUsable() || (h.on && !h.lapsed && h.stateKnown && h.state.Err == nil && h.state.Writes)
	if a.plusFresh() {
		r.HostedQuota, r.HostedUsed = a.plus.plus.Hosted.QuotaBytes, a.plus.plus.Hosted.UsedBytes
	}
	if h.stateKnown && h.state.Quota > 0 {
		r.HostedQuota, r.HostedUsed = h.state.Quota, h.state.Used
	}
	if !a.phoneHostInUse() {
		return
	}
	r.Store = m.SettingsPhoneRelayHosted()
	r.HostedFull = h.state.Full
}

// phoneHostFailure says why the hosted relay failed, in m's language, without Kando Cloud's own words.
func phoneHostFailure(m locales.Messages, err error) string {
	switch {
	case errors.Is(err, relayhost.ErrQuotaExceeded):
		return m.SettingsPhoneRelayHostedFull()
	case errors.Is(err, relayhost.ErrNoKey), errors.Is(err, relayhost.ErrUnauthorized):
		return m.SettingsPhoneRelayHostedSignIn()
	case errors.Is(err, relayhost.ErrPlusRequired), errors.Is(err, relayhost.ErrWritesStopped):
		return m.SettingsPhoneRelayHostedLapsed()
	}
	switch cloud.Diagnose(err).Reason {
	case cloud.ReasonStalled, cloud.ReasonOffline, cloud.ReasonUnreachable:
		return uploadFailure(m, err, cloud.Store{})
	}
	return m.SettingsPhoneRelayHostedUnavailable()
}

// phoneRelayHosted is the hosted bucket of the start numbered gen as Phone Sync takes it: the bucket, how often to poll it and when the links signed now lapse.
func (a *app) phoneRelayHosted(gen int) (phonesync.Bucket, time.Duration, func(context.Context) (time.Time, error)) {
	b := a.phoneHostBucket(gen)
	return b, phoneHostPoll, b.LinksUntil
}
