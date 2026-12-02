package workspace

import (
	"bytes"
	"context"
	"path/filepath"
	"unicode/utf8"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// ReleaseReport lists the files no commit holds, through the same safe Git
// reads used for the worktree's other host-side inspections.
func (p Places) ReleaseReport(ctx context.Context, entry reconciler.Entry) reconciler.ReleaseReport {
	repositories := []reconciler.ReleasedRepository{}
	if entry.Workspace.Kind != "repositories" {
		return reconciler.ReleaseReport{State: "listed", Repositories: repositories}
	}
	if entry.Folder == "" {
		return reconciler.ReleaseReport{State: "notListed", Reason: "worktree folder is missing"}
	}
	folders := []string{entry.Folder}
	mainName := entry.MadeMain
	if mainName == "" {
		mainName = entry.Workspace.Main.Repository
	}
	if !entry.IsOldLayout {
		var err error
		folders, err = repositoryFoldersIn(entry.Folder)
		if err != nil || len(folders) == 0 || folders[0] != filepath.Join(entry.Folder, MainFolder) {
			return reconciler.ReleaseReport{State: "notListed", Reason: "worktree repositories could not be read"}
		}
	}
	for i, folder := range folders {
		name := mainName
		if i != 0 {
			name = filepath.Base(folder)
		}
		repository, ok := p.releasedRepository(ctx, name, folder)
		if !ok {
			return reconciler.ReleaseReport{State: "notListed", Reason: "git status failed"}
		}
		repositories = append(repositories, repository)
	}
	return reconciler.ReleaseReport{State: "listed", Repositories: repositories}
}

func (p Places) releasedRepository(ctx context.Context, name, folder string) (reconciler.ReleasedRepository, bool) {
	if gitFolder, err := ownGitFolderOf(folder); err != nil || gitFolder == "" {
		return reconciler.ReleasedRepository{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, timeLimit)
	defer cancel()
	as := reading{isClone: p.IsClone, limit: timeLimit}
	args := []string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--no-renames", "--ignore-submodules=all"}
	open := inFolder
	if p.IsClone {
		open = inClone
	}
	cmd, err := open(ctx, folder, as, args...)
	if err != nil {
		return reconciler.ReleasedRepository{}, false
	}
	out, err := cmd.Output()
	if err != nil {
		return reconciler.ReleasedRepository{}, false
	}

	const filesMax = 200
	repository := reconciler.ReleasedRepository{Repository: name, Files: []reconciler.ReleasedFile{}}
	for record := range bytes.SplitSeq(bytes.TrimSuffix(out, []byte{0}), []byte{0}) {
		if len(record) == 0 {
			continue
		}
		if len(record) < 4 || record[2] != ' ' {
			return reconciler.ReleasedRepository{}, false
		}
		repository.Total++
		if repository.Total > filesMax {
			continue
		}
		change := "modified"
		switch {
		case record[0] == '?' && record[1] == '?':
			change = "untracked"
		case record[0] == 'D' || record[1] == 'D':
			change = "deleted"
		}
		if !utf8.Valid(record[3:]) {
			return reconciler.ReleasedRepository{}, false
		}
		repository.Files = append(repository.Files, reconciler.ReleasedFile{Path: string(record[3:]), Change: change})
	}
	repository.IsCut = repository.Total > len(repository.Files)
	return repository, true
}
