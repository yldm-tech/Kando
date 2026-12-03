package main

import (
	"context"
	"strings"

	"kando/apps/kando/films"
	"kando/apps/kando/remote"
)

// 重命名… gives a film the title Kando shows for it on the shelf, in the player and over the socket. The title is kept in library.json by the video's path (shelf.Library.Names) and follows the video when it moves, so a folder renamed in Finder keeps it; files on disk are never renamed, and processing the film again keeps it over the title its site gives.

// AskRename opens the rename dialog for a film, with the title it shows now in the field. The dialog holds the window's modal flag until it closes (libraryCloseRename).
func (a *app) AskRename(item films.Film) {
	if item.VideoPath == "" {
		return
	}
	a.lib.renaming = item
	a.lib.renameName = item.Name
	if a.lib.renameName == "" {
		a.lib.renameName = item.Title
	}
	a.lib.renameOriginal = a.libraryOriginalName(item)
	a.lib.renameOpen = true
	if a.lib.renameRelease == nil {
		a.lib.renameRelease = a.holdModal()
	}
}

func (a *app) Renaming() (*bool, *string, string) {
	return &a.lib.renameOpen, &a.lib.renameName, a.lib.renameOriginal
}

// CloseRename closes the rename dialog and keeps the title as it was, as 取消 and Escape do.
func (a *app) CloseRename() { a.libraryCloseRename() }

// libraryCloseRename closes the rename dialog and gives back the window's modal flag it held, so the menu bar's commands run again at once.
func (a *app) libraryCloseRename() {
	a.lib.renameOpen = false
	if a.lib.renameRelease != nil {
		a.lib.renameRelease()
		a.lib.renameRelease = nil
	}
}

// RenameFilm keeps the title typed into the rename dialog for its film and closes the dialog. An empty title, or the title the film has without one given in Kando, drops the one given before.
func (a *app) RenameFilm() {
	a.libraryCloseRename()
	if err := a.libraryRenameTo(a.lib.renaming, a.lib.renameName, a.lib.renameOriginal); err != nil {
		a.saveErr = a.messages().LibraryShelfSaveFailed(err.Error())
	}
}

// libraryRenameTo gives item the title name, as 重命名… and the control socket's films.rename do, and saves library.json when that changed it: an empty name, or original, the title the film has without one given in Kando, drops the one given before. It returns why library.json could not be saved.
func (a *app) libraryRenameTo(item films.Film, name, original string) error {
	// The library watcher can move a job's video while the dialog is open, so its path is looked up again.
	if job, ok := a.library.Find(item.JobID); item.JobID != "" && ok && job.VideoPath != "" {
		item.VideoPath = job.VideoPath
	}
	name = strings.TrimSpace(name)
	if name == original {
		name = ""
	}
	if !a.library.Rename(item.VideoPath, name) {
		return nil
	}
	return a.library.Save()
}

// remoteRename gives film p.ID of the open library the title p.Title, as 重命名… does (libraryRenameTo), and answers the film as it is then. A film with no video on this computer has nothing to keep a title by, as 重命名… is not offered for it.
func (a *app) remoteRename(ctx context.Context, p remote.RenameParams) (remote.Film, error) {
	f, err := remote.OnUI(ctx, a.update, func() (remote.Film, error) {
		item, err := a.remoteFind(p.ID)
		if err != nil {
			return remote.Film{}, err
		}
		if item.VideoPath == "" {
			return remote.Film{}, remote.Errorf(remote.CodeInvalid, "film %s has no video in the library to keep a title for", p.ID)
		}
		if err := a.libraryRenameTo(item, p.Title, a.libraryOriginalName(item)); err != nil {
			return remote.Film{}, remote.Errorf(remote.CodeFailed, "%s", remoteMessages().LibraryShelfSaveFailed(err.Error()))
		}
		// The film is read again, as its title is now the one given.
		item, err = a.remoteFind(p.ID)
		if err != nil {
			return remote.Film{}, err
		}
		return a.remoteFilmOf(item), nil
	})
	if err != nil {
		return remote.Film{}, err
	}
	remoteFilmFiles(&f)
	return f, nil
}

// libraryOriginalName is the title a film has without one given in Kando: its job's (jobName), or for a video no job has processed, the name of its file, or of its folder for a video.<ext> in a folder of its own, as the shelf names it (media.ListVideos).
func (a *app) libraryOriginalName(item films.Film) string {
	if item.JobID != "" {
		if job, ok := a.library.Find(item.JobID); ok {
			return jobName(job)
		}
	}
	return displayVideoName(item.VideoPath)
}
