package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
)

// Files keep each ship's approvals in `approvals/` of its guard folder: outside the worktree, kept across restarts, and protected as
// the guard's own state is, since guard check refuses every write to that folder.
type Files struct {
	// Guards is the folder of the ships' guard folders.
	Guards string
}

func (f Files) folder(ship string) (string, error) {
	if !crew.IsShipID(ship) {
		return "", fmt.Errorf("invalid approvals ship id")
	}
	return filepath.Join(guardfile.Folder(f.Guards, ship), "approvals"), nil
}

// Load reads the ship's approvals; none when it holds none.
func (f Files) Load(ship string) (State, error) {
	var state State
	folder, err := f.folder(ship)
	if err != nil {
		return state, err
	}
	text, err := os.ReadFile(filepath.Join(folder, "approvals.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	return state, json.Unmarshal(text, &state)
}

// Save replaces the ship's approvals whole, so a reader never sees half of them.
func (f Files) Save(ship string, state State) error {
	folder, err := f.folder(ship)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	text, err := json.Marshal(state)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(folder, "approvals-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temporary.Name())
	if _, err := temporary.Write(text); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporary.Name(), filepath.Join(folder, "approvals.json"))
}

// Remove removes the ship's approvals and nothing else of its guard folder.
func (f Files) Remove(ship string) error {
	folder, err := f.folder(ship)
	if err != nil {
		return err
	}
	return os.RemoveAll(folder)
}
