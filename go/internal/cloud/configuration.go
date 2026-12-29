// Package cloud is the trierarch for Claude Code cloud (docs/trierarch.md,
// "Claude Code cloud"): a process of the trierarch's binary that crews the
// ships assigned to its own trierarch ship with cloud sessions. It starts a
// session with the claude program, learns which session crews a ship from the
// ship's own report, wakes it with one line when a message waits, gives a ship
// whose crew was lost a new crew in the same session, and ends its part on a
// release. It runs no session on its computer, holds no ship's crew token and
// reads no session's files: what it cannot know of a cloud ship it leaves out.
package cloud

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/failedstarts"
)

// Harness is the harness a crew request names to be crewed on Claude Code cloud.
const Harness = "claude-code-cloud"

// InitialShips is the ships cap `init --cloud` writes.
const InitialShips = 10

// Configuration is the cloud trierarch's configuration, `~/.aeolus/trierarch/cloud/config.json`.
type Configuration struct {
	// Enabled false names the harness as switched off: new requests are given back, and the ships it crewed are still woken and released.
	Enabled bool `json:"enabled"`
	Caps    Caps `json:"caps"`
	// Environment is the cloud environment its sessions start in; the default one of its claude.ai login when empty.
	Environment string `json:"environment,omitempty"`
	// PermissionMode is auto or acceptEdits when configured; empty leaves the launch mode to Claude Code.
	PermissionMode string `json:"permissionMode,omitempty"`
}

// Caps is how many cloud ships it holds at once.
type Caps struct {
	Ships int `json:"ships"`
}

// InitialConfiguration is the configuration `init --cloud` writes.
func InitialConfiguration() Configuration {
	return Configuration{Enabled: true, Caps: Caps{Ships: InitialShips}}
}

// environmentPattern is a cloud environment's name as a word of a command line: it never reads as a flag.
var environmentPattern = regexp.MustCompile(`^[^-\s][^\n]*$`)

