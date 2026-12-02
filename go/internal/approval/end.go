package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// End withdraws every request the ship asked or may have asked, its send's answer lost, and removes its requests and grants, as it is
// released, its request given back or no longer assigned here, or it is retired (approval path 4.3). Nothing expires by time. A request
// whose withdrawal fails is kept, and only it, so the next end withdraws it; the error says so.
func (a *Approvals) End(ctx context.Context, ship Ship) error {
	unlock := a.lock(ship.ID)
	defer unlock()
	state, err := a.Store.Load(ship.ID)
	if err != nil {
		return fmt.Errorf("read the approvals of %s to withdraw them: %w", ship.ID, err)
	}
	var kept []Request
	var failures []error
	for _, request := range state.Requests {
		if request.Question == nil {
			continue
		}
		if err := a.withdraw(ctx, ship, request.Question.ID); err != nil {
			kept = append(kept, request)
			failures = append(failures, err)
		}
	}
	if len(kept) == 0 {
		a.rootsRead.Delete(ship.ID)
		if err := a.Store.Remove(ship.ID); err != nil {
			return fmt.Errorf("remove the approvals of %s: %w", ship.ID, err)
		}
		return nil
	}
	if err := a.Store.Save(ship.ID, State{OwnerRoot: state.OwnerRoot, Requests: kept, Revision: state.Revision + 1}); err != nil {
		failures = append(failures, fmt.Errorf("keep the approvals of %s to withdraw: %w", ship.ID, err))
	}
	return fmt.Errorf("approvals of %s not all withdrawn: %w", ship.ID, errors.Join(failures...))
}

// Forget withdraws what it can and removes every request and grant of the ship whatever its withdrawals, as its crew token can no longer
// withdraw: the ship retired, which core withdraws itself, released elsewhere, or no longer assigned here.
func (a *Approvals) Forget(ctx context.Context, ship Ship) {
	if err := a.End(ctx, ship); err != nil {
		a.Log(fmt.Sprintf("%s (%s): %v", ship.Name, ship.ID, err))
	}
	unlock := a.lock(ship.ID)
	defer unlock()
	a.rootsRead.Delete(ship.ID)
	if err := a.Store.Remove(ship.ID); err != nil {
		a.Log(fmt.Sprintf("%s (%s): approvals not removed: %v", ship.Name, ship.ID, err))
	}
}

// NextLine is the first line the ship's session is still to be told; false when none waits.
func (a *Approvals) NextLine(ship string) (string, bool) {
	state, err := a.load(ship)
	if err != nil || len(state.Lines) == 0 {
		return "", false
	}
	return state.Lines[0], true
}

// LineHanded forgets the line once the session was handed it.
func (a *Approvals) LineHanded(ship string, line string) error {
	return a.update(ship, func(state *State) bool {
		if len(state.Lines) == 0 || state.Lines[0] != line {
			return false
		}
		state.Lines = state.Lines[1:]
		return true
	})
}

// Status is the ship's approvals as its crew status shows them (approval path 4.8): how many are open, the last 20 decided and the last
// 20 problems, newest first.
type Status struct {
	Open     int             `json:"open"`
	Recent   []RecentStatus  `json:"recent"`
	Problems []ProblemStatus `json:"problems"`
	// Revision changes whenever what the crew status shows does.
	Revision int `json:"-"`
}

// RecentStatus is one ended request in the crew status.
type RecentStatus struct {
	At        fleetTime  `json:"at"`
	Action    string     `json:"action"`
	Trigger   Trigger    `json:"trigger"`
	Outcome   string     `json:"outcome"`
	DecidedBy *DecidedBy `json:"decidedBy"`
	Chain     []string   `json:"chain"`
}

// ProblemStatus is one approval problem in the crew status: its request is not named.
type ProblemStatus struct {
	Kind      string    `json:"kind"`
	At        fleetTime `json:"at"`
	FirstAt   fleetTime `json:"firstAt"`
	Count     int       `json:"count"`
	Action    string    `json:"action"`
	Trigger   Trigger   `json:"trigger"`
	Cause     string    `json:"cause"`
	MessageID string    `json:"messageId,omitempty"`
}

// fleetTime is a time as the fleet takes it: ISO 8601 in UTC with milliseconds.
type fleetTime time.Time

func (t fleetTime) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Time(t).UTC().Format("2006-01-02T15:04:05.000Z"))
}

// Status reads the ship's approvals for its crew status.
func (a *Approvals) Status(ship string) (Status, error) {
	state, err := a.load(ship)
	if err != nil {
		return Status{}, err
	}
	status := Status{Open: len(state.Requests), Recent: []RecentStatus{}, Problems: []ProblemStatus{}, Revision: state.Revision}
	for _, problem := range state.Problems {
		status.Problems = append(status.Problems, ProblemStatus{Kind: problem.Kind, At: fleetTime(problem.At), FirstAt: fleetTime(problem.FirstAt), Count: problem.Count, Action: problem.Action, Trigger: problem.Trigger, Cause: problem.Cause, MessageID: problem.MessageID})
	}
	for _, recent := range state.Recent {
		status.Recent = append(status.Recent, RecentStatus{At: fleetTime(recent.At), Action: recent.Action, Trigger: recent.Trigger, Outcome: recent.Outcome, DecidedBy: recent.DecidedBy, Chain: recent.Chain})
	}
	return status, nil
}
