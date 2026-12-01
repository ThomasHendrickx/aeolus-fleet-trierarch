package cli

import (
	"strings"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardrules"
)

func TestGuardCheckRequiresRefreshedRulesAfterUpgrade(t *testing.T) {
	legacy := strings.Replace(noPublishRules, `"oversightGraceSeconds":30,`, "", 1)
	machine, at, folder := aGuardedShip(t, legacy)
	call := aHookCall(t, folder, "Read", map[string]any{"file_path": "README.md"})
	if _, stderr, code := guardCheck(machine, guardedShip, call); code != 2 || !strings.Contains(stderr, "rules unreadable") {
		t.Fatalf("guard check with old rules = %q, exit %d, want refusal until the rules arrive", stderr, code)
	}

	const fleetID = "flt_01m3tb1zgr5h2ffee12xnch8sv"
	const pluginID = "shp_01m6jyczpnpp5c0vxh54c966cz"
	keeper := guardrules.Keeper{
		Identity: guardrules.Identity{FleetID: fleetID, PluginShipID: pluginID},
		Store:    guardfile.Store{Guards: at.Guard},
	}
	refreshed := strings.Replace(legacy, `"sets":`, `"oversightGraceSeconds":30,"sets":`, 1)
	if outcome, err := keeper.Accept(t.Context(), pluginID, refreshed); err != nil || outcome != guardrules.Applied {
		t.Fatalf("accept refreshed assignment = %v, %v, want applied", outcome, err)
	}
	if _, stderr, code := guardCheck(machine, guardedShip, call); code != 0 || stderr != "" {
		t.Fatalf("guard check with refreshed rules = %q, exit %d, want allow", stderr, code)
	}
}
