package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	gosync "sync"
	"testing"
	"time"

	"kando/apps/kando/feedback"
	"kando/apps/kando/kandocloud"
	"kando/apps/kando/kandocloud/kandocloudtest"
	"kando/apps/kando/locales/testlocale"
	"kando/apps/kando/relayhost"
	"kando/apps/kando/settings"
	psync "kando/packages/sync"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// hostedFake is Kando Cloud's side of 看懂托管 in the test: a fake Kando Cloud (cloud) that also hands out keys to Kando Hosted at POST /v1/hosted/credentials, as kando-cloud's design names it, to a signed-in account, and the hosted bucket, path style, which takes only the session tokens Kando Cloud gave and only keys under the account's folder "acct/". plus is the account's Kando Plus, full its storage full, refuse the error code Kando Cloud answers a request for a key with, "" for none, and down the status GET /v1/me/plus fails with, 0 for none. deletes counts what was deleted from the bucket.
type hostedFake struct {
	cloud *kandocloudtest.Server
	s3    *httptest.Server

	mu      gosync.Mutex
	plus    bool
	full    bool
	refuse  string
	down    int
	fetches int
	tokens  map[string]bool
	objects map[string][]byte
	deletes int
}

func newHostedFake(t *testing.T) *hostedFake {
	t.Helper()
	f := &hostedFake{tokens: map[string]bool{}, objects: map[string][]byte{}}
	f.s3 = httptest.NewServer(http.HandlerFunc(f.serveS3))
	t.Cleanup(f.s3.Close)
	f.cloud = kandocloudtest.New(t)
	f.cloud.Handle("POST /v1/hosted/credentials", f.serveCredentials)
	f.set(func() {})
	return f
}

// set changes the fake with fn, and has GET /v1/me/plus answer as it says.
func (f *hostedFake) set(fn func()) {
	f.mu.Lock()
	fn()
	quota, used := f.usage()
	plus, _ := json.Marshal(map[string]any{"active": f.plus, "plan_name": "Kando Plus", "allowance": map[string]any{"total_usd": 5, "used_usd": 0},
		"hosted": map[string]any{"quota_bytes": quota, "used_bytes": used}, "manage_url": nil, "pay_url": nil, "subscription_status": nil})
	down := f.down
	f.mu.Unlock()
	f.cloud.SetPlus(string(plus))
	f.cloud.Fail("/v1/me/plus", down)
}

// usage is the account's quota and use of Kando Hosted. Call it with mu held.
func (f *hostedFake) usage() (quota, used int64) {
	quota, used = 50<<30, 1200<<20
	if f.full {
		used = quota
	}
	return quota, used
}

func (f *hostedFake) serveCredentials(w http.ResponseWriter, r *http.Request) {
	if !f.cloud.Bearer(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refuse != "" {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(w, `{"error":{"code":%q,"message":"Subscribe at https://kando.yldm.ai/account/ for $4.99"}}`, f.refuse)
		return
	}
	quota, used := f.usage()
	f.fetches++
	token := fmt.Sprintf("tok-%d", f.fetches)
	f.tokens[token] = true
	_ = json.NewEncoder(w).Encode(map[string]any{"endpoint": f.s3.URL, "region": "auto", "bucket": "kando-hosted", "prefix": "acct/",
		"access_key_id": "AKHOSTED", "secret_access_key": "hosted-secret", "session_token": token, "expires_at": time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339),
		"quota_bytes": quota, "used_bytes": used, "write_allowed": true})
}

func (f *hostedFake) serveS3(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	token := r.Header.Get("X-Amz-Security-Token")
	if r.URL.Query().Get("X-Amz-Signature") != "" {
		token = r.URL.Query().Get("X-Amz-Security-Token")
	}
	serveMemBucket(w, r, "kando-hosted", "acct/", f.tokens[token], f.objects, &f.deletes)
}

