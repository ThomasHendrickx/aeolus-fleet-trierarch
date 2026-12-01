package permissions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
)

// checker answers every call with its verdict and keeps the calls it checked.
type checker struct {
	verdict approval.Verdict
	checked []approval.Call
}

func (c *checker) Check(_ context.Context, _ string, call approval.Call, trigger approval.Trigger) approval.Verdict {
	if trigger != approval.HarnessPermission {
		return approval.Verdict{Reason: "wrong trigger"}
	}
	c.checked = append(c.checked, call)
	return c.verdict
}

func aChannel(t *testing.T, check *checker) (*Channel, string) {
	t.Helper()
	folder, err := os.MkdirTemp("", "permissions-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(folder) })
	socket := filepath.Join(folder, "p.sock")
	channel, err := Listen(socket, func(ship, token string) bool { return ship == "scout" && token == "session-token" }, check)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = channel.Close() })
	return channel, socket
}

var aBashRequest = Request{Tool: "Bash", UseID: "toolu_1", Input: json.RawMessage(`{"command":"rm -rf build"}`)}

func TestThePermissionToolIsAnsweredAtOnceWithTheApprovalChecksRefusal(t *testing.T) {
	check := &checker{verdict: approval.Verdict{Reason: approval.ReasonAsked}}
	_, socket := aChannel(t, check)
	got := (Client{Socket: socket, Token: "session-token"}).Ask(context.Background(), "scout", aBashRequest)
	if got.Behavior != "deny" || got.Message != "asked your owner; a yes lets you retry this exact action" || got.UpdatedPermissions != nil {
		t.Fatalf("decision = %+v, want the check's refusal", got)
	}
	if len(check.checked) != 1 || check.checked[0].Harness != "claude-code" || check.checked[0].Tool != "Bash" || string(check.checked[0].Input) != `{"command":"rm -rf build"}` {
		t.Fatalf("checked = %+v, want the exact Claude Code call", check.checked)
	}
}

func TestAGrantAllowsTheCallUnchangedAndAddsNoSessionRule(t *testing.T) {
	_, socket := aChannel(t, &checker{verdict: approval.Verdict{IsAllowed: true}})
	got := (Client{Socket: socket, Token: "session-token"}).Ask(context.Background(), "scout", aBashRequest)
	text, _ := json.Marshal(got)
	if string(text) != `{"behavior":"allow","updatedInput":{"command":"rm -rf build"}}` {
		t.Fatalf("decision = %s, want allow with the input unchanged and no session rule", text)
	}
}

func TestThePrivateChannelRefusesAnotherShipsTokenAndFailsClosedWhenDown(t *testing.T) {
	check := &checker{verdict: approval.Verdict{IsAllowed: true}}
	channel, socket := aChannel(t, check)
	if got := (Client{Socket: socket, Token: "session-token"}).Ask(context.Background(), "builder", aBashRequest); got.Behavior != "deny" {
		t.Fatalf("another ship = %+v, want deny", got)
	}
	if len(check.checked) != 0 {
		t.Fatalf("checked = %d, want no call of an unauthorized ship", len(check.checked))
	}
	if err := channel.Close(); err != nil {
		t.Fatal(err)
	}
	if got := (Client{Socket: socket, Token: "session-token"}).Ask(context.Background(), "scout", aBashRequest); got.Behavior != "deny" || got.Message != "the approval check could not be reached: nobody is asked" {
		t.Fatalf("down = %+v, want deny", got)
	}
}
