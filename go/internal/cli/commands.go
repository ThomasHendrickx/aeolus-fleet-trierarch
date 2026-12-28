package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/style"
)

// Listed is a ship as `list` says it, in the shape today's trierarch answers.
type Listed struct {
	ShipID    string `json:"shipId"`
	State     string `json:"state"`
	Harness   string `json:"harness"`
	Workspace string `json:"workspace"`
	Folder    string `json:"folder,omitempty"`
	Since     string `json:"since"`
	// Restarts is how often its session exited within the restart window; for a cloud ship, the new crews given in it.
	Restarts int `json:"restarts"`
	// Session is a cloud ship's session on claude.ai, once known; none for a ship crewed on this computer.
	Session string `json:"session,omitempty"`
}

// list is the ships the trierarch crews, from its saved state.
func list(at paths.Paths, look style.Style) (answer, error) {
	saved, err := state.File{Path: at.State}.Load()
	if err != nil {
		return answer{}, err
	}
	listed := []Listed{}
	for _, entry := range saved.Entries {
		workspace := "folder " + entry.Workspace.Name
		if entry.Workspace.Kind == "repositories" {
			named := []string{}
			for _, each := range entry.Workspace.Repositories() {
				at := each.Repository
				if each.Ref != "" {
					at += " at " + each.Ref
				}
				named = append(named, at)
			}
			workspace = "repositories " + strings.Join(named, ", ")
		}
		listed = append(listed, Listed{ShipID: entry.ShipID, State: entry.State, Harness: entry.Harness, Workspace: workspace, Folder: entry.Folder, Since: entry.Since, Restarts: len(entry.Exits)})
	}
	cloudShips, err := cloudListed(at)
	if err != nil {
		return answer{}, err
	}
	listed = append(listed, cloudShips...)
	slices.SortFunc(listed, func(a, b Listed) int { return strings.Compare(a.ShipID, b.ShipID) })
	if len(listed) == 0 {
		return answer{data: listed, text: "No ship is crewed here."}, nil
	}
	rows := [][]string{{"SHIP", "STATE", "HARNESS", "WORKSPACE", "SINCE", "RESTARTS"}}
	for _, each := range listed {
		rows = append(rows, []string{each.ShipID, each.State, each.Harness, each.Workspace, each.Since, fmt.Sprint(each.Restarts)})
	}
	// A cloud ship's session is on claude.ai: the list says where, in a column only a computer with cloud ships has.
	if len(cloudShips) > 0 {
		rows[0] = append(rows[0], "SESSION")
		for index, each := range listed {
			rows[index+1] = append(rows[index+1], each.Session)
		}
	}
	widths := make([]int, len(rows[0]))
	for _, row := range rows {
		for column, cell := range row {
			widths[column] = max(widths[column], len(cell))
		}
	}
	lines := []string{}
	for at, row := range rows {
		cells := []string{}
		for column, cell := range row {
			toned := cell
			if column < len(row)-1 {
				toned += strings.Repeat(" ", widths[column]-len(cell))
			}
			switch {
			case at == 0:
				toned = look.Tone(style.Strong, toned)
			case column == stateColumn:
				toned = look.Tone(style.OfState(cell), toned)
			}
			cells = append(cells, toned)
		}
		lines = append(lines, strings.TrimRight(strings.Join(cells, "  "), " "))
	}
	return answer{data: listed, text: strings.Join(lines, "\n")}, nil
}

// stateColumn is the column of list that holds a ship's state.
const stateColumn = 1

// drive starts or restarts the service, and says once the new process said its version in running.json, 30 seconds at most.
func drive(at paths.Paths, machine Machine, done string, start func() error) (answer, error) {
	if err := start(); err != nil {
		return answer{}, err
	}
	said := []string{fmt.Sprintf("The trierarch %s; its sessions kept running.", done)}
	if !hasSaidItsVersion(machine.Service(at), at.Running, machine.Sleep) {
		said = append(said, notSaidYet)
	}
	return answer{data: map[string]any{"service": done, "said": said}, text: strings.Join(said, "\n")}, nil
}