// serveMemBucket answers r as an S3-compatible store of one bucket named bucket, path style, holding objects: a request not allowed, or for a key outside prefix, is refused; deletes counts what was deleted.
func serveMemBucket(w http.ResponseWriter, r *http.Request, bucket, prefix string, allowed bool, objects map[string][]byte, deletes *int) {
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/"+bucket), "/")
	scope := key
	if key == "" {
		scope = r.URL.Query().Get("prefix")
	}
	if !allowed || !strings.HasPrefix(scope, prefix) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>denied</Message></Error>`))
		return
	}
	switch {
	case r.Method == http.MethodGet && key == "":
		w.Header().Set("Content-Type", "application/xml")
		var b strings.Builder
		b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><ListBucketResult>`)
		for k, body := range objects {
			if strings.HasPrefix(k, scope) {
				fmt.Fprintf(&b, `<Contents><Key>%s</Key><Size>%d</Size><LastModified>2026-11-27T09:00:00Z</LastModified></Contents>`, k, len(body))
			}
		}
		b.WriteString(`</ListBucketResult>`)
		_, _ = w.Write([]byte(b.String()))
	case r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		objects[key] = body
	case r.Method == http.MethodDelete:
		*deletes++
		delete(objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		body, ok := objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodGet {
			_, _ = w.Write(body)
		}
	}
}

// ownBucket sets up a's storage as an S3-compatible bucket "relay" in memory that answers as a store does, the user's own.
func ownBucket(t *testing.T, a *app) {
	t.Helper()
	var mu gosync.Mutex
	objects, deletes := map[string][]byte{}, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		serveMemBucket(w, r, "relay", "", true, objects, &deletes)
	}))
	t.Cleanup(srv.Close)
	phoneRelayStore(t, a)
	a.cloud.compatEndpoint = srv.URL
}

// hostedApp is Phone Sync's test app signed in to a Kando account at the fake Kando Cloud, which offers 看懂托管 (phoneHostOffered), with the storage relay's switch on.
func hostedApp(t *testing.T) (*app, *nsgotest.App, chan func(), *hostedFake) {
	t.Helper()
	offered := phoneHostOffered
	phoneHostOffered = true
	t.Cleanup(func() { phoneHostOffered = offered })
	f := newHostedFake(t)
	a, tt, updates, _, _ := phoneSyncApp(t)
	a.kando.cfg = kandocloud.Config{Base: f.cloud.URL}
	kandoTestSignIn(a, f.cloud)
	a.phone.relay = true
	return a, tt, updates, f
}

