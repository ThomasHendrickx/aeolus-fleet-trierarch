// Package permissions is Claude Code's permission tool, one entrance of the approval check (aeolus-fleet docs/design/approval-path,
// section 4.6): it answers each call at once with the check's verdict, holds nothing and streams nothing, whatever the owner's kind.
package permissions

import (
	"context"
	"encoding/json"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
)

// Server is Claude Code's private permission MCP server name.
const Server = "aeolus-permissions"

// unreachable is the denial when the approval check cannot be reached: nothing is allowed without it.
const unreachable = "the approval check could not be reached: nobody is asked"

// Request is the call Claude Code asks about, unchanged.
type Request struct {
	Tool  string          `json:"tool_name"`
	UseID string          `json:"tool_use_id"`
	Input json.RawMessage `json:"input"`
}

// Decision is the JSON Claude Code reads from one text content. A grant adds no session rule of Claude Code's own: a session grant
// answers allow each time Claude Code asks.
type Decision struct {
	Behavior     string          `json:"behavior"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

// Checker is the approval check.
type Checker interface {
	Check(ctx context.Context, ship string, call approval.Call, trigger approval.Trigger) approval.Verdict
}

// decide runs the check on the exact Claude Code call: allow with its input unchanged, or deny with the check's reason.
func decide(ctx context.Context, check Checker, ship string, request Request) Decision {
	verdict := check.Check(ctx, ship, approval.Call{Harness: "claude-code", Tool: request.Tool, Input: request.Input}, approval.HarnessPermission)
	if verdict.IsAllowed {
		return Decision{Behavior: "allow", UpdatedInput: request.Input}
	}
	return Decision{Behavior: "deny", Message: verdict.Reason}
}
