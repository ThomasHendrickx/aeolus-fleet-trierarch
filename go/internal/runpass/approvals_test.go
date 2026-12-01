package runpass

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// someApprovals stand in for the approval check's state and asking: each run and end, the lines waiting and the status's revision.
type someApprovals struct {
	fleet    *aFleet
	runs     []string
	lines    map[string][]string
	revision map[string]int
	onEnd    func(ship string)
}

func (a *someApprovals) Run(_ context.Context, ship approval.Ship) {
	a.runs = append(a.runs, ship.ID+" "+ship.Name)
}

func (a *someApprovals) End(_ context.Context, ship approval.Ship) {
	if a.onEnd != nil {
		a.onEnd(ship.ID)
	}
	a.fleet.calls = append(a.fleet.calls, "approvals end "+ship.ID)
}

func (a *someApprovals) NextLine(ship string) (string, bool) {
	if len(a.lines[ship]) == 0 {
		return "", false
	}
	return a.lines[ship][0], true
}

func (a *someApprovals) LineHanded(ship string, line string) error {
	if len(a.lines[ship]) > 0 && a.lines[ship][0] == line {
		a.lines[ship] = a.lines[ship][1:]
	}
	return nil
}

func (a *someApprovals) Status(ship string) (approval.Status, error) {
	return approval.Status{Revision: a.revision[ship]}, nil
}

func withApprovals(pass *aPass) *someApprovals {
	approvals := &someApprovals{fleet: pass.fleet, lines: map[string][]string{}, revision: map[string]int{}}
	pass.pass.Approvals = approvals
	return approvals
}

func TestARunningShipsApprovalsAreAskedAndAnsweredEachPass(t *testing.T) {
	pass := aRunPass(t)
	approvals := withApprovals(pass)
	pass.crewed(t)
	approvals.runs = nil

	pass.run(t)

	if !slices.Equal(approvals.runs, []string{scout + " scout"}) {
		t.Fatalf("runs = %q, want scout's", approvals.runs)
	}
}

func TestAReleaseWithdrawsTheShipsApprovalsAndRemovesItsGrantsBeforeItsLeaseEnds(t *testing.T) {
	pass := aRunPass(t)
	withApprovals(pass)
	pass.crewed(t)
	pass.fleet.requests = []reconciler.Request{aRequest("releasing")}

	pass.run(t)

	if !slices.Equal(pass.fleet.calls, []string{"approvals end " + scout, "release " + scout, "confirm " + scout}) {
		t.Fatalf("calls %q", pass.fleet.calls)
	}
}

func TestARequestGivenBackEndsItsApprovalsBeforeItGoes(t *testing.T) {
	pass := aRunPass(t)
	withApprovals(pass)

	pass.givenBack(t)

	ended := slices.Index(pass.fleet.calls, "approvals end "+scout)
	given := slices.IndexFunc(pass.fleet.calls, func(call string) bool { return strings.HasPrefix(call, "giveBack "+scout) })
	if ended < 0 || given < 0 || ended > given {
		t.Fatalf("calls %q, want the approvals ended before the give-back", pass.fleet.calls)
	}
}

func TestARequestNoLongerAssignedHereEndsItsApprovals(t *testing.T) {
	pass := aRunPass(t)
	withApprovals(pass)
	pass.crewed(t)
	pass.fleet.requests = nil

	pass.run(t)

	if !slices.Contains(pass.fleet.calls, "approvals end "+scout) {
		t.Fatalf("calls %q", pass.fleet.calls)
	}
}

func TestARestartOfTheSessionKeepsItsApprovals(t *testing.T) {
	pass := aRunPass(t)
	withApprovals(pass)
	pass.crewed(t)
	pass.sessions.observed = nil

	pass.run(t)

	if slices.Contains(pass.fleet.calls, "approvals end "+scout) {
		t.Fatalf("calls %q, want the approvals kept", pass.fleet.calls)
	}
}

const anApprovalLine = "Your owner allowed once: Run `rm -rf build`. Retry this exact action."

func TestAnApprovalsLineIsToldToTheIdleSessionOnce(t *testing.T) {
	pass := aRunPass(t)
	approvals := withApprovals(pass)
	pass.crewed(t)
	pass.harness.turns["/worktrees/aeolus-fleet/scout"] = reconciler.TurnIdle
	approvals.lines[scout] = []string{anApprovalLine}

	pass.run(t)
	pass.run(t)

	if told := slices.DeleteFunc(slices.Clone(pass.harness.handed), func(each string) bool { return !strings.HasPrefix(each, "tell ") }); !slices.Equal(told, []string{"tell " + anApprovalLine}) {
		t.Fatalf("handed %q, want the line told once", pass.harness.handed)
	}
}

func TestAnApprovalsLineWaitsForTheBusyTurnToEnd(t *testing.T) {
	pass := aRunPass(t)
	approvals := withApprovals(pass)
	pass.crewed(t)
	folder := "/worktrees/aeolus-fleet/scout"
	pass.harness.turns[folder] = reconciler.TurnBusy
	approvals.lines[scout] = []string{anApprovalLine}

	pass.run(t)
	if slices.Contains(pass.harness.handed, "tell "+anApprovalLine) {
		t.Fatalf("handed %q while the turn was busy", pass.harness.handed)
	}
	pass.harness.turns[folder] = reconciler.TurnIdle
	pass.run(t)

	if !slices.Contains(pass.harness.handed, "tell "+anApprovalLine) {
		t.Fatalf("handed %q, want the line once the turn ended", pass.harness.handed)
	}
}

func TestAChangeInTheApprovalsWritesTheCrewStatusOnce(t *testing.T) {
	pass := aRunPass(t)
	approvals := withApprovals(pass)
	pass.crewed(t)
	pass.run(t)
	pass.fleet.calls = nil
	approvals.revision[scout] = 1

	pass.run(t)
	pass.run(t)

	statuses := slices.DeleteFunc(slices.Clone(pass.fleet.calls), func(call string) bool { return !strings.HasPrefix(call, "status "+scout+" running") })
	if len(statuses) != 1 {
		t.Fatalf("calls %q, want one crew status for the change", pass.fleet.calls)
	}
}
