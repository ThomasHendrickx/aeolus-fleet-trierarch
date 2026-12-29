package cloud

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/failedstarts"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// ownReport is what the cloud trierarch's own ship reports.
type ownReport struct {
	State   string         `json:"state"`
	Note    string         `json:"note"`
	Details map[string]any `json:"details"`
}

// whyNotOffered is why the cloud trierarch offers its harness for no placement now: switched off, not signed in to claude.ai, or
// the starts of several ships failed in a row (aeolus-fleet#853). Empty while it offers it.
func (p *Pass) whyNotOffered(state State, isSignedIn bool, now time.Time) string {
	switch {
	case !p.Configuration.Enabled:
		return notOfferedSwitchedOff
	case !isSignedIn:
		return notOfferedNotSignedIn
	case state.FailedStarts != nil && !failedstarts.IsOffering(state.FailedStarts, now):
		return failedstarts.NotOfferedReason(*state.FailedStarts)
	}
	return ""
}

// shipsCapOf is the ships cap as reported: in its probe it has room for one start only, above the ships it holds, until a start
// decides (aeolus-fleet#853).
func (p *Pass) shipsCapOf(state State, now time.Time) int {
	ships := p.Configuration.Caps.Ships
	if !failedstarts.IsProbing(state.FailedStarts, now) {
		return ships
	}
	isStartUndecided := false
	for _, entry := range state.Entries {
		isStartUndecided = isStartUndecided || entry.Status == StatusCrewing || entry.Status == StatusRestarting
	}
	return failedstarts.ProbeShipsCap(len(state.Entries), ships, isStartUndecided)
}

// reportOf is the report of the state: only what the report's shape already has and a cloud trierarch can know. It names no
// machine, runtime, load, usage or login, and nothing as zero.
func (p *Pass) reportOf(state State, isSignedIn bool) ownReport {
	now := p.Now()
	running, crashed := 0, 0
	for _, entry := range state.Entries {
		switch entry.Status {
		case StatusRunning:
			running++
		case StatusCrashed:
			crashed++
		}
	}
	note := fmt.Sprintf("%d of %d running", running, p.Configuration.Caps.Ships)
	if crashed > 0 {
		note += fmt.Sprintf(", %d crashed", crashed)
	}
	harnesses, repositories := []map[string]any{}, []string{}
	notOffered := p.whyNotOffered(state, isSignedIn, now)
	if notOffered == "" {
		// The models have no default, as a machine reports Claude Code's: without one named, the session runs on the login's own.
		models, properties := p.Models(), map[string]any{}
		if len(models.Names) > 0 {
			properties[config.ModelOption] = map[string]any{"enum": models.Names}
		}
		flags := []string{}
		if mode := p.Configuration.PermissionMode; mode != "" {
			flags = append(flags, "--permission-mode", mode)
		}
		harness := map[string]any{
			"harness": Harness,
			"options": map[string]any{"type": "object", "properties": properties, "additionalProperties": false},
			"flags":   flags,
		}
		if p.ClaudeVersion != "" {
			harness["version"] = p.ClaudeVersion
			if models.ConfirmedAt != nil {
				harness["modelsConfirmedAt"] = models.ConfirmedAt
			}
		}
		harnesses = append(harnesses, harness)
		repositories = p.Repositories.Trusted()
		slices.Sort(repositories)
	} else {
		note += fmt.Sprintf(", %s not offered: %s", Harness, notOffered)
	}
	ships := p.shipsCapOf(state, now)
	details := map[string]any{
		"harnesses":  harnesses,
		"workspaces": map[string]any{"repositories": repositories, "folders": []string{}},
		// A cloud session runs for each ship it holds: its room for sessions is its room for ships.
		"caps":    map[string]int{"ships": ships, "running": ships},
		"kept":    []any{},
		"orphans": []any{},
		"version": p.Version,
	}
	if notOffered != "" {
		details["notOffered"] = []reconciler.NotOfferedHarness{{Harness: Harness, Reason: notOffered}}
	}
	reported := "idle"
	if running > 0 {
		reported = "working"
	}
	return ownReport{State: reported, Note: note, Details: details}
}

// report reports as the cloud trierarch's own ship, when the report differs from the last one sent.
func (p *Pass) report(state State, isSignedIn bool) error {
	report := p.reportOf(state, isSignedIn)
	text, err := json.Marshal(report)
	if err != nil {
		return err
	}
	if string(text) == p.lastReport {
		return nil
	}
	if err := p.Fleet.ReportSelf(report.State, report.Note, report.Details); err != nil {
		return fmt.Errorf("report as %s: %w", p.Self.Name, err)
	}
	p.lastReport = string(text)
	return nil
}
