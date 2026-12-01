package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const oversightRules = `{"fleetId":"flt_01m3tb1zgr5h2ffee12xnch8sv","pluginShipId":"shp_01m6jyczpnpp5c0vxh54c966cz","shipId":"` + guardedShip + `","settingsVersion":3,"oversightGraceSeconds":30,"sets":[]}`

func TestGuardCheckUsesTheKeptOversightGrace(t *testing.T) {
	for _, test := range []struct {
		name    string
		rules   string
		elapsed time.Duration
		refusal string
	}{
		{"at the grace limit", oversightRules, 30 * time.Second, ""},
		{"after the grace limit", oversightRules, 30*time.Second + time.Nanosecond, "Refused by the guard: oversight unreachable."},
		{"without any rules", "", time.Minute, "Refused by the guard: guard failed: rules unreadable."},
	} {
		t.Run(test.name, func(t *testing.T) {
			machine, at, folder := aGuardedShip(t, test.rules)
			reached := machine.Now().Add(-test.elapsed)
			if err := os.WriteFile(filepath.Join(at.Home, "fleet-last-reached"), []byte(reached.Format(time.RFC3339Nano)), 0o600); err != nil {
				t.Fatal(err)
			}
			_, stderr, code := guardCheck(machine, guardedShip, aHookCall(t, folder, "Read", map[string]any{"file_path": "README.md"}))
			if want := strings.TrimSpace(stderr); want != test.refusal || (code == 0) != (test.refusal == "") {
				t.Fatalf("guard check = %q, exit %d, want refusal %q", stderr, code, test.refusal)
			}
		})
	}
}

func TestGuardCheckLiftsTheOversightRefusalAfterReconnect(t *testing.T) {
	machine, at, folder := aGuardedShip(t, oversightRules)
	call := aHookCall(t, folder, "Read", map[string]any{"file_path": "README.md"})
	path := filepath.Join(at.Home, "fleet-last-reached")
	if err := os.WriteFile(path, []byte(machine.Now().Add(-time.Minute).Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := guardCheck(machine, guardedShip, call); code != 2 || !strings.Contains(stderr, "oversight unreachable") {
		t.Fatalf("guard check before reconnect = %q, exit %d, want oversight unreachable", stderr, code)
	}
	if err := os.WriteFile(path, []byte(machine.Now().Format(time.RFC3339Nano)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, stderr, code := guardCheck(machine, guardedShip, call); code != 0 || stderr != "" {
		t.Fatalf("guard check after reconnect = %q, exit %d, want allow", stderr, code)
	}
}
