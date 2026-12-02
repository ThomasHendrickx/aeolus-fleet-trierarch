package approval

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// inputLimit is how much of a call's input a request discloses (AP2).
const inputLimit = 4096

// summaryLimit is how long an action summary may be, in the UTF-16 units the fleet counts.
const summaryLimit = 500

// summary names the call's tool and concrete action, its credentials masked: what the owner, the crew status and the session's lines show.
func (a *Approvals) summary(call Call) string {
	var input struct {
		Command  string `json:"command"`
		Path     string `json:"file_path"`
		Notebook string `json:"notebook_path"`
	}
	_ = json.Unmarshal(call.Input, &input)
	text := call.Tool
	switch {
	case input.Command != "":
		text = "Run `" + input.Command + "`"
	case input.Path != "":
		text = call.Tool + " `" + input.Path + "`"
	case input.Notebook != "":
		text = call.Tool + " `" + input.Notebook + "`"
	}
	text = strings.Join(strings.Fields(a.Mask(text)), " ")
	if text == "" {
		text = "a call"
	}
	return cutUnits(text, summaryLimit)
}

// cutUnits cuts text to at most limit UTF-16 units, never inside a surrogate pair.
func cutUnits(text string, limit int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= limit {
		return text
	}
	units = units[:limit]
	if last := units[limit-1]; last >= 0xd800 && last <= 0xdbff {
		units = units[:limit-1]
	}
	return string(utf16.Decode(units))
}

// action is the call as the request discloses it (AP2): the whole input, its credentials masked, cut at 4 KB with how much was cut.
// Proposed: an input over 4 KB is disclosed as {"text": "<its JSON, cut>"}, since a cut object is no object.
func (a *Approvals) action(call Call) (map[string]any, int) {
	masked := a.Mask(string(call.Input))
	if len(masked) > inputLimit {
		end := inputLimit
		for end > 0 && !utf8.RuneStart(masked[end]) {
			end--
		}
		return map[string]any{"text": masked[:end]}, len(masked) - end
	}
	var input map[string]any
	if json.Unmarshal([]byte(masked), &input) != nil || input == nil {
		return map[string]any{"text": masked}, 0
	}
	return input, 0
}

// approvalOf is the request's approval field (approval path 4.1).
type approvalOf struct {
	RequestID string   `json:"requestId"`
	Ship      shipOf   `json:"ship"`
	Action    actionOf `json:"action"`
	Why       whyOf    `json:"why"`
	Trigger   Trigger  `json:"trigger"`
	Chain     []string `json:"chain"`
}

type shipOf struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type actionOf struct {
	Harness  string         `json:"harness"`
	Tool     string         `json:"tool"`
	Input    map[string]any `json:"input"`
	CutBytes int            `json:"cutBytes"`
}

type whyOf struct {
	Task *taskOf `json:"task"`
}

type taskOf struct {
	MessageID string `json:"messageId"`
	Headline  string `json:"headline"`
}

// question builds the request's question once: the fixed options, the pick deny, and the approval field.
func (a *Approvals) question(ship Ship, request Request, task Task) (Question, error) {
	input, cut := a.action(request.Call)
	why := whyOf{}
	if task.MessageID != "" {
		why.Task = &taskOf{MessageID: task.MessageID, Headline: cutUnits(a.Mask(task.Headline), summaryLimit)}
	}
	approval, err := json.Marshal(approvalOf{
		RequestID: request.RequestID,
		Ship:      shipOf(ship),
		Action:    actionOf{Harness: request.Call.Harness, Tool: request.Call.Tool, Input: input, CutBytes: cut},
		Why:       why,
		Trigger:   request.Trigger,
		Chain:     []string{ship.Name},
	})
	if err != nil {
		return Question{}, fmt.Errorf("build the approval of %s: %w", request.RequestID, err)
	}
	summary := a.summary(request.Call)
	context := "Ship: " + ship.Name + "\nAction: " + summary + "\nTool: " + request.Call.Tool + "\n"
	if why.Task != nil {
		context += "Task: " + why.Task.Headline + " (" + why.Task.MessageID + ")\n"
	} else {
		context += "Task: none handed\n"
	}
	context += "Trigger: " + triggerText(request.Trigger)
	return Question{ID: request.QuestionID, Title: cutUnits("Approve: "+summary+" (ship "+ship.Name+")", summaryLimit), Context: context, Approval: approval}, nil
}

func triggerText(trigger Trigger) string {
	if trigger.Kind == HarnessPermission.Kind {
		return "Claude Code's permission prompt"
	}
	return "guard ask rule " + trigger.Rule + " in " + trigger.Set + " @ " + trigger.Commit
}
