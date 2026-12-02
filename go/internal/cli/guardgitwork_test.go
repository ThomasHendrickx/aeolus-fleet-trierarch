package cli

import (
	"context"
	"strings"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardrules"
)

// readOnlyRules are delivered rules whose one set denies commit and discard-work.
const readOnlyRules = `{"fleetId":"flt_01m3tb1zgr5h2ffee12xnch8sv","pluginShipId":"shp_01m6jyczpnpp5c0vxh54c966cz","shipId":"` + guardedShip + `","settingsVersion":3,"oversightGraceSeconds":30,"sets":[{"name":"read-only","repository":"fleet/rules","commit":"8d41e07aa1","file":"read-only.yaml","floor":false,"rules":{"git":{"deny":["commit","discard-work"]}}}]}`

func TestDeliveredRulesThatDenyCommitAndDiscardWorkRefuseThem(t *testing.T) {
	machine, at, folder := aGuardedShip(t, "")
	keeper := guardrules.Keeper{
		Identity: guardrules.Identity{FleetID: "flt_01m3tb1zgr5h2ffee12xnch8sv", PluginShipID: "shp_01m6jyczpnpp5c0vxh54c966cz"},
		Store:    guardfile.Store{Guards: at.Guard},
	}
	if outcome, err := keeper.Accept(context.Background(), "shp_01m6jyczpnpp5c0vxh54c966cz", readOnlyRules); err != nil || outcome != guardrules.Applied {
		t.Fatalf("Accept(read-only rules) = %v, %v, want applied", outcome, err)
	}

	for command, want := range map[string]string{
		"git commit -m x": "Refused by the guard: git.deny commit, in read-only @ 8d41e07.",
		"git stash":       "Refused by the guard: git.deny discard-work, in read-only @ 8d41e07.",
	} {
		t.Run(command, func(t *testing.T) {
			_, stderr, code := guardCheck(machine, guardedShip, aHookCall(t, folder, "Bash", map[string]any{"command": command}))
			if code != 2 || strings.TrimSpace(stderr) != want {
				t.Fatalf("guard check(%s) = %q, %d, want %q and exit 2", command, stderr, code, want)
			}
		})
	}
}
