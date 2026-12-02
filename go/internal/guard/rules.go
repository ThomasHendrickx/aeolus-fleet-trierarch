package guard

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Set is one resolved rule set of the rules message (design 4.4): its name,
// where it was read and its rules, the inner rules block of 4.1.
type Set struct {
	Name       string `json:"name"`
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	File       string `json:"file"`
	Floor      bool   `json:"floor"`
	Rules      Rules  `json:"rules"`
}

// Rules are the four rule types of a rule set, each optional.
type Rules struct {
	Commands   CommandRules    `json:"commands"`
	Git        GitRules        `json:"git"`
	WritePaths PathRules       `json:"writePaths"`
	Tools      ToolRules       `json:"tools"`
	Background BackgroundRules `json:"background"`
}

// CommandRules deny commands, or allow only the listed ones when Allow is not empty.
type CommandRules struct {
	Deny  []CommandRule `json:"deny"`
	Allow []CommandRule `json:"allow"`
}

// CommandRule names a command and optional literal arguments. In a deny rule,
// a final bare option can match anywhere after the preceding arguments.
type CommandRule struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
}

// GitRules deny git actions and constrain push destinations.
type GitRules struct {
	Deny []string  `json:"deny"`
	Push PushRules `json:"push"`
}

// PushRules deny matching destinations and require a match when Allow is nonempty.
type PushRules struct {
	Allow []PushDestination `json:"allow"`
	Deny  []PushDestination `json:"deny"`
}

// PushDestination names a remote and a branch. In a rule, both are globs.
type PushDestination struct {
	Remote string `json:"remote"`
	Branch string `json:"branch"`
}

// PathRules narrow where writes go, as globs relative to the ship's repositories.
type PathRules struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

// ToolRules deny tool kinds, or allow only the listed ones when Allow is not empty.
type ToolRules struct {
	Deny  []string `json:"deny"`
	Allow []string `json:"allow"`
}

// BackgroundRules refuse a call that starts a background process when Deny is
// true (design 7.1).
type BackgroundRules struct {
	Deny bool `json:"deny"`
}

// decodeSets reads the kept sets, refusing a field the rule set file does not
// have and a git action off the closed list of 4.1.
func decodeSets(raw []json.RawMessage) ([]Set, error) {
	sets := make([]Set, 0, len(raw))
	for index, entry := range raw {
		decoder := json.NewDecoder(bytes.NewReader(entry))
		decoder.DisallowUnknownFields()
		var set Set
		if err := decoder.Decode(&set); err != nil {
			return nil, fmt.Errorf("decode set %d: %w", index, err)
		}
		for _, action := range set.Rules.Git.Deny {
			if !gitActions[action] {
				return nil, fmt.Errorf("decode set %d: git action %q is not on the closed list", index, action)
			}
		}
		sets = append(sets, set)
	}
	return sets, nil
}
