package cloud

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfiguration(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTheConfigurationInitWritesIsEnabledWithRoomForTenShips(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloud", "config.json")
	if err := WriteConfiguration(path, InitialConfiguration()); err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"enabled\": true,\n  \"caps\": {\n    \"ships\": 10\n  }\n}\n"
	if string(text) != want {
		t.Errorf("init writes %s, want %s", text, want)
	}
	loaded, err := LoadConfiguration(path)
	if err != nil {
		t.Fatal(err)
	}
	if loaded != (Configuration{Enabled: true, Caps: Caps{Ships: 10}}) {
		t.Errorf("LoadConfiguration() = %+v, want it enabled with 10 ships and the default cloud environment", loaded)
	}
}

func TestTheConfigurationNamesTheCloudEnvironmentItsSessionsStartIn(t *testing.T) {
	loaded, err := LoadConfiguration(writeConfiguration(t, `{"enabled": false, "caps": {"ships": 3}, "environment": "aeolus-ships"}`))
	if err != nil {
		t.Fatal(err)
	}
	if loaded != (Configuration{Enabled: false, Caps: Caps{Ships: 3}, Environment: "aeolus-ships"}) {
		t.Errorf("LoadConfiguration() = %+v", loaded)
	}
}

func TestTheConfigurationLoadsCloudPermissionModes(t *testing.T) {
	for _, mode := range []string{"auto", "acceptEdits"} {
		t.Run(mode, func(t *testing.T) {
			text := `{"enabled":true,"caps":{"ships":2},"permissionMode":"` + mode + `"}`
			loaded, err := LoadConfiguration(writeConfiguration(t, text))
			if err != nil {
				t.Fatal(err)
			}
			if loaded.PermissionMode != mode {
				t.Errorf("LoadConfiguration() permission mode = %q, want %q", loaded.PermissionMode, mode)
			}
		})
	}
}

func TestAConfigurationThatDoesNotFitIsRefusedWithWhy(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"no JSON", `enabled: true`, "is no JSON object"},
		{"no enabled", `{"caps": {"ships": 10}}`, "it has no enabled"},
		{"no caps", `{"enabled": true}`, "it has no caps"},
		{"no ships", `{"enabled": true, "caps": {}}`, "caps.ships is a whole number of at least 1"},
		{"zero ships", `{"enabled": true, "caps": {"ships": 0}}`, "caps.ships is a whole number of at least 1"},
		{"half a ship", `{"enabled": true, "caps": {"ships": 1.5}}`, "does not fit"},
		{"a running cap, which a cloud trierarch has none of", `{"enabled": true, "caps": {"ships": 2, "running": 2}}`, `unknown field "running"`},
		{"a key it does not know", `{"enabled": true, "caps": {"ships": 2}, "harnesses": {}}`, `unknown field "harnesses"`},
		{"an environment that is no name", `{"enabled": true, "caps": {"ships": 2}, "environment": ""}`, "environment is a name, or left out for the default one"},
		{"an environment that reads as a flag", `{"enabled": true, "caps": {"ships": 2}, "environment": "--model"}`, "environment is a name, or left out for the default one"},
		{"bypass permissions under a differently cased key", `{"enabled":true,"caps":{"ships":2},"PermissionMode":"bypassPermissions"}`, "permissionMode must be auto or acceptEdits"},
		{"empty permission mode", `{"enabled":true,"caps":{"ships":2},"permissionMode":""}`, "permissionMode must be auto or acceptEdits"},
		{"null permission mode", `{"enabled":true,"caps":{"ships":2},"permissionMode":null}`, "permissionMode must be auto or acceptEdits"},
		{"another Claude Code mode", `{"enabled":true,"caps":{"ships":2},"permissionMode":"default"}`, "permissionMode must be auto or acceptEdits"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			path := writeConfiguration(t, each.text)
			_, err := LoadConfiguration(path)
			if err == nil || !strings.Contains(err.Error(), each.want) || !strings.Contains(err.Error(), path) {
				t.Errorf("LoadConfiguration(%s) = %v, want a refusal naming the file and %q", each.text, err, each.want)
			}
		})
	}
}

func TestAMissingConfigurationSaysToRunInit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	_, err := LoadConfiguration(path)
	if err == nil || !strings.Contains(err.Error(), "run aeolus-trierarch init --cloud first") {
		t.Errorf("LoadConfiguration() = %v, want it to say to run init --cloud", err)
	}
}

func TestTheStateIsKeptForItsUserOnlyAndReadBackAsSaved(t *testing.T) {
	file := StateFile{Path: filepath.Join(t.TempDir(), "cloud", "state.json")}
	empty, err := file.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Entries) != 0 {
		t.Errorf("Load() before any save = %+v, want no entry", empty)
	}
	saved := State{Entries: map[string]Entry{"shp_1": {ShipID: "shp_1", ShipName: "scout-1", SettingsVersion: 2, Repository: "website", Ref: "main", Status: StatusRunning, Since: "2026-12-28T10:00:00.000Z", SessionID: "cse_1", SessionLink: "https://claude.ai/code/session_1", NewCrews: []string{"2026-12-28T10:00:00.000Z"}, Wake: &Wake{At: "2026-12-28T10:01:00.000Z", Waiting: 2}}}}
	if err := file.Save(saved); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file.Path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the state is kept with mode %o, want 600", info.Mode().Perm())
	}
	loaded, err := file.Load()
	if err != nil {
		t.Fatal(err)
	}
	got, want := loaded.Entries["shp_1"], saved.Entries["shp_1"]
	if got.SessionID != want.SessionID || got.Wake == nil || *got.Wake != *want.Wake || got.Status != want.Status || len(got.NewCrews) != 1 {
		t.Errorf("Load() = %+v, want %+v", got, want)
	}
}
