package main

import (
	"bytes"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"kando/apps/kando/cloud"
	"kando/apps/kando/kandocloud"
	"kando/apps/kando/phonesync"
	"kando/apps/kando/relayhost"
	"kando/apps/kando/settings"
	psync "kando/packages/sync"

	"github.com/nsgo-dev/nsgo/nsgotest"
)

// TestScreenshotsPhoneSync renders what the desktop shows of the paired phones (screenshot_helpers_test.go): an iPhone having left The Tide Pools of Monterey (j8) at 2:05 ten minutes ago, which the hero offers to continue, naming the iPhone (phone-handoff), and which the list, with no hero, offers in the bar over it (phone-handoff-list); Ocean Currents Explained (j6) paused on the iPhone, with 在这台电脑上继续 (queue-paused-on-phone); and Settings › 手机同步 with an iPhone online, and an iPad made read-only (settings-phone-devices), the pairing code with the storage relay on, its QR code for the local network with 手机不在这个网络？ (settings-phone-pair) and, asked for, the one carrying the code's pairing mailbox (settings-phone-pair-away), and further down the learning records synced, a translation and a note in conflict, and what the phones did (settings-phone-conflicts); and the storage relay on through an R2 bucket that answers (settings-phone-relay), revoking the iPhone with it on, which says what becomes of its messages there (settings-phone-revoke), 看懂托管 offered without Kando Plus (settings-phone-relay-hosted-noplus) and in use with it (settings-phone-relay-hosted), with what the films take there, a video going up, two watched ones to clean up and an S3 bucket to move to (settings-phone-storage). No server starts: the scenes set what a running server and the ledger of the open library would hold.
func TestScreenshotsPhoneSync(t *testing.T) {
	f := newScreenshotFixture(t)
	f.shoot(t, "phone-handoff", func(t *testing.T, a *app, tt *nsgotest.App, _ chan func()) {
		shotPhoneLinked(a, f.job(t, "j8").VideoPath)
		refresh(tt, a)
		if tt.Exists("id:films-handoff") {
			t.Fatalf("the bar offers what the hero offers: %q", tt.Texts())
		}
	})
	f.shoot(t, "phone-handoff-list", func(t *testing.T, a *app, tt *nsgotest.App, _ chan func()) {
		shotPhoneLinked(a, f.job(t, "j8").VideoPath)
		tt.Press("id:films-view-list")
		refresh(tt, a)
		if !tt.Exists("id:films-handoff") {
			t.Fatalf("no offer to continue: %q", tt.Texts())
		}
	})
	f.shoot(t, "queue-paused-on-phone", func(t *testing.T, a *app, tt *nsgotest.App, _ chan func()) {
		job := f.job(t, "j6")
		job.PausedBy = "iPhone 15"
		a.library.Upsert(job)
		refresh(tt, a)
		if !tt.Exists("id:queue-continue-here") {
			t.Fatalf("no 在这台电脑上继续: %q", tt.Texts())
		}
	})
	shown, models, turbo := settingsShotFolders(t, f)
	shootSettings(t, f, settings.SectionPhone, "settings-phone-devices", shown, models, turbo, func(a *app) {
		shotPhoneSync(a)
		shotPhoneLinked(a, "")
	})
	shootSettingsScrolled(t, f, settings.SectionPhone, "settings-phone-conflicts", shown, models, turbo, func(a *app) {
		shotPhoneSync(a)
		shotPhoneLinked(a, "")
	})
	// 配对 with the storage relay on: the code has a pairing mailbox in an R2 bucket, but the QR code pairs on the local network until 手机不在这个网络？ (settings-phone-pair); asked for, it carries the mailbox, so a phone on another network pairs by scanning it too (settings-phone-pair-away).
	for _, away := range []bool{false, true} {
		scene := "settings-phone-pair"
		if away {
			scene = "settings-phone-pair-away"
		}
		shootSettings(t, f, settings.SectionPhone, scene, shown, models, turbo, func(a *app) {
			shotPhoneSync(a)
			a.phone.relay, a.phone.relayOK = true, true
			box := "https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com/kando-films/kando-relay/5c1e0a77d2b3f4e1/pair/9f2b6c0d4e8a1b3c5d7e9f0a2b4c6d8e/box?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=0123456789abcdef0123456789abcdef%2F20261125%2Fauto%2Fs3%2Faws4_request&X-Amz-Date=20261125T094100Z&X-Amz-Expires=300&X-Amz-SignedHeaders=host&x-id=GetObject&X-Amz-Signature=71e19abd75a8a05c71e9c630d2dc14b70100453847a8f2b1d313fe2956e1ed43"
			a.phone.offer.Relay = &psync.PairRelay{Box: box, Key: bytes.Repeat([]byte{7}, psync.RelayKeySize)}
			a.phone.qrAway = away
			shotHostChecked(a, false)
			a.phoneSyncQR()
		})
	}
	// 不在同一网络时 with the storage relay on, through an R2 bucket whose last turn went through.
	shootSettingsScrolled(t, f, settings.SectionPhone, "settings-phone-relay", shown, models, turbo, func(a *app) {
		shotPhoneSync(a)
		a.cloud.storage = cloud.KindR2
		a.cloud.r2Endpoint, a.cloud.r2Bucket = "https://0123456789abcdef.r2.cloudflarestorage.com", "kando-films"
		a.cloud.r2AccessKey, a.cloud.r2Secret = "access-key", "secret"
		a.phone.relay, a.phone.relayOK = true, true
		shotHostChecked(a, false)
	})
	// 撤销 pressed on the iPhone while the storage relay is on: what revoking it does, the storage's longest sentence among them, wrapped inside the box.
	shootSettingsPressed(t, f, settings.SectionPhone, "settings-phone-revoke", shown, models, turbo, []string{"id:settings-phone-revoke-iphone", "exists:id:settings-phone-revoke-ask-iphone"}, func(a *app) {
		shotPhoneSync(a)
		a.cloud.storage = cloud.KindR2
		a.cloud.r2Endpoint, a.cloud.r2Bucket = "https://0123456789abcdef.r2.cloudflarestorage.com", "kando-films"
		a.cloud.r2AccessKey, a.cloud.r2Secret = "access-key", "secret"
		a.phone.relay, a.phone.relayOK = true, true
		shotHostChecked(a, false)
	})
	// 看懂托管 under the switch while the account has no Kando Plus: it cannot be turned on, and 订阅… opens Settings › 会员.
	shootSettingsPressed(t, f, settings.SectionPhone, "settings-phone-relay-hosted-noplus", shown, models, turbo, []string{"scroll-to:id:settings-phone-relay", "exists:id:settings-phone-relay-hosted-row"}, func(a *app) {
		shotPhoneSync(a)
		a.cloud.storage = cloud.KindR2
		a.cloud.r2Endpoint, a.cloud.r2Bucket = "https://0123456789abcdef.r2.cloudflarestorage.com", "kando-films"
		a.cloud.r2AccessKey, a.cloud.r2Secret = "access-key", "secret"
		a.phone.relay, a.phone.relayOK = true, true
		shotHostChecked(a, false)
	})
	// With Kando Plus, 看懂托管 on: the relay goes through the hosted storage, 1.2 GB of whose 50 GB the account uses, and its last turn went through, the storage of 账号与上传 not shown.
	shootSettingsPressed(t, f, settings.SectionPhone, "settings-phone-relay-hosted", shown, models, turbo, []string{"scroll-to:id:settings-phone-relay", "exists:id:settings-phone-relay-hosted"}, func(a *app) {
		shotPhoneSync(a)
		a.phone.relay, a.phone.relayOK = true, true
		shotHostChecked(a, true)
		a.phone.host.on = true
		a.phone.host.state, a.phone.host.stateKnown = relayhost.State{Quota: 50 << 30, Used: 1200 << 20, Writes: true}, true
	})
	// 存储用量 under it: the films in the bucket, one video going up, two watched films to clean up after a month, and an S3 bucket set up to move to.
	shootSettingsScrolled(t, f, settings.SectionPhone, "settings-phone-storage", shown, models, turbo, func(a *app) {
		shotPhoneSync(a)
		a.cloud.storage = cloud.KindR2
		a.cloud.r2Endpoint, a.cloud.r2Bucket = "https://0123456789abcdef.r2.cloudflarestorage.com", "kando-films"
		a.cloud.r2AccessKey, a.cloud.r2Secret = "access-key", "secret"
		a.cloud.s3Region, a.cloud.s3Bucket, a.cloud.s3AccessKey, a.cloud.s3Secret = "ap-northeast-1", "kando-films", "access-key", "secret"
		a.phone.relay, a.phone.relayOK = true, true
		shotHostChecked(a, false)
		now := time.Now()
		a.phone.films.cleanDays = 30
		a.phone.films.status = phonesync.FilmsStatus{Measured: true, Videos: 6890 << 20, Lines: 3400 << 10, Mail: 20 << 10, Films: 14, WithVideo: 9,
			Uploading: "Ocean Currents Explained", Sent: 180 << 20, Size: 412 << 20, Waiting: 2,
			Watched: []phonesync.WatchedFilm{
				{Library: "lib", ID: "j1", Title: "How Rivers Shape Landscapes", Size: 412 << 20, At: now.Add(-12 * 24 * time.Hour)},
				{Library: "lib", ID: "j8", Title: "The Tide Pools of Monterey", Size: 286 << 20, At: now.Add(-33 * 24 * time.Hour)},
			}}
	})
}

