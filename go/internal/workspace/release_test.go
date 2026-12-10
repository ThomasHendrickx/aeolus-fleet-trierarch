package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// aReleasedShipFolder is the entry of a ship crewed in a ship folder of the main repository and the sub-repositories given, with
// its folder.
func aReleasedShipFolder(t *testing.T, places Places, main string, subRepositories ...string) reconciler.Entry {
	t.Helper()
	entry := aShipFolderOf(places, main, subRepositories...)
	folder, err := places.Prepare(entry, "scout")
	if err != nil {
		t.Fatal(err)
	}
	entry.Folder = folder
	return entry
}

func sameReport(t *testing.T, got reconciler.ReleaseReport, want reconciler.ReleaseReport) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		gotText, _ := json.Marshal(got)
		wantText, _ := json.Marshal(want)
		t.Fatalf("ReleaseReport = %s, want %s", gotText, wantText)
	}
}

func listedReport(repositories ...reconciler.ReleasedRepository) reconciler.ReleaseReport {
	if repositories == nil {
		repositories = []reconciler.ReleasedRepository{}
	}
	return reconciler.ReleaseReport{State: "listed", Repositories: repositories}
}

// 8.3.2: each file no commit holds, relative to its repository, modified, deleted or untracked.
func TestAReleaseReportListsTheModifiedDeletedAndUntrackedFilesOfEachRepositoryRelativeToIt(t *testing.T) {
	places, _ := shipFolderPlaces(t)
	entry := aReleasedShipFolder(t, places, "aeolus-fleet", "tools")
	main := filepath.Join(entry.Folder, MainFolder)
	writeIn(t, main, "gone.md", "to be deleted\n")
	gitIn(t, "-C", main, "add", "gone.md")
	gitIn(t, "-C", main, "commit", "-q", "-m", "gone")
	writeIn(t, main, "aeolus-fleet.md", "changed\n")
	if err := os.Remove(filepath.Join(main, "gone.md")); err != nil {
		t.Fatal(err)
	}
	writeIn(t, main, "new draft.txt", "untracked\n")
	mkdir(t, filepath.Join(main, "notes"))
	writeIn(t, filepath.Join(main, "notes"), "deep.md", "untracked in a folder\n")
	writeIn(t, filepath.Join(entry.Folder, SubRepositoriesFolder, "tools"), "draft.md", "draft\n")

	report := places.ReleaseReport(context.Background(), entry)

	sameReport(t, report, listedReport(
		reconciler.ReleasedRepository{Repository: "aeolus-fleet", Files: []reconciler.ReleasedFile{
			{Path: "aeolus-fleet.md", Change: "modified"},
			{Path: "gone.md", Change: "deleted"},
			{Path: "new draft.txt", Change: "untracked"},
			{Path: "notes/deep.md", Change: "untracked"},
		}, Total: 4},
		reconciler.ReleasedRepository{Repository: "tools", Files: []reconciler.ReleasedFile{{Path: "draft.md", Change: "untracked"}}, Total: 1},
	))
}

func TestAReleaseReportOfACleanShipFolderListsEachRepositoryWithNoFile(t *testing.T) {
	places, _ := shipFolderPlaces(t)
	entry := aReleasedShipFolder(t, places, "aeolus-fleet", "tools")

	report := places.ReleaseReport(context.Background(), entry)

	sameReport(t, report, listedReport(
		reconciler.ReleasedRepository{Repository: "aeolus-fleet", Files: []reconciler.ReleasedFile{}},
		reconciler.ReleasedRepository{Repository: "tools", Files: []reconciler.ReleasedFile{}},
	))
}

func TestAReleaseReportOfAShipCrewedBeforeTheShipFoldersListsItsWorktree(t *testing.T) {
	repository, ships := aRepository(t)
	before := t.TempDir()
	places := Places{Root: ships, Before: before, Repositories: map[string]string{"aeolus-fleet": repository}}
	folder := filepath.Join(before, "aeolus-fleet", "scout")
	gitIn(t, "-C", repository, "worktree", "add", "-q", "--detach", folder)
	writeIn(t, folder, "README.md", "changed\n")
	entry := reconciler.Entry{ShipID: "shp_scout", Folder: folder, Workspace: reconciler.Workspace{Kind: "repositories", Main: reconciler.RepositoryAt{Repository: "aeolus-fleet"}}, IsOldLayout: true}

	report := places.ReleaseReport(context.Background(), entry)

	sameReport(t, report, listedReport(reconciler.ReleasedRepository{Repository: "aeolus-fleet", Files: []reconciler.ReleasedFile{{Path: "README.md", Change: "modified"}}, Total: 1}))
}