// Without Kando Plus, 看懂托管 cannot be turned on and 订阅… opens Settings › 会员; once the account has Plus, the switch has the relay go through the hosted storage, whose use the row says, and a phone that joins gets links to the account's folder signed with the session token.
func TestPhoneRelayHostedNeedsPlus(t *testing.T) {
	a, tt, updates, f := hostedApp(t)
	phoneSyncOn(t, a, tt, updates)
	waitUntil(t, tt, a, updates, func() bool { return a.plus.known && !a.plus.checking })
	if !tt.Exists("id:settings-phone-relay-hosted-subscribe") || tt.Enabled("id:settings-phone-relay-hosted") {
		t.Fatalf("without Plus: texts %q", tt.Texts())
	}
	a.SetPhoneRelayHosted(true)
	if a.phone.host.on {
		t.Fatal("看懂托管 turned on without Plus")
	}
	f.set(func() { f.plus = true })
	tt.Press("settings-phone-relay-hosted-subscribe")
	refresh(tt, a)
	wantSettings(t, a, settings.SectionPlus)
	// Back on 手机同步 from 会员, the page checks again.
	a.OpenSettings(settings.SectionPhone)
	refresh(tt, a)
	waitUntil(t, tt, a, updates, func() bool { return a.plusUsable() })
	if tt.Exists("id:settings-phone-relay-hosted-subscribe") || !tt.Enabled("id:settings-phone-relay-hosted") {
		t.Fatalf("with Plus: texts %q", tt.Texts())
	}
	if r := a.PhoneSync().Relay; !r.Plus || r.HostedQuota != 50<<30 || r.HostedUsed != 1200<<20 {
		t.Fatalf("relay %+v", r)
	}
	running := a.phone.server
	tt.Press("settings-phone-relay-hosted")
	waitUntil(t, tt, a, updates, func() bool {
		return a.phone.server != nil && a.phone.server != running && a.phone.relayOK
	})
	if a.phone.relaySig != "hosted" || a.PhoneSync().Relay.Store != testlocale.Messages().SettingsPhoneRelayHosted() || tt.Exists("id:settings-phone-relay-store") {
		t.Fatalf("sig %q, relay %+v", a.phone.relaySig, a.PhoneSync().Relay)
	}
	data, err := os.ReadFile(a.settingsPath)
	if err != nil || !strings.Contains(string(data), `"phoneRelayHosted": true`) {
		t.Fatalf("settings.json: %s, %v", data, err)
	}
	c := phoneClient(t, a, "")
	paired, err := phonePair(t, a, tt, updates, c, a.phone.offer.Code)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := phoneCall(t, a, tt, updates, func(ctx context.Context) (psync.RelayJoin, error) {
		var joined psync.RelayJoin
		return joined, c.Call(ctx, psync.OpRelayJoin, nil, &joined)
	})
	if err != nil {
		t.Fatal(err)
	}
	folder := f.s3.URL + "/kando-hosted/acct/" + psync.RelayPrefix(a.phone.server.Fingerprint())
	if !strings.HasPrefix(joined.Grant.State, folder+psync.RelayStateName(paired.DeviceID)+"?") || !strings.Contains(joined.Grant.Slots[0].Put, "X-Amz-Security-Token=tok-") {
		t.Fatalf("grant %+v", joined.Grant)
	}
	if strings.Contains(joined.Grant.State, "hosted-secret") || !joined.Grant.Expires.Before(time.Now().Add(25*time.Hour)) {
		t.Fatalf("grant state %s, expires %v", joined.Grant.State, joined.Grant.Expires)
	}
	// Signed in to another Kando account: once the settings settle, the relay starts again and asks with it.
	running = a.phone.server
	first := a.kando.cred
	kandoTestSignIn(a, f.cloud)
	refresh(tt, a)
	tt.Advance(phoneRelayRestartAfter)
	waitUntil(t, tt, a, updates, func() bool { return a.phone.server != nil && a.phone.server != running && a.phone.relayOK })
	if a.phone.host.cred != a.kando.cred || a.phone.host.cred == first {
		t.Fatal("the relay did not take up the new account")
	}
	// Off again, the relay goes back to the storage of 账号与上传, of which none is set up.
	running = a.phone.server
	tt.Press("settings-phone-relay-hosted")
	waitUntil(t, tt, a, updates, func() bool { return a.phone.server != nil && a.phone.server != running })
	if a.phone.relaySig != "" || a.PhoneSync().Relay.Hosted {
		t.Fatalf("sig %q", a.phone.relaySig)
	}
}

// The hosted storage full, the films go as subtitles only, with one status line saying so, until there is room again; 只同步字幕 as the user set it stays.
func TestPhoneRelayHostedFullSyncsSubtitlesOnly(t *testing.T) {
	a, tt, updates, f := hostedApp(t)
	f.set(func() { f.plus, f.full = true, true })
	a.phone.host.on = true
	phoneSyncOn(t, a, tt, updates)
	waitUntil(t, tt, a, updates, func() bool { return a.phone.host.stateKnown && a.phone.relayOK })
	m := testlocale.Messages()
	if a.phoneFilmsVideos() || a.phone.films.subtitlesOnly || !a.PhoneSync().Relay.HostedFull {
		t.Fatalf("videos %v, subtitles only %v, relay %+v", a.phoneFilmsVideos(), a.phone.films.subtitlesOnly, a.PhoneSync().Relay)
	}
	if !tt.Exists("id:settings-phone-relay-status >> text:" + m.SettingsPhoneRelayHostedFull()) {
		t.Fatalf("texts %q", tt.Texts())
	}
	// Room again, as Kando Cloud says with the next key: the videos go up again.
	a.phoneHostTold(a.phone.gen)(relayhost.State{Quota: 50 << 30, Used: 1 << 30, Writes: true})
	waitUntil(t, tt, a, updates, func() bool { return !a.phone.host.state.Full })
	if !a.phoneFilmsVideos() || tt.Exists("id:settings-phone-relay-status >> text:"+m.SettingsPhoneRelayHostedFull()) {
		t.Fatalf("videos %v; texts %q", a.phoneFilmsVideos(), tt.Texts())
	}
}

