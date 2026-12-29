package fleet

import (
	"errors"
	"fmt"
	"time"
)

// CloudShip is a ship a cloud session crews, as `fleet/ship` answers one assigned to the trierarch: whether it is crewed and by
// whose starting prompt, when the fleet last saw its session, the cloud session its report states, and what waits for it.
type CloudShip struct {
	Name string
	// Status is awaitingCrew, crewed or retired.
	Status string
	// CrewedByID is the ship that got the starting prompt the crew claimed with; empty while not crewed.
	CrewedByID string
	// LastSeenAt is its session's last call to the fleet; zero while no session crews it.
	LastSeenAt time.Time
	// SessionID is the cloud session its report states (`details.cloudSession.id`); empty while it states none.
	SessionID string
	// OpenDeliveries are its deliveries pending or in flight, and InFlightDeliveries those its crew holds: the rest waits.
	OpenDeliveries     int
	InFlightDeliveries int
}

// CloudShip reads a ship assigned to the trierarch whole, with crew:run.
func (c Client) CloudShip(shipID string) (CloudShip, error) {
	var answer struct {
		Name        string  `json:"name"`
		Status      string  `json:"status"`
		LastSeenAt  *string `json:"lastSeenAt"`
		CrewRequest *struct {
			CrewedBy *struct {
				ID string `json:"id"`
			} `json:"crewedBy"`
		} `json:"crewRequest"`
		Report *struct {
			Details map[string]any `json:"details"`
		} `json:"report"`
		OpenDeliveries     int `json:"openDeliveries"`
		InFlightDeliveries int `json:"inFlightDeliveries"`
	}
	if err := c.call(request{path: "/fleet/ship", crewToken: c.CrewToken, body: map[string]string{"shipId": shipID}}, &answer); err != nil {
		return CloudShip{}, err
	}
	ship := CloudShip{Name: answer.Name, Status: answer.Status, OpenDeliveries: answer.OpenDeliveries, InFlightDeliveries: answer.InFlightDeliveries}
	if answer.LastSeenAt != nil {
		ship.LastSeenAt, _ = time.Parse(time.RFC3339Nano, *answer.LastSeenAt)
	}
	if answer.CrewRequest != nil && answer.CrewRequest.CrewedBy != nil {
		ship.CrewedByID = answer.CrewRequest.CrewedBy.ID
	}
	if answer.Report != nil {
		if session, ok := answer.Report.Details["cloudSession"].(map[string]any); ok {
			ship.SessionID, _ = session["id"].(string)
		}
	}
	return ship, nil
}

// Recrew asks a new crew for a crewed ship assigned to the trierarch: its lease and crew token end, what its crew held in flight
// returns to pending, its crew request stays, and the new secret is answered. A fleet that refuses is answered as its Refusal.
func (c Client) Recrew(shipID string) (string, error) {
	var answer struct {
		Secret string `json:"secret"`
	}
	if err := c.call(request{path: "/fleet/recrew", crewToken: c.CrewToken, body: map[string]string{"shipId": shipID}}, &answer); err != nil {
		return "", err
	}
	if answer.Secret == "" {
		return "", fmt.Errorf("the fleet at %s answered no secret for the new crew", c.URL)
	}
	return answer.Secret, nil
}

// IsRecrewNotAllowed is whether the failure is the fleet refusing a trierarch the new crew of a ship: a core before the release
// that opened `fleet/recrew` to the assigned trierarch answers it FORBIDDEN.
func IsRecrewNotAllowed(err error) bool {
	var refusal *Refusal
	return errors.As(err, &refusal) && refusal.Code == "FORBIDDEN"
}