// LoadConfiguration reads the configuration at the path, refusing one that is missing, no JSON, or of another shape, with why.
func LoadConfiguration(path string) (Configuration, error) {
	text, err := os.ReadFile(path)
	if err != nil {
		return Configuration{}, fmt.Errorf("no configuration at %s: run aeolus-trierarch init --cloud first", path)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(text, &keys); err != nil {
		return Configuration{}, fmt.Errorf("the configuration at %s is no JSON object: %v", path, err)
	}
	for _, key := range []string{"enabled", "caps"} {
		if _, ok := keys[key]; !ok {
			return Configuration{}, fmt.Errorf("the configuration at %s does not fit: it has no %s", path, key)
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	var configuration Configuration
	if err := decoder.Decode(&configuration); err != nil {
		return Configuration{}, fmt.Errorf("the configuration at %s does not fit: %v", path, err)
	}
	if configuration.Caps.Ships < 1 {
		return Configuration{}, fmt.Errorf("the configuration at %s does not fit: caps.ships is a whole number of at least 1", path)
	}
	if _, isNamed := keys["environment"]; isNamed && !environmentPattern.MatchString(configuration.Environment) {
		return Configuration{}, fmt.Errorf("the configuration at %s does not fit: environment is a name, or left out for the default one", path)
	}
	// The JSON decoder matches keys case-insensitively, so validate any decoded mode.
	if _, isNamed := keys["permissionMode"]; isNamed || configuration.PermissionMode != "" {
		switch configuration.PermissionMode {
		case "auto", "acceptEdits":
		default:
			return Configuration{}, fmt.Errorf("the configuration at %s does not fit: permissionMode must be auto or acceptEdits, or left out", path)
		}
	}
	return configuration, nil
}

// WriteConfiguration writes the configuration, for its user only.
func WriteConfiguration(path string, configuration Configuration) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	text, err := json.MarshalIndent(configuration, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(text, '\n'), 0o600)
}

// The statuses of a cloud ship's crew, as its crew request states them.
const (
	StatusCrewing    = "crewing"
	StatusRunning    = "running"
	StatusRestarting = "restarting"
	StatusCrashed    = "crashed"
	StatusReleasing  = "releasing"
)

// State is what the cloud trierarch keeps, `~/.aeolus/trierarch/cloud/state.json`: an entry per ship it crews, and its failed
// starts. Never a secret and never a crew token.
type State struct {
	Entries map[string]Entry `json:"entries"`
	// FailedStarts are the failed starts since a start last succeeded (aeolus-fleet#853).
	FailedStarts *failedstarts.Starts `json:"failedStarts,omitempty"`
	// Refused are the requests the fleet did not take back, by ship, each at the settings version it was given back for.
	Refused map[string]int `json:"refused,omitempty"`
}

// Entry is a ship the cloud trierarch crews.
type Entry struct {
	ShipID          string `json:"shipId"`
	ShipName        string `json:"shipName,omitempty"`
	SettingsVersion int    `json:"settingsVersion"`
	Repository      string `json:"repository"`
	Ref             string `json:"ref,omitempty"`
	// Status is crewing, running, restarting, crashed or releasing, since Since.
	Status string `json:"status"`
	Since  string `json:"since"`
	// StartAskedAt is when the claude program was asked for the crew the session has yet to register: the start of a session, or
	// the crew line of a new crew. It is kept before the program is asked, so a process that stops meanwhile asks no second time.
	StartAskedAt string `json:"startAskedAt,omitempty"`
	// SessionID and SessionLink are the cloud session that crews the ship, once known.
	SessionID   string `json:"sessionId,omitempty"`
	SessionLink string `json:"sessionLink,omitempty"`
	// CrewLineAskedAt is when the claude program was asked to put the crew line into a new session, its second message. It is
	// kept before the program is asked, so a line whose outcome is not known goes in no second time; a refused one is asked again.
	CrewLineAskedAt string `json:"crewLineAskedAt,omitempty"`
	// StartedAt is when the session registered the crew it holds now.
	StartedAt string `json:"startedAt,omitempty"`
	// NewCrews are when each new crew after a lost one was given, within the restart window.
	NewCrews []string `json:"newCrews,omitempty"`
	// StartRefusals is how often in a row a start failed for this settings version before a session was asked for.
	StartRefusals int `json:"startRefusals,omitempty"`
	// Wake is the wake that is out: when it went and what waited then.
	Wake *Wake `json:"wake,omitempty"`
	// HeldSince is since when every pass saw the crew hold a delivery it took and did not confirm. One held through the wake
	// window waits: its hand-over failed in the VM, and the next prompt makes the plugin's hook take it again.
	HeldSince string `json:"heldSince,omitempty"`
	// FormerSessionID is the session that crewed the ship before, which has yet to be told it is released.
	FormerSessionID string `json:"formerSessionId,omitempty"`
	// NotApplied is the settings version the fleet let the trierarch give no new crew for, or took no give back of.
	NotApplied int `json:"notApplied,omitempty"`
}

// Wake is a wake line sent into a session: when it went, how many deliveries wait since, and when that number last dropped.
// Its window counts from the drop, and a ship is seen since its wake when the fleet saw it after the line went.
type Wake struct {
	At        string `json:"at"`
	Waiting   int    `json:"waiting"`
	DroppedAt string `json:"droppedAt,omitempty"`
}

// windowFrom is when the wake's window started: when what waits last dropped, or else when its line went.
func (w Wake) windowFrom() string {
	if w.DroppedAt != "" {
		return w.DroppedAt
	}
	return w.At
}

// StateFile is the state's file, readable by its user only and written whole.
type StateFile struct {
	Path string
}

// Load reads the state, the empty one when none was saved yet.
func (f StateFile) Load() (State, error) {
	state := State{Entries: map[string]Entry{}}
	text, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return State{}, err
	}
	if err := json.Unmarshal(text, &state); err != nil {
		return State{}, fmt.Errorf("the state at %s is no state: %w", f.Path, err)
	}
	if state.Entries == nil {
		state.Entries = map[string]Entry{}
	}
	return state, nil
}

// Save writes the state whole: to a file beside it, then moved over it, so a stop mid-write leaves the last state.
func (f StateFile) Save(state State) error {
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o700); err != nil {
		return err
	}
	text, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	written := f.Path + ".tmp"
	if err := os.WriteFile(written, append(text, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Chmod(written, 0o600); err != nil {
		return err
	}
	return os.Rename(written, f.Path)
}
