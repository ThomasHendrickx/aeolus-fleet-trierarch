package runpass

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

func aDirtyReport() *reconciler.ReleaseReport {
	return &reconciler.ReleaseReport{State: "listed", Repositories: []reconciler.ReleasedRepository{{
		Repository: "aeolus-fleet",
		Files:      []reconciler.ReleasedFile{{Path: "README.md", Change: "modified"}, {Path: "new draft.txt", Change: "untracked"}},
		Total:      2,
	}}}
}

// aReleasingPass is a pass whose scout is crewed and its request now releasing, with a home of its own for what it keeps.
func aReleasingPass(t *testing.T) *aPass {
	t.Helper()
	pass := aRunPass(t)
	pass.crewed(t)
	pass.pass.Paths = paths.Of(t.TempDir(), "")
	pass.fleet.requests = []reconciler.Request{aRequest("releasing")}
	return pass
}

func confirmedWith(t *testing.T, pass *aPass, want ...*reconciler.ReleaseReport) {
	t.Helper()
	if !reflect.DeepEqual(pass.fleet.confirmedReports, want) {
		got, _ := json.Marshal(pass.fleet.confirmedReports)
		wanted, _ := json.Marshal(want)
		t.Fatalf("confirmed with %s, want %s", got, wanted)
	}
}

func TestAReleaseConfirmsWithTheReportItListedBeforeTheWorktreeWasRemoved(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = aDirtyReport()

	pass.run(t)

	if !slices.Equal(pass.workspace.listedAfterRemovals, []int{0}) || !slices.Equal(pass.workspace.removed, []string{folder}) {
		t.Fatalf("listed after %v removals, removed %q, want listed once before the worktree's removal", pass.workspace.listedAfterRemovals, pass.workspace.removed)
	}
	confirmedWith(t, pass, aDirtyReport())
	if len(pass.store.state.Entries) != 0 {
		t.Fatalf("entries %+v, want none once confirmed", pass.store.state.Entries)
	}
}

// 8.3.3: when the trierarch cannot list, the report says not listed, with a one-line reason, and the release goes on.
func TestAReleaseWhoseWorktreeCannotBeListedReportsNotListedWithItsReasonAndGoesOn(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = &reconciler.ReleaseReport{State: "notListed", Reason: "git status failed"}

	pass.run(t)

	if !slices.Equal(pass.workspace.removed, []string{folder}) {
		t.Fatalf("removed %q, want the worktree removed", pass.workspace.removed)
	}
	confirmedWith(t, pass, &reconciler.ReleaseReport{State: "notListed", Reason: "git status failed"})
	if len(pass.store.state.Entries) != 0 {
		t.Fatalf("entries %+v, want none once confirmed", pass.store.state.Entries)
	}
}

// 8.3.6: a report core refuses is kept on the machine, and the confirmation is made again with the report not listed, naming the
// field.
func TestAReportCoreRefusesIsKeptOnTheMachineAndTheReleaseConfirmedNotListedNamingTheField(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = aDirtyReport()
	pass.fleet.refuseReport = func(report *reconciler.ReleaseReport) error {
		if report != nil && report.State == "listed" {
			return &fleet.ReleaseReportRefusal{Field: "releaseReport.repositories.0.files.0.change", Refusal: fleet.Refusal{Code: "BAD_REQUEST", Message: "✖ Invalid option"}}
		}
		return nil
	}

	pass.run(t)

	confirmedWith(t, pass, &reconciler.ReleaseReport{State: "notListed", Reason: "report refused: releaseReport.repositories.0.files.0.change"})
	text, err := os.ReadFile(filepath.Join(pass.pass.Paths.Home, "refused-release-reports", scout+".json"))
	if err != nil {
		t.Fatalf("the refused report is not kept: %v", err)
	}
	var kept reconciler.ReleaseReport
	if err := json.Unmarshal(text, &kept); err != nil || !reflect.DeepEqual(&kept, aDirtyReport()) {
		t.Fatalf("kept %s, want the refused report", text)
	}
	if len(pass.store.state.Entries) != 0 {
		t.Fatalf("entries %+v, want none once confirmed", pass.store.state.Entries)
	}
}

func TestAReportCoreRefusesForAnotherReasonIsKeptForTheNextPassAndNotKeptAsRefused(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = aDirtyReport()
	pass.fleet.refuseReport = func(*reconciler.ReleaseReport) error {
		return &fleet.Refusal{Code: "UNAVAILABLE", Message: "the fleet restarts"}
	}

	pass.run(t)

	if entry, ok := pass.store.state.Entries[scout]; !ok || !reflect.DeepEqual(entry.ReleaseReport, aDirtyReport()) {
		t.Fatalf("entries %+v, want scout kept with its report", pass.store.state.Entries)
	}
	if _, err := os.Stat(filepath.Join(pass.pass.Paths.Home, "refused-release-reports", scout+".json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a report core did not refuse was kept as refused: %v", err)
	}
}

func TestAConfirmationThatFailsIsMadeAgainOnTheNextPassWithTheReportListedBeforeTheWorktreeWent(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = aDirtyReport()
	pass.fleet.refuse = "confirm"
	pass.run(t)

	pass.fleet.refuse = ""
	pass.workspace.releaseReport = &reconciler.ReleaseReport{State: "notListed", Reason: "worktree folder is missing"}
	pass.run(t)

	confirmedWith(t, pass, aDirtyReport())
	if len(pass.store.state.Entries) != 0 {
		t.Fatalf("entries %+v, want none once confirmed", pass.store.state.Entries)
	}
}

func TestAReportThatCannotBeSavedLeavesTheWorktreeAndIsListedAgainOnTheNextPass(t *testing.T) {
	pass := aReleasingPass(t)
	pass.workspace.releaseReport = &reconciler.ReleaseReport{State: "notListed", Reason: "git status failed"}
	pass.store.refuseSave = func(state reconciler.State) error {
		if entry, ok := state.Entries[scout]; ok && entry.ReleaseReport != nil {
			return errors.New("the state file cannot be written")
		}
		return nil
	}

	pass.run(t)

	if len(pass.workspace.removed) != 0 || len(pass.fleet.confirmedReports) != 0 {
		t.Fatalf("removed %q, confirmed %d, want the worktree kept and nothing confirmed", pass.workspace.removed, len(pass.fleet.confirmedReports))
	}
	if entry, ok := pass.store.state.Entries[scout]; !ok || entry.ReleaseReport != nil {
		t.Fatalf("entries %+v, want scout kept without the report it could not save", pass.store.state.Entries)
	}

	pass.store.refuseSave = nil
	pass.workspace.releaseReport = aDirtyReport()
	pass.run(t)

	if !slices.Equal(pass.workspace.removed, []string{folder}) {
		t.Fatalf("removed %q, want the worktree removed", pass.workspace.removed)
	}
	confirmedWith(t, pass, aDirtyReport())
}
