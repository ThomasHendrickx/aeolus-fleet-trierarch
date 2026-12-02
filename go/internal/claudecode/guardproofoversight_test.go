package claudecode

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
	folder := filepath.Join(at.Ships, proofShipID, "repositories")
	if err := keepProofShip(t.Context(), at, proofEntry(proofShipID, folder), filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	refusals := guardfile.Refusals{Guards: at.Guard, ShipID: proofShipID}
	checker := guard.Checker{
		Sets:            guardfile.Sets{Store: guardfile.Store{Guards: at.Guard}, ShipID: proofShipID},
		Links:           guardfile.Links{},
		Refusals:        refusals,
		Now:             time.Now,
		LastFleetAnswer: (&state.FleetReachability{Path: at.FleetLastReached}).LastReached,
		Home:            root,
		Boundary:        guard.Boundary{ShipFolder: filepath.Dir(folder), Repositories: []string{folder}},
	}
	call := `{"session_id":"s1","cwd":"` + folder + `","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"touch ` + filepath.Join(folder, "shell-refused") + `"}}`

	answer := checker.Check(t.Context(), io.NopCloser(strings.NewReader(call)))

	if !strings.Contains(answer.Stdout+answer.Stderr, "Refused by the guard: commands.deny touch") {
		t.Fatalf("answer = %+v, want the call refused by commands.deny touch", answer)
	}
	kept, err := refusals.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(kept) != 1 || kept[0].Rule != "commands.deny touch" {
		t.Fatalf("refusals = %+v, want one by commands.deny touch", kept)
	}
}
