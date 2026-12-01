package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// End withdraws every request the ship sent and removes its requests and grants, as it is released, its request given back or no longer
// assigned here, or it is retired (approval path 4.3). Nothing expires by time. A withdrawal that fails is logged: core withdraws a
// retired ship's questions itself.
func (a *Approvals) End(ctx context.Context, ship Ship) {
	unlock := a.lock(ship.ID)
	defer unlock()
	state, err := a.Store.Load(ship.ID)
	if err != nil {
		a.Log(fmt.Sprintf("%s (%s): approvals not read to withdraw them: %v", ship.Name, ship.ID, err))
	}
	for _, request := range state.Requests {
		if request.MessageID != "" {
			a.withdraw(ctx, ship, request.QuestionID)
		}
	}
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

// Status is the ship's approvals as its crew status shows them (approval path 4.8): how many are open and the last 20 decided.
type Status struct {
	Open   int            `json:"open"`
	Recent []RecentStatus `json:"recent"`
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
	status := Status{Open: len(state.Requests), Recent: []RecentStatus{}, Revision: state.Revision}
	for _, recent := range state.Recent {
		status.Recent = append(status.Recent, RecentStatus{At: fleetTime(recent.At), Action: recent.Action, Trigger: recent.Trigger, Outcome: recent.Outcome, DecidedBy: recent.DecidedBy, Chain: recent.Chain})
	}
	return status, nil
}
