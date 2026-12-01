package runpass

import (
	"context"
	"fmt"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// Approvals are the approval check's state and asking (aeolus-fleet docs/design/approval-path, sections 4.3, 4.7 and 4.8).
type Approvals interface {
	// Run asks the owner for each request not sent yet and takes the answers to those sent.
	Run(ctx context.Context, ship approval.Ship)
	// End withdraws every request and removes every grant of the ship.
	End(ctx context.Context, ship approval.Ship)
	NextLine(ship string) (string, bool)
	LineHanded(ship string, line string) error
	Status(ship string) (approval.Status, error)
}

// Teller tells the idle session one line of the trierarch's own, marking its turn busy; false while its turn is not idle.
type Teller interface {
	Tell(entry reconciler.Entry, line string) (bool, error)
}

func shipOf(entry reconciler.Entry) approval.Ship {
	return approval.Ship{ID: entry.ShipID, Name: entry.ShipName}
}

// isAsking is whether the entry's session runs under its lease, so its approvals are asked and told.
func isAsking(entry reconciler.Entry) bool {
	return entry.State == "running" && entry.HasStarted && entry.Folder != "" && entry.CrewToken != ""
}

// askApprovals runs each running ship's approvals, never while a call waits: the check answers calls from their state alone.
func (p Pass) askApprovals(ctx context.Context, state reconciler.State) {
	if p.Approvals == nil {
		return
	}
	for _, shipID := range sortedIDs(state.Entries) {
		if entry := state.Entries[shipID]; isAsking(entry) {
			p.Approvals.Run(ctx, shipOf(entry))
		}
	}
}

// endApprovals withdraws the ship's requests and removes its grants as its request ends here: released, given back or no longer assigned.
// A session restart keeps them (AP6).
func (p Pass) endApprovals(ctx context.Context, entry reconciler.Entry) {
	if p.Approvals != nil {
		p.Approvals.End(ctx, shipOf(entry))
	}
}

// tellApprovals hands each idle session the next line of its approvals; a busy turn gets it after, at a later pass, as any message.
func (p Pass) tellApprovals(state reconciler.State) {
	if p.Approvals == nil {
		return
	}
	for _, shipID := range sortedIDs(state.Entries) {
		entry := state.Entries[shipID]
		if !isAsking(entry) {
			continue
		}
		line, ok := p.Approvals.NextLine(shipID)
		if !ok {
			continue
		}
		teller, ok := p.Harnesses[entry.Harness].(Teller)
		if !ok {
			continue
		}
		isTold, err := teller.Tell(entry, line)
		if err != nil {
			p.Log(fmt.Sprintf("%s (%s): an approval's line was not told: %v; the next pass tries again", nameOf(entry), shipID, err))
			continue
		}
		if !isTold {
			continue
		}
		if err := p.Approvals.LineHanded(shipID, line); err != nil {
			p.Log(fmt.Sprintf("%s (%s): an approval's line was told but not forgotten: %v", nameOf(entry), shipID, err))
		}
	}
}

// reportApprovals writes the crew status of each running ship whose approvals changed since it was last written, with its guard when it
// has one, since a status written without it clears it; the fleet client adds the approvals to every running status.
func (p Pass) reportApprovals(ctx context.Context, state reconciler.State) reconciler.State {
	if p.Approvals == nil {
		return state
	}
	for _, shipID := range sortedIDs(state.Entries) {
		entry := state.Entries[shipID]
		if !isAsking(entry) {
			continue
		}
		status, err := p.Approvals.Status(shipID)
		if err != nil || status.Revision == entry.ApprovalsReported {
			continue
		}
		crew := reconciler.Status{Status: entry.State, Attempt: len(entry.Exits), StartedAt: fleetTime(entry.Since)}
		if guarded, ok := p.guardStatusOf(ctx, entry); ok {
			err = p.GuardReports.ReportGuard(shipID, crew, guarded)
		} else {
			err = p.Fleet.WriteStatus(shipID, crew.Status, crew.Attempt, crew.StartedAt)
		}
		if err != nil {
			p.Log(fmt.Sprintf("The approvals of %s (%s) were not reported: %v; the next pass tries again", nameOf(entry), shipID, err))
			continue
		}
		entry.ApprovalsReported = status.Revision
		state = p.keptReported(state, entry)
	}
	return state
}
