package approval

import (
	"encoding/json"
	"fmt"
	"testing"
)

func refused(reason string) Verdict { return Verdict{Reason: reason} }

var allowed = Verdict{IsAllowed: true}

// granted runs a call through the check, the owner's answer with the option, and the session's retry up to it.
func (f *fixture) granted(t *testing.T, call Call, option int) {
	t.Helper()
	f.check(t, call)
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, fmt.Sprintf(`{"questionId":%q,"option":%d}`, question.ID, option))
	f.run(t)
}

func TestACallWithNoGrantAndNoOpenRequestIsRecordedAndRefusedAsAsked(t *testing.T) {
	f := newFixture()
	if got := f.check(t, aBashCall("rm -rf build")); got != refused("asked your owner; a yes lets you retry this exact action") {
		t.Fatalf("check = %+v, want refused as asked", got)
	}
	if open := len(f.state(t).Requests); open != 1 {
		t.Fatalf("open requests = %d, want 1", open)
	}
}

func TestARetryWhileItsRequestIsOpenIsRefusedAsStillWaitingAndAsksNothingNew(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	if got := f.check(t, aBashCall("rm -rf build")); got != refused("still waiting for your owner on this exact action") {
		t.Fatalf("check = %+v, want still waiting", got)
	}
	if open := len(f.state(t).Requests); open != 1 {
		t.Fatalf("open requests = %d, want 1", open)
	}
}

func TestAnotherInputIsAnotherAction(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	if got := f.check(t, aBashCall("rm -rf dist")); got != refused("asked your owner; a yes lets you retry this exact action") {
		t.Fatalf("check = %+v, want a request of its own", got)
	}
}

func TestTheSameInputWrittenWithOtherKeyOrderAndSpacingIsTheSameAction(t *testing.T) {
	f := newFixture()
	f.check(t, Call{Harness: "claude-code", Tool: "Edit", Input: json.RawMessage(`{"file_path":"a","old_string":"x"}`)})
	if got := f.check(t, Call{Harness: "claude-code", Tool: "Edit", Input: json.RawMessage(`{ "old_string": "x", "file_path": "a" }`)}); got != refused("still waiting for your owner on this exact action") {
		t.Fatalf("check = %+v, want still waiting", got)
	}
}

func TestAOnceGrantAllowsTheExactCallOnceAndIsUsedUp(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("rm -rf build"), 1)
	if got := f.check(t, aBashCall("rm -rf build")); got != allowed {
		t.Fatalf("first retry = %+v, want allowed", got)
	}
	if got := f.check(t, aBashCall("rm -rf build")); got != refused("asked your owner; a yes lets you retry this exact action") {
		t.Fatalf("second retry = %+v, want asked again", got)
	}
}

func TestASessionGrantAllowsTheExactCallEveryTime(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	for try := 1; try <= 3; try++ {
		if got := f.check(t, aBashCall("npm publish")); got != allowed {
			t.Fatalf("retry %d = %+v, want allowed", try, got)
		}
	}
}

func TestAGrantAllowsNoOtherAction(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	if got := f.check(t, aBashCall("npm publish --force")); got.IsAllowed {
		t.Fatalf("check of another action = %+v, want refused", got)
	}
}

func TestNoPersonAtTheRootRefusesWithNobodyAskedAndRecordsNoRequest(t *testing.T) {
	f := newFixture()
	if err := f.store.Save(aShipID, State{OwnerRoot: "argo"}); err != nil {
		t.Fatal(err)
	}
	f.owners.owner = Owner{Kind: "argo", Root: "argo"}
	if got := f.check(t, aBashCall("rm -rf build")); got != refused("no person at the root of this ship's owner chain: nobody is asked") {
		t.Fatalf("check = %+v, want nobody asked", got)
	}
	state := f.state(t)
	if len(state.Requests) != 0 {
		t.Fatalf("open requests = %d, want none", len(state.Requests))
	}
	if len(state.Recent) != 1 || state.Recent[0].Outcome != "not-asked" {
		t.Fatalf("recent = %+v, want one not-asked", state.Recent)
	}
}

func TestAStaleArgoRootIsReadAgainAfterItsRefusalSoTheRetryIsAsked(t *testing.T) {
	f := newFixture()
	if err := f.store.Save(aShipID, State{OwnerRoot: "argo"}); err != nil {
		t.Fatal(err)
	}
	f.check(t, aBashCall("rm -rf build"))
	if got := f.check(t, aBashCall("rm -rf build")); got != refused("asked your owner; a yes lets you retry this exact action") {
		t.Fatalf("retry after the read = %+v, want asked", got)
	}
}

func TestAGrantIsKeptAcrossARestart(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	restarted := f.over(f.store)
	if got := restarted.Check(t.Context(), aShipID, aBashCall("npm publish"), HarnessPermission); got != allowed {
		t.Fatalf("check after a restart = %+v, want allowed", got)
	}
}

func TestAnOpenRequestIsKeptAcrossARestart(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	restarted := f.over(f.store)
	if got := restarted.Check(t.Context(), aShipID, aBashCall("rm -rf build"), HarnessPermission); got != refused("still waiting for your owner on this exact action") {
		t.Fatalf("check after a restart = %+v, want still waiting", got)
	}
}

func TestAFirstCallBeforeTheOwnerRootIsReadAsksNobodyAndReadsIt(t *testing.T) {
	f := newUnreadFixture()
	f.owners.owner = Owner{Kind: "argo", Root: "argo"}
	if got := f.check(t, aBashCall("npm publish")); got != refused("the approvals of this ship could not be read: nobody is asked") {
		t.Fatalf("check = %+v, want nobody asked", got)
	}
	state := f.state(t)
	if len(state.Requests) != 0 || state.OwnerRoot != "argo" {
		t.Fatalf("state = %+v, want no request and the root read", state)
	}
	if got := f.check(t, aBashCall("npm publish")); got != refused("no person at the root of this ship's owner chain: nobody is asked") {
		t.Fatalf("retry = %+v, want no person at the root", got)
	}
}

func TestReadingTheOwnerRootKeepsIt(t *testing.T) {
	f := newUnreadFixture()
	f.owners.owner = Owner{Kind: "argo", Root: "argo"}
	if err := f.approvals.ReadOwnerRoot(t.Context(), aShipID); err != nil {
		t.Fatal(err)
	}
	if root := f.state(t).OwnerRoot; root != "argo" {
		t.Fatalf("root = %q, want argo", root)
	}
}

func TestTheFirstRunAfterAStartReadsTheOwnerRootAgainWithNothingOpen(t *testing.T) {
	f := newFixture()
	f.owners.owner = Owner{Kind: "argo", Root: "argo"}
	f.run(t)
	if root := f.state(t).OwnerRoot; root != "argo" {
		t.Fatalf("root = %q, want argo read at the first run", root)
	}
}
