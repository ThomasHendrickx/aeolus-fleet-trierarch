// Package ended keeps the last masked end of each ship's session, and the end of each session given back.
package ended

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/secrets"
)

// Line is a whole masked event with its harness reading and own timestamp.
type Line struct {
	At   string `json:"at"`
	Kind string `json:"kind"`
	Tool string `json:"tool,omitempty"`
	Line string `json:"line"`
}

// Activity is the last event's kind, tool and time.
type Activity struct {
	Kind string `json:"kind"`
	Tool string `json:"tool,omitempty"`
	At   string `json:"at"`
}

// End is the evidence kept before a session's hold files go.
type End struct {
	EndedAt    string    `json:"endedAt"`
	StartedAt  string    `json:"startedAt"`
	ExitReason string    `json:"exitReason"`
	Harness    string    `json:"harness"`
	SessionID  string    `json:"sessionId"`
	Activity   *Activity `json:"activity"`
	Lines      []Line    `json:"lines"`
	// LinesError explains why lines could not safely be kept.
	LinesError string `json:"linesError,omitempty"`
}

// Path is where a ship's last end lives, beside ships/.
func Path(home, shipID string) string { return filepath.Join(home, "ended", shipID+".json") }

// Write atomically replaces the last end, readable by its user alone.
func Write(home, shipID string, end End) error {
	path := Path(home, shipID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create ended directory: %w", err)
	}
	data, err := json.Marshal(end)
	if err != nil {
		return fmt.Errorf("marshal last end: %w", err)
	}
	if err := secrets.WritePrivate(path, data); err != nil {
		return fmt.Errorf("write last end: %w", err)
	}
	return nil
}

// KeptGivenBack is how many given-back ends are kept, the newest.
const KeptGivenBack = 100

// GivenBackPath is where the end of a ship's session given back lives (#728), beside ended/: a give-back removes the ship's last end with its folder, and this one stays, so why it was given back can be read after.
func GivenBackPath(home, shipID string) string {
	return filepath.Join(home, "given-back", shipID+".json")
}

// WriteGivenBack keeps the end of a session given back, readable by its user alone, and only the newest KeptGivenBack.
func WriteGivenBack(home, shipID string, end End) error {
	path := GivenBackPath(home, shipID)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("create given-back directory: %w", err)
	}
	data, err := json.Marshal(end)
	if err != nil {
		return fmt.Errorf("marshal given-back end: %w", err)
	}
	if err := secrets.WritePrivate(path, data); err != nil {
		return fmt.Errorf("write given-back end: %w", err)
	}
	return pruneGivenBack(filepath.Dir(path))
}

// pruneGivenBack removes all but the newest KeptGivenBack ends.
func pruneGivenBack(folder string) error {
	entries, err := os.ReadDir(folder)
	if err != nil || len(entries) <= KeptGivenBack {
		return err
	}
	type kept struct {
		name    string
		touched time.Time
	}
	ends := make([]kept, 0, len(entries))
	for _, entry := range entries {
		if info, err := entry.Info(); err == nil {
			ends = append(ends, kept{entry.Name(), info.ModTime()})
		}
	}
	slices.SortFunc(ends, func(a, b kept) int { return b.touched.Compare(a.touched) })
	for _, old := range ends[min(KeptGivenBack, len(ends)):] {
		if err := os.Remove(filepath.Join(folder, old.name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove an older given-back end: %w", err)
		}
	}
	return nil
}

// Remove forgets the last end when the ship leaves this machine.
func Remove(home, shipID string) error {
	err := os.Remove(Path(home, shipID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
