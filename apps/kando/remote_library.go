package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"kando/apps/kando/films"
	"kando/apps/kando/remote"
)

// The control socket's libraries.open (remote.MethodLibraryOpen), as the app answers it: the library the other methods work in is the one the window shows, and this opens another, as choosing it in the library switcher does.

// remoteLibraryOpen opens the library p.Library names, by its name or its path (remoteLibrary), as choosing it in the library switcher does (Choose), and answers it as status lists it. A locked library other than the open one is refused, as only the window takes its password, and so is one whose folder is not on disk; while a dialog or a sheet is open in the window, which a switch would change the window under, nothing changes. The open library answers as it is.
func (a *app) remoteLibraryOpen(ctx context.Context, p remote.LibraryParams) (remote.Library, error) {
	return remote.OnUI(ctx, a.update, func() (remote.Library, error) {
		if strings.TrimSpace(p.Library) == "" {
			return remote.Library{}, remote.Errorf(remote.CodeInvalid, "name the library to open")
		}
		dir, err := a.remoteLibrary(p.Library)
		if err != nil {
			return remote.Library{}, err
		}
		name := a.remoteLibraryName(dir)
		if filepath.Clean(dir) != filepath.Clean(a.snap().LibraryDir) {
			switch {
			case a.modalOpen():
				return remote.Library{}, remote.Errorf(remote.CodeNotReady, "a dialog is open in the Kando window; close it first")
			case a.LibraryLocked(dir):
				return remote.Library{}, remote.Errorf(remote.CodeNotReady, "%s; open it in the Kando window, which asks for its password", remoteMessages().LockLibraryIsLocked(name))
			}
			if info, err := os.Stat(dir); err != nil || !info.IsDir() {
				return remote.Library{}, remote.Errorf(remote.CodeNotReady, "the folder of library %q is not on this computer: %s", name, dir)
			}
			a.Choose(dir)
			if filepath.Clean(a.snap().LibraryDir) != filepath.Clean(dir) {
				return remote.Library{}, remote.Errorf(remote.CodeFailed, "Kando did not open library %q", name)
			}
		}
		lib := remote.Library{Path: dir, Name: name, Open: true, Locked: a.lockShut()}
		if !lib.Locked {
			lib.Films = len(a.remoteFilmList())
		}
		return lib, nil
	})
}

// remoteLibraryName is the name status gives the library at dir among those the app knows (films.LibraryLabels), which tells apart two libraries of the same folder name. UI thread only.
func (a *app) remoteLibraryName(dir string) string {
	dirs := a.knownLibraries()
	labels := films.LibraryLabels(remoteMessages(), dirs)
	for i, d := range dirs {
		if filepath.Clean(d) == filepath.Clean(dir) {
			return labels[i]
		}
	}
	return filepath.Base(dir)
}
