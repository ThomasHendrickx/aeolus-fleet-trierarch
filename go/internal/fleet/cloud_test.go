package fleet

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// aFleetAt answers one path with the status and body, and keeps what was asked.
func aFleetAt(t *testing.T, path string, status int, body string) (Client, *map[string]any, *string) {
	t.Helper()
	asked := map[string]any{}
	bearer := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != path {
			http.NotFound(w, r)
			return
		}
		bearer = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&asked)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return Client{URL: server.URL, CrewToken: "aeolus_ct_v1_cloud"}, &asked, &bearer
}

func TestReadsACloudShipWholeFromFleetShip(t *testing.T) {
	client, asked, bearer := aFleetAt(t, "/api/v1/fleet/ship", http.StatusOK, `{
		"id": "shp_01m6jwb5xwnnezed207ddz58ep", "name": "scout-1", "status": "crewed",
		"location": {"kind": "CLOUD", "description": null},
		"lastSeenAt": "2026-12-28T10:04:05.000Z",
		"crewRequest": {"crewedBy": {"id": "shp_01m6jwb5xwnnezed207ddz58eq", "name": "cloud"}},
		"report": {"state": "working", "note": "crewed on Claude Code cloud", "details": {"cloudSession": {"id": "cse_01HJKLMNOPQRSTUVWXYZ"}}},
		"openDeliveries": 3, "inFlightDeliveries": 1
	}`)

	ship, err := client.CloudShip(shipID)

	if err != nil {
		t.Fatal(err)
	}
	want := CloudShip{Name: "scout-1", Status: "crewed", CrewedByID: "shp_01m6jwb5xwnnezed207ddz58eq", LastSeenAt: time.Date(2026, 12, 28, 10, 4, 5, 0, time.UTC), SessionID: "cse_01HJKLMNOPQRSTUVWXYZ", OpenDeliveries: 3, InFlightDeliveries: 1}
	if ship != want {
		t.Errorf("CloudShip() = %+v, want %+v", ship, want)
	}
	if got := mustJSON(*asked); got != mustJSON(map[string]any{"shipId": shipID}) {
		t.Errorf("asked %s, want the ship's id", got)
	}
	if *bearer != "Bearer aeolus_ct_v1_cloud" {
		t.Errorf("asked as %q, want the trierarch's own crew token", *bearer)
	}
}

func TestACloudShipThatAwaitsCrewHasNoCrewNoSessionAndWasNeverSeen(t *testing.T) {
	client, _, _ := aFleetAt(t, "/api/v1/fleet/ship", http.StatusOK, `{
		"name": "scout-1", "status": "awaitingCrew", "location": null, "lastSeenAt": null,
		"crewRequest": {"crewedBy": null}, "report": null, "openDeliveries": 2, "inFlightDeliveries": 0
	}`)

	ship, err := client.CloudShip(shipID)

	if err != nil {
		t.Fatal(err)
	}
	want := CloudShip{Name: "scout-1", Status: "awaitingCrew", OpenDeliveries: 2}
	if ship != want {
		t.Errorf("CloudShip() = %+v, want %+v", ship, want)
	}
}

func TestACloudShipWhoseReportStatesNoSessionHasNone(t *testing.T) {
	client, _, _ := aFleetAt(t, "/api/v1/fleet/ship", http.StatusOK, `{
		"name": "scout-1", "status": "crewed", "lastSeenAt": "2026-12-28T10:04:05.000Z",
		"crewRequest": {"crewedBy": {"id": "shp_01m6jwb5xwnnezed207ddz58eq", "name": "cloud"}},
		"report": {"state": "working", "note": null, "details": {"cloudSession": "not an object"}},
		"openDeliveries": 0, "inFlightDeliveries": 0
	}`)

	ship, err := client.CloudShip(shipID)

	if err != nil {
		t.Fatal(err)
	}
	if ship.SessionID != "" {
		t.Errorf("CloudShip() read the session id %q from details that state none", ship.SessionID)
	}
}

func TestRecrewAnswersTheNewSecretOfAShipAssignedToTheTrierarch(t *testing.T) {
	client, asked, bearer := aFleetAt(t, "/api/v1/fleet/recrew", http.StatusOK, `{"prompt": "...", "secret": "aeolus_sk_v1_new"}`)

	secret, err := client.Recrew(shipID)

	if err != nil {
		t.Fatal(err)
	}
	if secret != "aeolus_sk_v1_new" {
		t.Errorf("Recrew() = %q, want the new secret", secret)
	}
	if got := mustJSON(*asked); got != mustJSON(map[string]any{"shipId": shipID}) {
		t.Errorf("asked %s, want the ship's id", got)
	}
	if *bearer != "Bearer aeolus_ct_v1_cloud" {
		t.Errorf("asked as %q, want the trierarch's own crew token", *bearer)
	}
}

func TestAFleetThatRefusesRecrewAnswersItsRefusal(t *testing.T) {
	client, _, _ := aFleetAt(t, "/api/v1/fleet/recrew", http.StatusForbidden, `{"code":"FORBIDDEN","message":"needs fleet:manage"}`)

	_, err := client.Recrew(shipID)

	var refusal *Refusal
	if !errors.As(err, &refusal) || refusal.Code != "FORBIDDEN" {
		t.Errorf("Recrew() = %v, want the fleet's FORBIDDEN refusal", err)
	}
}

func TestARecrewThatAnswersNoSecretIsAFailure(t *testing.T) {
	client, _, _ := aFleetAt(t, "/api/v1/fleet/recrew", http.StatusOK, `{}`)

	if _, err := client.Recrew(shipID); err == nil {
		t.Error("Recrew() answered no secret without a failure")
	}
}