// Once Kando Plus and Kando Cloud's grace after it ended, Kando Cloud refuses the key: the relay goes back to the user's own storage, deleting nothing in the hosted one, and the row says Plus ended; Plus active again has it go back to 看懂托管, handing over the phones that joined meanwhile (phoneHostResume), so one away from this network follows by reading its state.json.
func TestPhoneRelayHostedFallsBackWhenPlusEnds(t *testing.T) {
	a, tt, updates, f := hostedApp(t)
	ownBucket(t, a)
	defer func(every time.Duration) { phoneHostPoll, phoneRelayEvery, phoneRelayMinWrite = every, 0, 0 }(phoneHostPoll)
	phoneHostPoll, phoneRelayEvery, phoneRelayMinWrite = 100*time.Millisecond, 100*time.Millisecond, 10*time.Millisecond
	a.phone.now = time.Now
	f.set(func() { f.plus, f.refuse = false, "plus_required" })
	a.phone.host.on = true
	phoneSyncOn(t, a, tt, updates)
	if a.phone.relaySig != "hosted" {
		t.Fatalf("started in %q", a.phone.relaySig)
	}
	waitUntil(t, tt, a, updates, func() bool { return a.phone.host.lapsed })
	running := a.phone.server
	tt.Advance(phoneRelayRestartAfter)
	waitUntil(t, tt, a, updates, func() bool { return a.phone.server != nil && a.phone.server != running })
	m := testlocale.Messages()
	r := a.PhoneSync().Relay
	if a.phone.relaySig == "" || a.phone.relaySig == "hosted" || !r.Hosted || !r.HostedLapsed || r.Store == m.SettingsPhoneRelayHosted() {
		t.Fatalf("sig %q, relay %+v", a.phone.relaySig, r)
	}
	if !tt.Exists("id:settings-phone-relay-hosted-row >> text:"+m.SettingsPhoneRelayHostedLapsed()) || !tt.Exists("id:settings-phone-relay-store") {
		t.Fatalf("texts %q", tt.Texts())
	}
	if !a.phone.host.on {
		t.Fatal("falling back turned 看懂托管 off")
	}
	f.mu.Lock()
	deletes := f.deletes
	f.mu.Unlock()
	if deletes != 0 {
		t.Fatalf("%d objects deleted from the hosted storage", deletes)
	}
	// A phone joins the relay in the user's own storage, then goes away from this network.
	waitUntil(t, tt, a, updates, func() bool { return a.phone.relayOK })
	c := phoneClient(t, a, "")
	paired, err := phonePair(t, a, tt, updates, c, a.phone.offer.Code)
	if err != nil {
		t.Fatal(err)
	}
	c = phoneClient(t, a, paired.Token)
	joined, err := phoneCall(t, a, tt, updates, func(ctx context.Context) (psync.RelayJoin, error) {
		var joined psync.RelayJoin
		return joined, c.Call(ctx, psync.OpRelayJoin, nil, &joined)
	})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	phone := &psync.RelayPhone{Device: paired.DeviceID, Key: joined.Key, Grant: joined.Grant}
	relayAsk(t, a, updates, phone)
	// Plus again: the page's check hands the phones over to 看懂托管.
	f.set(func() { f.plus, f.refuse = true, "" })
	running = a.phone.server
	a.phone.host.shown = false
	refresh(tt, a)
	waitUntil(t, tt, a, updates, func() bool {
		return a.phone.server != nil && a.phone.server != running && !a.phone.films.moving || a.phone.films.moveErr != nil
	})
	if a.phone.films.moveErr != nil || a.phone.relaySig != "hosted" || a.phone.host.lapsed {
		t.Fatalf("sig %q, lapsed %v, move %v", a.phone.relaySig, a.phone.host.lapsed, a.phone.films.moveErr)
	}
	if _, err := phone.State(context.Background()); err != nil {
		t.Fatalf("the state after Plus came back: %v", err)
	}
	if !strings.Contains(phone.Grant.State, "/kando-hosted/acct/") || !strings.Contains(phone.Grant.State, "X-Amz-Security-Token=") {
		t.Fatalf("the phone's grant points at %s", phone.Grant.State)
	}
	relayAsk(t, a, updates, phone)
}