// shotHostChecked has the 手机同步 page show 看懂托管 as Kando Cloud answered the page's check for a Kando account: with Kando Plus and 50 GB of hosted storage, 1.2 GB of it used, or without Plus. The page does not check again, so the scene asks nothing of the network.
func shotHostChecked(a *app, plus bool) {
	a.phone.host.shown = true
	answer := kandocloud.Plus{}
	if plus {
		answer = kandocloud.Plus{Active: true, PlanName: "Kando Plus", Hosted: kandocloud.Usage{QuotaBytes: 50 << 30, UsedBytes: 1200 << 20}}
	}
	plusTestKnown(a, answer)
}

// shotPhoneLinked shows Phone Sync running with an iPhone 15 seen two minutes ago and an iPad Air, read-only, seen yesterday, and the open library's ledger as phones were told it: where the iPhone left the film whose video is at video ten minutes ago (none for ""), with the player resuming it there, a word, two saved lines, a translation the iPhone and this computer both changed and a note of a word the iPad and this computer both changed, as conflicts; and what the phones did lately.
func shotPhoneLinked(a *app, video string) {
	now := time.Now()
	a.phone.on, a.phone.running = true, true
	a.saved.device = "mac"
	a.phone.devices = []phonesync.Device{
		{ID: "iphone", Name: "iPhone 15", Platform: psync.PlatformIOS, Paired: now.Add(-72 * time.Hour), LastSeen: now.Add(-2 * time.Minute)},
		{ID: "ipad", Name: "iPad Air", Platform: psync.PlatformIOS, Paired: now.Add(-240 * time.Hour), LastSeen: now.Add(-20 * time.Hour), ReadOnly: true},
	}
	n := 0
	newID := func() string { n++; return "c" + strconv.Itoa(n) }
	field := func(v any, at time.Time, device string) psync.Field {
		return psync.Field{Value: psync.Value(v), Stamp: psync.Stamp{At: at, Device: device}}
	}
	l := psync.NewLedger()
	var films []phonesync.Film
	if video != "" {
		left := now.Add(-10 * time.Minute)
		films = append(films, phonesync.Film{ID: "j8", Title: "The Tide Pools of Monterey", Video: video})
		l.Put([]psync.Record{{Kind: psync.KindPosition, ID: "j8", Film: "j8", Fields: map[string]psync.Field{psync.FieldPositionMS: field(125000, left, "iphone")}}}, newID)
		a.player.positions[video] = 125 * time.Second
		if a.player.played == nil {
			a.player.played = map[string]time.Time{}
		}
		a.player.played[video] = left
	}
	films = append(films, phonesync.Film{ID: "j1", Title: "How Rivers Shape Landscapes"}, phonesync.Film{ID: "j3", Title: "Linear Algebra, Lecture 1"})
	desk, phone := now.Add(-3*time.Hour), now.Add(-2*time.Hour)
	l.Put([]psync.Record{
		{Kind: psync.KindPosition, ID: "j1", Film: "j1", Fields: map[string]psync.Field{psync.FieldPositionMS: field(100000, desk, "mac")}},
		{Kind: psync.KindLine, ID: "l1", Film: "j1", Fields: map[string]psync.Field{
			psync.FieldStartMS: field(52000, desk, "mac"), psync.FieldEndMS: field(55000, desk, "mac"),
			psync.FieldOriginal: field("That is how steep V-shaped valleys are formed.", desk, "mac"), psync.FieldTranslation: field("这就是陡峭的 V 形河谷的成因。", desk, "mac"),
		}},
		{Kind: psync.KindLine, ID: "l2", Film: "j3", Fields: map[string]psync.Field{psync.FieldStartMS: field(8000, desk, "mac"), psync.FieldOriginal: field("A basis spans the whole space.", desk, "mac")}},
		{Kind: psync.KindWord, ID: "w1", Fields: map[string]psync.Field{psync.FieldWord: field("basis vector", desk, "mac"), psync.FieldNote: field("basis = 坐标轴的方向，坐标就是沿它们走几步", desk, "mac")}},
	}, newID)
	l.Put([]psync.Record{
		{Kind: psync.KindLine, ID: "l1", Fields: map[string]psync.Field{psync.FieldTranslation: field("陡峭的 V 形谷就是这样切出来的。", phone, "iphone")}},
		{Kind: psync.KindWord, ID: "w1", Fields: map[string]psync.Field{psync.FieldNote: field("基向量：能张成整个空间、又不多余的一组向量", phone, "ipad")}},
	}, newID)
	if a.phone.ledgers == nil {
		a.phone.ledgers = map[string]*phoneLedger{}
	}
	a.phone.ledgers[filepath.Clean(a.snap().LibraryDir)] = &phoneLedger{ledger: l, kept: l.Rev(), films: films, listed: true}
	a.phone.activity = []settings.PhoneActivity{
		{At: now.Add(-2 * time.Minute), Device: "iPhone 15", Kind: settings.ActivityPaused, Title: "Ocean Currents Explained"},
		{At: now.Add(-10 * time.Minute), Device: "iPhone 15", Kind: settings.ActivityPosition, Title: "The Tide Pools of Monterey", Position: 125 * time.Second},
		{At: now.Add(-30 * time.Minute), Device: "iPad Air", Kind: settings.ActivityWords, Count: 2},
		{At: now.Add(-20 * time.Hour), Device: "", Kind: settings.ActivityReadOnly, Title: "iPad Air"},
	}
}