func TestAReleaseReportOfAShipInAConfiguredFolderListsNoRepository(t *testing.T) {
	places, _ := shipFolderPlaces(t)
	entry := reconciler.Entry{ShipID: "shp_scout", Folder: t.TempDir(), Workspace: reconciler.Workspace{Kind: "folder", Name: "notes"}}

	report := places.ReleaseReport(context.Background(), entry)

	sameReport(t, report, listedReport())
}

// 8.3.2: at most 200 files are listed, with the total, and isCut once more are left out.
func TestAReleaseReportListsAtMostTwoHundredFilesWithTheirTotal(t *testing.T) {
	tests := []struct {
		files  int
		listed int
		isCut  bool
	}{
		{files: 200, listed: 200, isCut: false},
		{files: 201, listed: 200, isCut: true},
	}
	for _, test := range tests {
		t.Run(fmt.Sprintf("%d files", test.files), func(t *testing.T) {
			places, _ := shipFolderPlaces(t)
			entry := aReleasedShipFolder(t, places, "aeolus-fleet")
			main := filepath.Join(entry.Folder, MainFolder)
			for i := range test.files {
				writeIn(t, main, fmt.Sprintf("draft-%03d.md", i), "untracked\n")
			}

			report := places.ReleaseReport(context.Background(), entry)

			if report.State != "listed" || len(report.Repositories) != 1 {
				t.Fatalf("ReleaseReport of %d files = %+v, want one repository listed", test.files, report)
			}
			got := report.Repositories[0]
			if len(got.Files) != test.listed || got.Total != test.files || got.IsCut != test.isCut {
				t.Fatalf("ReleaseReport of %d files listed %d, total %d, isCut %t, want %d, %d, %t", test.files, len(got.Files), got.Total, got.IsCut, test.listed, test.files, test.isCut)
			}
			if last := got.Files[len(got.Files)-1]; last != (reconciler.ReleasedFile{Path: "draft-199.md", Change: "untracked"}) {
				t.Fatalf("ReleaseReport of %d files lists %+v last, want draft-199.md", test.files, last)
			}
		})
	}
}

// 8.3.3: when the trierarch cannot list, the report says not listed, with a one-line reason.
func TestAReleaseReportThatCannotBeListedSaysNotListedWithItsReason(t *testing.T) {
	tests := []struct {
		name   string
		entry  func(t *testing.T, places Places) reconciler.Entry
		reason string
	}{
		{
			name: "a worktree with no folder",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aShipFolderOf(places, "aeolus-fleet")
				return entry
			},
			reason: "worktree folder is missing",
		},
		{
			name: "a ship folder holding no main repository",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aShipFolderOf(places, "aeolus-fleet")
				entry.Folder = t.TempDir()
				return entry
			},
			reason: "worktree repositories could not be read",
		},
		{
			name: "a ship folder whose sub-repositories cannot be read",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aReleasedShipFolder(t, places, "aeolus-fleet", "tools")
				unreadable := filepath.Join(entry.Folder, SubRepositoriesFolder)
				if err := os.Chmod(unreadable, 0o000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(unreadable, 0o700) })
				return entry
			},
			reason: "worktree repositories could not be read",
		},
		{
			name: "a main repository that is no git worktree",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aReleasedShipFolder(t, places, "aeolus-fleet")
				if err := os.Remove(filepath.Join(entry.Folder, MainFolder, ".git")); err != nil {
					t.Fatal(err)
				}
				return entry
			},
			reason: "git status failed",
		},
		{
			name: "a worktree whose git folder is gone",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aReleasedShipFolder(t, places, "aeolus-fleet")
				writeIn(t, filepath.Join(entry.Folder, MainFolder), ".git", "gitdir: "+filepath.Join(t.TempDir(), "gone")+"\n")
				return entry
			},
			reason: "git status failed",
		},
		{
			name: "a file whose name is not UTF-8",
			entry: func(t *testing.T, places Places) reconciler.Entry {
				entry := aReleasedShipFolder(t, places, "aeolus-fleet")
				// macOS (APFS) refuses a name that is not UTF-8; where the file system refuses it, no worktree can hold
				// such a file, so the case has nothing to prove there.
				err := os.WriteFile(filepath.Join(entry.Folder, MainFolder, "draft-\xff.md"), []byte("untracked\n"), 0o644)
				if errors.Is(err, syscall.EILSEQ) {
					t.Skipf("this file system refuses a file name that is not UTF-8: %v", err)
				}
				if err != nil {
					t.Fatal(err)
				}
				return entry
			},
			reason: "git status failed",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			places, _ := shipFolderPlaces(t)

			report := places.ReleaseReport(context.Background(), test.entry(t, places))

			sameReport(t, report, reconciler.ReleaseReport{State: "notListed", Reason: test.reason})
		})
	}
}
