package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kando/apps/kando/films"
	"kando/apps/kando/remote"
	"kando/apps/kando/shelf"
	"kando/packages/core"
)

// libraries.open opens a library Kando knows, by its name or its path, as the switcher does, and answers it as status lists it; the open one answers as it is. A locked library, one whose folder is gone, one Kando does not know and any switch while a dialog is open are refused, and none of them changes the library the window shows.
func TestRemoteOpensALibrary(t *testing.T) {
	f := lockMoveFixture(t)
	a := f.a
	remoteServe(t, a)
	open := func(name string) (remote.Library, error) {
		return remoteCall[remote.Library](t, f.updates, remote.MethodLibraryOpen, remote.LibraryParams{Library: name})
	}
	stays := func(what string) {
		t.Helper()
		if dir := a.snap().LibraryDir; dir != f.from {
			t.Fatalf("%s: the open library is %s, want %s", what, dir, f.from)
		}
	}

	lib, err := open("我的影片")
	if err != nil || lib.Path != f.from || lib.Name != "我的影片" || !lib.Open || lib.Locked || lib.Films != 1 {
		t.Fatalf("libraries.open of the open library = %+v, %v", lib, err)
	}
	_, err = open("英语听力")
	remoteWantCode(t, err, remote.CodeNotReady)
	if !strings.Contains(err.Error(), remoteMessages().LockLibraryIsLocked("英语听力")) || a.lock.dialog.open {
		t.Fatalf("libraries.open of a locked library: %v, dialog %t", err, a.lock.dialog.open)
	}
	stays("a locked library")

	a.library.SetLock(f.to, shelf.Lock{})
	release := a.holdModal()
	_, err = open("英语听力")
	remoteWantCode(t, err, remote.CodeNotReady)
	stays("a dialog open")
	release()

	for _, name := range []string{"Nowhere", ""} {
		_, err = open(name)
		remoteWantCode(t, err, map[string]string{"Nowhere": remote.CodeNotFound, "": remote.CodeInvalid}[name])
		stays(name)
	}
	gone := filepath.Join(t.TempDir(), "Gone.kando")
	a.edit(func(s *session) { s.Libraries = append(s.Libraries, gone) })
	_, err = open(gone)
	remoteWantCode(t, err, remote.CodeNotReady)
	stays("a library whose folder is gone")

	lib, err = open("英语听力")
	if err != nil || lib.Path != f.to || lib.Name != "英语听力" || !lib.Open || lib.Locked {
		t.Fatalf("libraries.open = %+v, %v", lib, err)
	}
	if dir := a.snap().LibraryDir; dir != f.to {
		t.Fatalf("the open library is %s, want %s", dir, f.to)
	}
	if lib, err = open(f.from); err != nil || lib.Path != f.from || a.snap().LibraryDir != f.from {
		t.Fatalf("libraries.open by path = %+v, %v; open %s", lib, err, a.snap().LibraryDir)
	}
}

// films.rename gives a film the title Kando shows, which the films list then shows, and an empty title drops the given title, so the film shows the one its site or its file gives; a film Kando does not know is not_found.
func TestRemoteRenamesAFilm(t *testing.T) {
	f := newMoveFixture(t)
	a := f.a
	remoteServe(t, a)
	original := a.libraryOriginalName(must(films.Find(a.films(), "film")))
	film, err := remoteCall[remote.Film](t, f.updates, remote.MethodRename, remote.RenameParams{ID: "film", Title: "  新的标题 "})
	if err != nil || film.ID != "film" || film.Title != "新的标题" {
		t.Fatalf("films.rename = %+v, %v", film, err)
	}
	if got := must(films.Find(a.films(), "film")).Title; got != "新的标题" {
		t.Fatalf("the shelf calls the film %q", got)
	}
	film, err = remoteCall[remote.Film](t, f.updates, remote.MethodRename, remote.RenameParams{ID: "film"})
	if err != nil || film.Title != original {
		t.Fatalf("films.rename without a title = %+v, %v; want %q", film, err, original)
	}
	_, err = remoteCall[remote.Film](t, f.updates, remote.MethodRename, remote.RenameParams{ID: "nope", Title: "x"})
	remoteWantCode(t, err, remote.CodeNotFound)
}

// films.trash moves a done film's files to the Trash and takes it off the library; a film still being processed is refused and keeps its files, and a film Kando does not know is not_found.
func TestRemoteTrashesAFilm(t *testing.T) {
	f := newMoveFixture(t)
	a := f.a
	trashed := fakeTrash(t)
	remoteServe(t, a)
	_, err := remoteCall[remote.Trashed](t, f.updates, remote.MethodTrash, remote.IDParams{ID: "nope"})
	remoteWantCode(t, err, remote.CodeNotFound)

	a.library.Jobs[0].Stage = core.StageTranscribing
	_, err = remoteCall[remote.Trashed](t, f.updates, remote.MethodTrash, remote.IDParams{ID: "film"})
	remoteWantCode(t, err, remote.CodeInvalid)
	if len(*trashed) != 0 {
		t.Fatalf("a film being processed went to the Trash: %q", *trashed)
	}
	a.library.Jobs[0].Stage = core.StageComplete

	got, err := remoteCall[remote.Trashed](t, f.updates, remote.MethodTrash, remote.IDParams{ID: "film"})
	if err != nil || got.ID != "film" || !got.Trashed {
		t.Fatalf("films.trash = %+v, %v", got, err)
	}
	if len(*trashed) != 1 {
		t.Fatalf("moved %q to the Trash", *trashed)
	}
	if _, err := os.Stat(f.video); !os.IsNotExist(err) {
		t.Fatalf("the video is still there: %v", err)
	}
	if _, ok := films.Find(a.films(), "film"); ok {
		t.Fatal("the film is still on the shelf")
	}
	if _, ok := a.library.Find("film"); ok {
		t.Fatal("the job is still in the library")
	}
}
