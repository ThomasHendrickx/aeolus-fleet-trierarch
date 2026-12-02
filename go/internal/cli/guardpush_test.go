package cli

import (
	"strings"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardrules"
)

func TestGuardCheckEnforcesThePushDestinationsDeliveredByThePlugin(t *testing.T) {
	machine, at, folder := aGuardedShip(t, "")
	const fleet = "flt_01m3tb1zgr5h2ffee12xnch8sv"
	const plugin = "shp_01m6jyczpnpp5c0vxh54c966cz"
	payload := `{"fleetId":"` + fleet + `","pluginShipId":"` + plugin + `","shipId":"` + guardedShip + `","settingsVersion":3,"oversightGraceSeconds":30,
		"sets":[{"name":"stage","repository":"fleet/rules","commit":"8d41e07aa1","file":"stage.yaml","floor":false,
		"rules":{"git":{"push":{"allow":[{"remote":"origin","branch":"run/*"}]}}}}]}`
	keeper := guardrules.Keeper{
		Identity: guardrules.Identity{FleetID: fleet, PluginShipID: plugin},
		Store:    guardfile.Store{Guards: at.Guard},
	}
	if outcome, err := keeper.Accept(t.Context(), plugin, payload); err != nil || outcome != guardrules.Applied {
		t.Fatalf("accept push rules = %v, %v, want applied", outcome, err)
	}

	call := aHookCall(t, folder, "Bash", map[string]any{"command": "git push origin HEAD:refs/heads/main"})
	output, stderr, code := guardCheck(machine, guardedShip, call)
	want := "Refused by the guard: git.push.allow lacks origin main, in stage @ 8d41e07."
	if code != 2 || !strings.Contains(output, `"permissionDecision":"deny"`) || strings.TrimSpace(stderr) != want {
		t.Fatalf("guard check = %q, %q, %d, want the deny, %q and exit 2", output, stderr, code, want)
	}
}
