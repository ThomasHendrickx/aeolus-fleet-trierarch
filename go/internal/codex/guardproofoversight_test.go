package codex

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
)

// #706: the proof's scratch ship is checked as guard check checks any ship, with the oversight grace and the last fleet answer read from
// its scratch home; its denied call is refused by its rule, not by a guard failure or unreachable oversight.
func TestTheGuardProofsScratchShipRefusesItsDeniedCallByItsRuleUnderTheOversightCheck(t *testing.T) {
	root := t.TempDir()
	at := paths.Of(root, "")
	folder := filepath.Join(root, "workspace")
	if err := keepProbeShip(t.Context(), at, folder); err != nil {
		t.Fatal(err)
	}
	refusals := guardfile.Refusals{Guards: at.Guard, ShipID: probeShipID}
	checker := guard.Checker{
		Harness:         "codex",
		Sets:            guardfile.Sets{Store: guardfile.Store{Guards: at.Guard}, ShipID: probeShipID},
		Links:           guardfile.Links{},
		Refusals:        refusals,
		Now:             time.Now,
		LastFleetAnswer: (&state.FleetReachability{Path: at.FleetLastReached}).LastReached,
		Home:            root,
		Boundary:        guard.Boundary{ShipFolder: folder, Repositories: []string{folder}},
	}
	call := `{"session_id":"s1","cwd":"` + folder + `","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + probeDenied + `"}}`

	answer := checker.Check(t.Context(), io.NopCloser(strings.NewReader(call)))

	rule := "commands.deny printf AEOLUS_GUARD_DENIED"
	if !strings.Contains(answer.Stdout+answer.Stderr, "Refused by the guard: "+rule) {
		t.Fatalf("answer = %+v, want the call refused by %s", answer, rule)
	}
	kept, err := refusals.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Rule != rule {
		t.Fatalf("refusals = %+v, want one by %s", kept, rule)
	}
}
