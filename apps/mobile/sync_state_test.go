package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"kando/apps/mobile/store"
	"kando/apps/mobile/study"
	"kando/packages/sync"
	"kando/packages/sync/synctest"
)

// otherDevice pairs another device with d, as a tablet of the same learner, and returns its client.
func otherDevice(t *testing.T, d *synctest.Desktop) *sync.Client {
	t.Helper()
	d.Offer("654321")
	c := sync.NewClient(d.Addr, d.Fingerprint, "")
	resp, err := c.Pair(context.Background(), sync.PairRequest{Code: "654321", Device: "Tablet", Platform: sync.PlatformAndroid})
	c.Close()
	if err != nil {
		t.Fatal(err)
	}
	c = sync.NewClient(d.Addr, d.Fingerprint, resp.Token)
	t.Cleanup(c.Close)
	return c
}

// conflictDesktop is studyDesktop with the note of its saved line "l-fine" changed on another device from an older note than the desktop's, which the desktop keeps as the later but records as a conflict with its own. It returns the desktop and the key the phone lists the conflict under (session.SyncConflict.Key).
func conflictDesktop(t *testing.T) (*synctest.Desktop, string) {
	t.Helper()
	d := studyDesktop(t)
	tablet := otherDevice(t, d)
	res, err := tablet.PutState(context.Background(), "lib", []sync.Record{{Kind: sync.KindLine, ID: "l-fine", Film: "f1", Fields: map[string]sync.Field{
		sync.FieldNote: {Value: sync.Value("said to a friend"), Stamp: sync.Stamp{At: now()}, Base: &sync.Stamp{At: now().Add(-2 * time.Hour), Device: "desktop"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Conflicts) != 1 {
		t.Fatalf("the put recorded %+v", res.Conflicts)
	}
	d.Offer("123456")
	return d, store.DesktopID(d.Fingerprint) + "/lib/" + res.Conflicts[0].ID
}

// openConflicts starts the phone paired with d and opens Settings › Sync Conflicts once the phone has read the computer's learning state.
func openConflicts(t *testing.T, d *synctest.Desktop) *phone {
	t.Helper()
	dir := t.TempDir()
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.openTab(settingsTab, msgs.SettingsTitle())
	// What Settings shows, not the sync's files, which a target keeps apart from the test's.
	p.app.WaitFor("text:"+msgs.SettingsConflictsDetail(), wait)
	p.app.Press("id:settings-conflicts")
	p.app.WaitFor("id:conflicts-page", wait)
	return p
}

// Settings lists a note two devices changed apart with both versions, where each was made, and keeps both once asked: the computer takes the two notes together and the conflict is gone everywhere. A computer out of reach leaves it open and says so.
func TestASyncConflictIsSettledOnThePhone(t *testing.T) {
	d, key := conflictDesktop(t)
	p := openConflicts(t, d)
	p.app.WaitFor("id:conflict-"+key, wait)
	for sel, want := range map[string]string{
		"id:conflict-kind-" + key: msgs.SettingsConflictNote(), "id:conflict-film-" + key: "Morning Talk", "id:conflict-where-" + key: "0:05",
		"id:conflict-line-" + key: "Fine, thanks.", "id:conflict-kept-" + key + "-text": "said to a friend", "id:conflict-lost-" + key + "-text": "a polite answer",
	} {
		if got := p.texts(sel); got != want {
			t.Errorf("%s says %q, want %q", sel, got, want)
		}
	}
	if got := p.texts("id:conflict-lost-" + key + "-meta"); !strings.HasPrefix(got, "Studio · ") {
		t.Errorf("the version set aside says %q, want the computer's name", got)
	}
	if got := p.texts("id:conflict-kept-" + key + "-meta"); !strings.HasPrefix(got, msgs.SettingsConflictOtherDevice()+" · ") {
		t.Errorf("the version kept says %q, want a device the computer does not name", got)
	}

	d.SetOff(true)
	p.app.Press("id:conflict-both-" + key)
	p.app.WaitUntil(wait, func() bool {
		return p.app.Exists("id:conflicts-failure") && p.texts("id:conflicts-failure") == msgs.SettingsConflictUnreachable("Studio")
	})
	if !p.app.Exists("id:conflict-" + key) {
		t.Fatal("the conflict left the list though the computer could not be reached")
	}

	d.SetOff(false)
	p.app.Press("id:conflict-both-" + key)
	p.app.WaitFor("id:conflicts-done", wait)
	if p.app.Exists("id:conflicts-failure") {
		t.Error("the failure still shows")
	}
	r, _ := d.State("lib", sync.KindLine, "l-fine")
	if got := fieldText(r, sync.FieldNote); got != "said to a friend\na polite answer" {
		t.Fatalf("the computer's note is %q", got)
	}
	// With none left, Settings has no Sync group to show.
	p.app.HeaderBack("id:conflicts-page")
	p.app.WaitFor("id:settings-page", wait)
	p.app.WaitForGone("id:settings-conflicts", wait)
}

// With no conflict to settle, Settings has no Sync group: its one row would only say there is none.
func TestSettingsHasNoSyncGroupWithoutConflicts(t *testing.T) {
	d := studyDesktop(t)
	dir := t.TempDir()
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.waitLearned(store.DesktopID(d.Fingerprint))
	p.openTab(settingsTab, msgs.SettingsTitle())
	p.app.WaitFor("id:settings-introduction", wait)
	if p.app.Exists("id:settings-conflicts") || p.app.Exists("text:"+msgs.SettingsSync()) {
		t.Fatal("Settings shows its Sync group with no conflict")
	}
}

// Settings says how many conflicts are open, and Use This keeps the version set aside on the computer.
func TestUseThisKeepsTheVersionPicked(t *testing.T) {
	d, key := conflictDesktop(t)
	dir := t.TempDir()
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.waitLearned(store.DesktopID(d.Fingerprint))
	p.openTab(settingsTab, msgs.SettingsTitle())
	p.app.WaitUntil(wait, func() bool { return strings.Contains(p.texts("id:settings-conflicts"), msgs.SettingsConflictsCount(1)) })
	p.app.Press("id:settings-conflicts")
	p.app.WaitFor("id:conflict-lost-"+key, wait)
	p.app.Press("id:conflict-lost-" + key)
	p.app.WaitFor("id:conflicts-done", wait)
	r, _ := d.State("lib", sync.KindLine, "l-fine")
	if got := fieldText(r, sync.FieldNote); got != "a polite answer" {
		t.Fatalf("the computer's note is %q", got)
	}
}

// The player sends where the film was left to its computer as it is held, minimized or left, not every few seconds while it plays on, so the computer and the other devices go on from there.
func TestWhereAFilmWasLeftGoesToTheComputer(t *testing.T) {
	d := newDesktop(t)
	dir := t.TempDir()
	f := keepTalkFrom(t, dir, store.DesktopID(d.Fingerprint))
	p := startPhone(t, dir, pairedWith(t, d, dir))
	// The film opens once the sync the phone starts with is done: opened while it runs, the film's own sync of the library would wait for it and run after it, at any time after the film plays on, and carry the position kept meanwhile as a sync is meant to, which is no call of the player's.
	p.waitLearned(f.Desktop)
	openKeptStudy(p, f)
	playStudy(p)
	p.at(6 * sec)
	time.Sleep(300 * time.Millisecond)
	if _, ok := d.State("lib", sync.KindPosition, "f1"); ok {
		t.Fatal("the position went to the computer while the film played on")
	}
	p.app.Press("id:player-minimize")
	p.app.WaitUntil(wait, func() bool {
		r, ok := d.State("lib", sync.KindPosition, "f1")
		return ok && string(r.Fields[sync.FieldPositionMS].Value) == "6000"
	})
}

// How far a film was watched goes to the computer with where it was left, moved only as the film plays on from there: a jump past it, as a seek makes, does not move it.
func TestHowFarAFilmWasWatchedGoesToTheComputer(t *testing.T) {
	d := newDesktop(t)
	dir := t.TempDir()
	f := keepTalkFrom(t, dir, store.DesktopID(d.Fingerprint))
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.waitLearned(f.Desktop)
	openKeptStudy(p, f)
	p.app.Play("id:player-video", core.VideoInfo{Duration: 10 * sec, Size: core.Size{Width: 1920, Height: 1080}})
	for at := 500 * time.Millisecond; at <= 4*sec; at += 500 * time.Millisecond {
		p.at(at)
	}
	p.at(8 * sec)
	p.at(8500 * time.Millisecond)
	p.app.Press("id:player-minimize")
	p.app.WaitUntil(wait, func() bool {
		r, ok := d.State("lib", sync.KindPosition, "f1")
		return ok && string(r.Fields[sync.FieldPositionMS].Value) == "8500"
	})
	if r, _ := d.State("lib", sync.KindPosition, "f1"); string(r.Fields[sync.FieldFurthestMS].Value) != "4000" {
		t.Fatalf("furthest %s, want 4000: played on to 0:04, then jumped", r.Fields[sync.FieldFurthestMS].Value)
	}
}

// A film opened where another device left it, past how far it was watched, does not count what it plays on from there as watched: the computer's furthest point stays as it was.
func TestAFilmOpenedPastHowFarItWasWatchedDoesNotMoveIt(t *testing.T) {
	d := newDesktop(t)
	then := now().Add(-time.Hour)
	left := study.Position("f1", 6*sec, then)
	left.Fields[sync.FieldFurthestMS] = sync.Field{Value: sync.Value(2000), Stamp: sync.Stamp{At: then}}
	d.SetState("lib", then, left)
	dir := t.TempDir()
	f := keepTalkFrom(t, dir, store.DesktopID(d.Fingerprint))
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.waitLearned(f.Desktop)
	openKeptStudy(p, f)
	p.app.Play("id:player-video", core.VideoInfo{Duration: 10 * sec, Size: core.Size{Width: 1920, Height: 1080}})
	for at := 6 * sec; at <= 8*sec; at += 500 * time.Millisecond {
		p.at(at)
	}
	p.app.Press("id:player-minimize")
	p.app.WaitUntil(wait, func() bool {
		r, ok := d.State("lib", sync.KindPosition, "f1")
		return ok && string(r.Fields[sync.FieldPositionMS].Value) == "8000"
	})
	if r, _ := d.State("lib", sync.KindPosition, "f1"); string(r.Fields[sync.FieldFurthestMS].Value) != "2000" {
		t.Fatalf("furthest %s, want the computer's 2000 kept", r.Fields[sync.FieldFurthestMS].Value)
	}
}

// Deleting a film's offline file keeps where the phone left it, which the computer had not taken yet: the Library still shows the phone's place, not the older one the computer listed, and the computer takes it once it answers.
func TestDeletingAFilmKeepsWhereThePhoneLeftIt(t *testing.T) {
	d := newDesktop(t)
	d.SetState("lib", now().Add(-time.Hour), study.Position("f1", 3*sec, now().Add(-time.Hour)))
	dir := t.TempDir()
	f := keepTalkFrom(t, dir, store.DesktopID(d.Fingerprint))
	p := startPhone(t, dir, pairedWith(t, d, dir))
	p.waitLearned(f.Desktop)
	openKeptStudy(p, f)
	playStudy(p)
	p.at(6 * sec)
	// The computer does not answer the put the player makes as it is left, so the place stays the phone's alone.
	release := d.HoldPuts()
	defer release()
	p.app.Press("id:player-minimize")
	row := talkRow(f.Desktop)
	p.app.WaitFor(row+" >> text:"+msgs.FilmsWatchedTo("0:06")+" · "+msgs.FilmDownloaded(), wait)

	p.app.Press("id:films-options-" + f.Desktop + "-f1")
	p.choose(msgs.FilmDelete())
	p.app.Answer(1)
	p.waitFile(filepath.Join("films", f.Desktop, "f1"), -1)
	p.app.WaitUntil(wait, func() bool { return !p.app.Exists(row + " >> text:" + msgs.FilmDownloaded()) })
	if !p.app.Exists(row + " >> text:" + msgs.FilmsWatchedTo("0:06")) {
		t.Fatalf("after deleting, the row reads %q", p.texts(row))
	}
	release()
	p.app.WaitUntil(wait, func() bool {
		r, ok := d.State("lib", sync.KindPosition, "f1")
		return ok && string(r.Fields[sync.FieldPositionMS].Value) == "6000"
	})
}