// The hosted relay's failures read in the page's words, never Kando Cloud's, which may hold a price or a link; and a log line quoting a hosted link loses its session token in the log file and the feedback issue.
func TestPhoneRelayHostedKeepsSecretsAndPricesOut(t *testing.T) {
	m := testlocale.Messages()
	for err, want := range map[error]string{
		relayhost.ErrQuotaExceeded: m.SettingsPhoneRelayHostedFull(),
		relayhost.ErrNoKey:         m.SettingsPhoneRelayHostedSignIn(),
		relayhost.ErrUnauthorized:  m.SettingsPhoneRelayHostedSignIn(),
		relayhost.ErrPlusRequired:  m.SettingsPhoneRelayHostedLapsed(),
		relayhost.ErrRelayDisabled: m.SettingsPhoneRelayHostedUnavailable(),
		errors.New("Kando Cloud answered HTTP 402: subscribe at https://kando.yldm.ai/account/ for $5"): m.SettingsPhoneRelayHostedUnavailable(),
	} {
		if got := phoneHostFailure(m, err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
	line := "phonesync: relay: state: PUT https://r2.example/kando-hosted/acct/kando-relay/ab/outbox/D1/state.json?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=AKHOSTED%2F20261127%2Fauto%2Fs3%2Faws4_request&X-Amz-Security-Token=tok-secret-session&X-Amz-Signature=abc: 403"
	for _, cleaned := range []string{feedback.Scrubber{}.Clean(line), feedback.Scrubber{}.NoSecrets(line)} {
		if strings.Contains(cleaned, "tok-secret-session") {
			t.Fatalf("scrubbed %q", cleaned)
		}
	}
}

// The hosted relay asks Kando Cloud with the Kando account's access token, renewed once after Kando Cloud refused it; no account, or one whose sign-in the secure store did not keep, is no key.
func TestPhoneRelayHostedAsksWithTheKandoAccount(t *testing.T) {
	a, _, _ := newTestApp(t, &fakePipeline{})
	f := kandoTestCloud(t, a)
	ctx := context.Background()
	if _, err := a.phoneHostClient().Key(ctx, false); !errors.Is(err, relayhost.ErrNoKey) {
		t.Fatalf("no account: %v", err)
	}
	missing := newKandoCred()
	missing.ready(nil, errKandoMissing)
	a.kando.cred = missing
	if _, err := a.phoneHostClient().Key(ctx, false); !errors.Is(err, relayhost.ErrNoKey) || !errors.Is(err, errKandoMissing) {
		t.Fatalf("sign-in missing: %v", err)
	}
	cred := kandoTestSignIn(a, f)
	c := a.phoneHostClient()
	if c.Base != f.URL {
		t.Fatalf("asks at %q", c.Base)
	}
	access, err := c.Key(ctx, false)
	if err != nil || access != cred.session.Tokens().Access || f.Requests("/v1/auth/token") != 0 {
		t.Fatalf("the account's token: %q, %v", access, err)
	}
	renewed, err := c.Key(ctx, true)
	if err != nil || renewed == access || f.Requests("/v1/auth/token") != 1 {
		t.Fatalf("renewed: %q, %v, %d renewals", renewed, err, f.Requests("/v1/auth/token"))
	}
}

// While Kando Cloud does not hand out keys to Kando Hosted (phoneHostOffered off), 看懂托管 is not offered: the page says so, the switch does not turn on even with Plus, and a relay saved with it on runs in the user's own storage.
func TestPhoneRelayHostedNotOffered(t *testing.T) {
	offered := phoneHostOffered
	phoneHostOffered = false
	t.Cleanup(func() { phoneHostOffered = offered })
	a, _, _ := newTestApp(t, &fakePipeline{})
	plusTestKnown(a, kandocloud.Plus{Active: true, Hosted: kandocloud.Usage{QuotaBytes: 10 << 30}})
	if !a.plusUsable() || !a.PhoneSync().Relay.HostedUnavailable {
		t.Fatalf("relay %+v", a.PhoneSync().Relay)
	}
	a.SetPhoneRelayHosted(true)
	if a.phone.host.on {
		t.Fatal("看懂托管 turned on while it is not offered")
	}
	a.phone.host.on = true
	if a.phoneHostInUse() {
		t.Fatal("a relay saved with 看懂托管 on runs there while it is not offered")
	}
}

// An ask of Kando Plus that fails, as Kando Cloud down, keeps 看懂托管 off: the switch stays disabled and turning it on does nothing, though Plus was active at the ask before; Plus answering again enables it.
func TestPhoneRelayHostedStaysOffWhenTheCheckFails(t *testing.T) {
	a, tt, updates, f := hostedApp(t)
	f.set(func() { f.plus = true })
	phoneSyncOn(t, a, tt, updates)
	waitUntil(t, tt, a, updates, func() bool { return a.plusUsable() })
	if !tt.Enabled("id:settings-phone-relay-hosted") {
		t.Fatalf("with Plus: texts %q", tt.Texts())
	}
	f.set(func() { f.down = http.StatusServiceUnavailable })
	gen := a.plus.gen
	a.phone.host.shown = false
	refresh(tt, a)
	waitUntil(t, tt, a, updates, func() bool { return a.plus.gen > gen && !a.plus.checking })
	if a.plus.err == nil || a.plusUsable() || !a.plus.plus.Active {
		t.Fatalf("after a failed ask: err %v, usable %v, last answer %+v", a.plus.err, a.plusUsable(), a.plus.plus)
	}
	if tt.Enabled("id:settings-phone-relay-hosted") || !tt.Exists("id:settings-phone-relay-hosted-subscribe") {
		t.Fatalf("after a failed ask: texts %q", tt.Texts())
	}
	a.SetPhoneRelayHosted(true)
	if a.phone.host.on {
		t.Fatal("看懂托管 turned on after a failed ask")
	}
	f.set(func() { f.down = 0 })
	a.phone.host.shown = false
	refresh(tt, a)
	waitUntil(t, tt, a, updates, func() bool { return a.plusUsable() })
	if !tt.Enabled("id:settings-phone-relay-hosted") {
		t.Fatalf("Plus again: texts %q", tt.Texts())
	}
}

// settings.json keeps 看懂托管 chosen.
func TestPhoneRelayHostedIsSaved(t *testing.T) {
	var saved savedSettings
	saved.PhoneRelayHosted = true
	data, err := json.Marshal(saved)
	if err != nil || !strings.Contains(string(data), `"phoneRelayHosted":true`) {
		t.Fatalf("%s, %v", data, err)
	}
	var back savedSettings
	if err := json.Unmarshal(data, &back); err != nil || !back.PhoneRelayHosted {
		t.Fatalf("%+v, %v", back.savedPhoneRelayHost, err)
	}
}

// A phone that joined the relay keeps working through it as 看懂托管 is turned on and off again: each switch hands it over (phoneRelayMove), so it follows the relay from the user's own bucket to the hosted one and back by reading its state.json, without coming back to the computer's network, and its calls are answered there.
func TestPhoneRelayHostedSwitchHandsThePhonesOver(t *testing.T) {
	a, tt, updates, f := hostedApp(t)
	f.set(func() { f.plus = true })
	ownBucket(t, a)
	defer func(every time.Duration) { phoneHostPoll, phoneRelayEvery, phoneRelayMinWrite = every, 0, 0 }(phoneHostPoll)
	phoneHostPoll, phoneRelayEvery, phoneRelayMinWrite = 100*time.Millisecond, 100*time.Millisecond, 10*time.Millisecond
	// The grants a handoff mints are newer than the phone's by the clock, as a phone keeps the newest.
	a.phone.now = time.Now
	phoneSyncOn(t, a, tt, updates)
	waitUntil(t, tt, a, updates, func() bool { return a.plus.known && !a.plus.checking && a.phone.relayOK })
	c := phoneClient(t, a, "")
	paired, err := phonePair(t, a, tt, updates, c, a.phone.offer.Code)
	if err != nil {
		t.Fatal(err)
	}
	c = phoneClient(t, a, paired.Token)
	joined, err := phoneCall(t, a, tt, updates, func(ctx context.Context) (psync.RelayJoin, error) {
		var joined psync.RelayJoin
		return joined, c.Call(ctx, psync.OpRelayJoin, nil, &joined)
	})
	if err != nil {
		t.Fatal(err)
	}
	// From here on the phone is away: it reaches the computer through the relay alone.
	c.Close()
	phone := &psync.RelayPhone{Device: paired.DeviceID, Key: joined.Key, Grant: joined.Grant}
	relayAsk(t, a, updates, phone)
	for _, hosted := range []bool{true, false} {
		running := a.phone.server
		tt.Press("settings-phone-relay-hosted")
		waitUntil(t, tt, a, updates, func() bool {
			return a.phone.server != nil && a.phone.server != running && !a.phone.films.moving || a.phone.films.moveErr != nil
		})
		if a.phone.films.moveErr != nil || a.phoneHostInUse() != hosted {
			t.Fatalf("hosted %v: in use %v, move %v", hosted, a.phoneHostInUse(), a.phone.films.moveErr)
		}
		// The phone reads its state.json where it last did, and takes the grant to where the relay went.
		if _, err := phone.State(context.Background()); err != nil {
			t.Fatalf("hosted %v: the state after the switch: %v", hosted, err)
		}
		inHosted := strings.Contains(phone.Grant.State, "/kando-hosted/acct/")
		if inHosted != hosted || hosted != strings.Contains(phone.Grant.State, "X-Amz-Security-Token=") {
			t.Fatalf("hosted %v: the phone's grant points at %s", hosted, phone.Grant.State)
		}
		relayAsk(t, a, updates, phone)
	}
}

// relayAsk has phone ask the computer for its jobs through the relay, as a phone away from its network does, and waits for the answer, applying the app's updates meanwhile. The relay takes a turn at most every sync.RelayMinWrite, ten seconds, unless the test shortens it (phoneRelayMinWrite).
func relayAsk(t *testing.T, a *app, updates <-chan func(), phone *psync.RelayPhone) {
	t.Helper()
	ctx := context.Background()
	id := psync.NewCallID()
	slot, err := phone.Send(ctx, psync.Call{ID: id, V: psync.CallVersion, Op: psync.OpJobs})
	if err != nil {
		t.Fatal(err)
	}
	// The reply is looked for at every tick, however often the app's updates come: with the relay's turns shortened they come more often than a quiet spell of a tick would ever let it be looked for.
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case fn := <-updates:
			onEngine(a, func() {
				fn()
				a.Changed()
			})
			continue
		case <-tick.C:
		}
		reply, ok, err := phone.Reply(ctx, slot)
		if err != nil {
			t.Fatal(err)
		}
		if ok {
			if reply.ID != id || reply.Error != nil {
				t.Fatalf("reply %+v", reply)
			}
			return
		}
	}
	t.Fatal("no answer through the relay")
}