// install is `install [--no-load]`: it writes the configuration's JSON Schema for this version, then installs the service and waits for the new process to say its version; with --no-load it only writes the service's file, as init and upgrade do. The answer is the service's status.
func install(at paths.Paths, machine Machine, isNoLoad bool) (answer, error) {
	if err := config.WriteSchema(at.ConfigSchema); err != nil {
		return answer{}, err
	}
	manager := machine.Service(at)
	start := manager.Install
	if isNoLoad {
		start = manager.Write
	}
	if err := start(); err != nil {
		return answer{}, err
	}
	hasSaid := isNoLoad || hasSaidItsVersion(manager, at.Running, machine.Sleep)
	status, err := manager.Status()
	if err != nil {
		return answer{}, err
	}
	said := fmt.Sprintf("Installed %s. Logs: %s", status.File, at.Logs)
	if !hasSaid {
		said += " " + notSaidYet
	}
	return answer{data: status, text: said}, nil
}

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// nameMaxLength is common's TRIERARCH_NAME_MAX_LENGTH.
const nameMaxLength = 100

// add is `add repository|folder <name> <path>` (#381): it adds a place the trierarch may crew ships in, and trusts it, in one step; adding a place is what trusts it. Then the service restarts so the trierarch reads it; its sessions run on under their holds.
func add(at paths.Paths, machine Machine, words []string) (answer, error) {
	kind, name, written := words[0], words[1], words[2]
	if !namePattern.MatchString(name) || len(name) > nameMaxLength {
		return answer{}, fmt.Errorf("%s is no name: lowercase letters, digits and hyphens", name)
	}
	path := written
	if path == "~" || strings.HasPrefix(path, "~/") {
		path = machine.HomeDirectory + path[1:]
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return answer{}, err
	}
	if kind == "repository" {
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			return answer{}, fmt.Errorf("%s is no git checkout", path)
		}
	} else if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return answer{}, fmt.Errorf("%s is no folder", path)
	}
	configuration, err := config.Load(at.Config)
	if err != nil {
		return answer{}, err
	}
	held, isRepository := configuration.Repositories[name]
	heldFolder, isFolder := configuration.Folders[name]
	if isFolder {
		held = config.Repository(heldFolder)
	}
	if (isRepository || isFolder) && (held.Path != path || (kind == "repository") != isRepository) {
		return answer{}, fmt.Errorf("%s names %s already: pick another name", name, held.Path)
	}
	if kind == "repository" {
		repository := configuration.Repositories[name]
		repository.Path = path
		configuration.Repositories[name] = repository
	} else {
		configuration.Folders[name] = config.Folder{Path: path}
	}
	if err := config.Write(at.Config, configuration); err != nil {
		return answer{}, err
	}
	said := []string{fmt.Sprintf("Added the %s %s (%s) to %s.", kind, name, path, at.Config)}
	trustedBy := []string{}
	if _, ok := configuration.Harnesses[claudeCode]; ok {
		if err := machine.ClaudeCode(machine.HomeDirectory, variable(machine.Environ, "CLAUDE_CONFIG_DIR")).Trust(path); err != nil {
			return answer{}, err
		}
		trustedBy = append(trustedBy, claudeCode)
		said = append(said, "Claude Code trusts it.")
	}
	if _, ok := configuration.Harnesses[codex]; ok {
		if err := machine.Codex().Trust([]string{path}); err != nil {
			said = append(said, fmt.Sprintf("Codex does not trust it: %v. The trierarch offers it once every harness trusts it: run this again when Codex runs.", err))
		} else {
			trustedBy = append(trustedBy, codex)
			said = append(said, "Codex trusts it.")
		}
	}
	report := map[string]any{"kind": kind, "name": name, "path": path, "trustedBy": trustedBy}
	manager := machine.Service(at)
	status, err := manager.Status()
	if err != nil {
		return answer{}, err
	}
	if !status.IsInstalled {
		said = append(said, "The service is not installed: run aeolus-trierarch init to run it.")
		report["service"], report["said"] = "notInstalled", said
		return answer{data: report, text: strings.Join(said, "\n")}, nil
	}
	if err := manager.Restart(); err != nil {
		return answer{}, errors.Join(errors.New("added, but the service did not restart"), err)
	}
	said = append(said, "The trierarch restarted to offer it; its sessions kept running.")
	if !hasSaidItsVersion(manager, at.Running, machine.Sleep) {
		said = append(said, notSaidYet)
	}
	report["service"], report["said"] = "restarted", said
	return answer{data: report, text: strings.Join(said, "\n")}, nil
}
