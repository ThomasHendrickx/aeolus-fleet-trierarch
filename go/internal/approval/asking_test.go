package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func answerOf(question asked, option int) string {
	return fmt.Sprintf(`{"questionId":%q,"option":%d}`, question.ID, option)
}

// approvalSent is the approval field of the question, as the owner reads it.
func approvalSent(t *testing.T, question asked) map[string]any {
	t.Helper()
	var approval map[string]any
	if err := json.Unmarshal(question.Approval, &approval); err != nil {
		t.Fatal(err)
	}
	return approval
}

func TestTheRequestIsSentToTheDirectOwnerWithTheShipTheActionWhyTheTriggerAndTheChain(t *testing.T) {
	f := newFixture()
	f.asker.task = Task{MessageID: "msg_01m8s4rna3g26z83n019rpjr09", Headline: "Clean and rebuild the site"}
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	if question.OwnerID != anOwnerID {
		t.Fatalf("asked %s, want the direct owner %s", question.OwnerID, anOwnerID)
	}
	want := `{"action":{"cutBytes":0,"harness":"claude-code","input":{"command":"rm -rf build"},"tool":"Bash"},"chain":["build-7"],` +
		`"requestId":"00000000-0000-4000-8000-000000000001","ship":{"id":"shp_01m8s4rna3g26z83n019rpjr00","name":"build-7"},` +
		`"trigger":{"kind":"harness-permission"},"why":{"task":{"headline":"Clean and rebuild the site","messageId":"msg_01m8s4rna3g26z83n019rpjr09"}}}`
	if got, _ := json.Marshal(approvalSent(t, question)); string(got) != want {
		t.Fatalf("approval = %s, want %s", got, want)
	}
	if question.Title != "Approve: Run `rm -rf build` (ship build-7)" {
		t.Fatalf("title = %q", question.Title)
	}
}

func TestWithNoHandedTaskTheWhyIsNull(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("ls"))
	f.run(t)
	if why := approvalSent(t, f.asker.lastAsked(t))["why"]; fmt.Sprint(why) != "map[task:<nil>]" {
		t.Fatalf("why = %v, want a null task", why)
	}
}

func TestTheActionIsMaskedBeforeItLeavesTheComputer(t *testing.T) {
	f := newFixture()
	f.approvals.Mask = func(text string) string { return strings.ReplaceAll(text, "s3cret", "[masked]") }
	f.check(t, aBashCall("curl -H 'token: s3cret' example.org"))
	f.run(t)
	question := f.asker.lastAsked(t)
	if strings.Contains(string(question.Approval)+question.Title+question.Context, "s3cret") {
		t.Fatalf("the question discloses the secret: %s", question.Approval)
	}
}

func TestAnInputOver4KBIsCutSayingHowMuchWasCut(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall(strings.Repeat("a", 5000)))
	f.run(t)
	action, _ := approvalSent(t, f.asker.lastAsked(t))["action"].(map[string]any)
	// The input's JSON is {"command":"<5000 a>"}: 5014 bytes, cut to 4096.
	if action["cutBytes"] != float64(918) {
		t.Fatalf("cutBytes = %v, want 918", action["cutBytes"])
	}
}

func TestTheGrantComparesTheUnmaskedCall(t *testing.T) {
	f := newFixture()
	f.approvals.Mask = func(text string) string { return strings.ReplaceAll(text, "s3cret", "[masked]") }
	f.granted(t, aBashCall("login s3cret"), 1)
	if got := f.check(t, aBashCall("login [masked]")); got.IsAllowed {
		t.Fatalf("the masked call = %+v, want refused", got)
	}
	if got := f.check(t, aBashCall("login s3cret")); !got.IsAllowed {
		t.Fatalf("the exact call = %+v, want allowed", got)
	}
}

func TestAFailedSendIsRetriedWithTheSameQuestionAndKeepsTheRequestOpen(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 1
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	if failure := f.state(t).Requests[0].Failure; !strings.HasPrefix(failure, "asking its owner failed: ") {
		t.Fatalf("failure = %q, want asking its owner failed", failure)
	}
	f.run(t)
	if len(f.asker.asks) != 2 || f.asker.asks[0].ID != f.asker.asks[1].ID || string(f.asker.asks[0].Approval) != string(f.asker.asks[1].Approval) {
		t.Fatalf("asks = %+v, want the same question twice", f.asker.asks)
	}
	if request := f.state(t).Requests[0]; request.MessageID == "" || request.Failure != "" {
		t.Fatalf("request = %+v, want sent", request)
	}
}

func TestASentRequestIsNotSentAgain(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	f.run(t)
	if len(f.asker.asks) != 1 {
		t.Fatalf("asks = %d, want 1", len(f.asker.asks))
	}
}

func TestWhoamiIsReadBeforeEachSendAndARootTurnedArgoEndsTheRequestNotAsked(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.owners.owner = Owner{ShipID: anOwnerID, Name: "orchestrator", Kind: "agent", Root: "argo"}
	f.run(t)
	state := f.state(t)
	if len(f.asker.asks) != 0 || len(state.Requests) != 0 {
		t.Fatalf("asks = %d, open = %d, want nothing sent and nothing open", len(f.asker.asks), len(state.Requests))
	}
	if !slices.Equal(state.Lines, []string{"No person at the root of this ship's owner chain: Run `rm -rf build` was not asked."}) {
		t.Fatalf("lines = %q", state.Lines)
	}
	if state.Recent[0].Outcome != "not-asked" || state.OwnerRoot != "argo" {
		t.Fatalf("recent = %+v, root %q", state.Recent, state.OwnerRoot)
	}
}

func TestAnUnansweredWhoamiCountsAsAFailedSend(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.owners.err = errors.New("the fleet did not answer")
	f.run(t)
	if len(f.asker.asks) != 0 || !strings.HasPrefix(f.state(t).Requests[0].Failure, "asking its owner failed: ") {
		t.Fatalf("asks = %d, request = %+v", len(f.asker.asks), f.state(t).Requests[0])
	}
}

func TestAYesIsToldToTheSessionInOneLineAndRecorded(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("rm -rf build"), 1)
	state := f.state(t)
	if !slices.Equal(state.Lines, []string{"Your owner allowed once: Run `rm -rf build`. Retry this exact action."}) {
		t.Fatalf("lines = %q", state.Lines)
	}
	recent := state.Recent[0]
	if recent.Outcome != "allowed-once" || recent.DecidedBy == nil || *recent.DecidedBy != (DecidedBy{Kind: "person"}) || !slices.Equal(recent.Chain, []string{"build-7"}) {
		t.Fatalf("recent = %+v", recent)
	}
	if len(f.asker.taken) != 1 {
		t.Fatalf("taken = %v, want the answer taken before hand-over", f.asker.taken)
	}
}

func TestANoIsToldWithTheOwnersNoteAndGrantsNothing(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, fmt.Sprintf(`{"questionId":%q,"option":3,"note":"Not on main."}`, question.ID))
	f.run(t)
	state := f.state(t)
	if !slices.Equal(state.Lines, []string{"Your owner denied: Run `rm -rf build`. Not on main."}) || len(state.Grants) != 0 {
		t.Fatalf("lines = %q, grants = %+v", state.Lines, state.Grants)
	}
}

func TestANoteAloneDenies(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, fmt.Sprintf(`{"questionId":%q,"note":"Ask me tomorrow."}`, question.ID))
	f.run(t)
	if recent := f.state(t).Recent; len(recent) != 1 || recent[0].Outcome != "denied" {
		t.Fatalf("recent = %+v, want denied", recent)
	}
}

func TestTheSessionsAskedAndAnsweredEventsAreReportedWithTheTool(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("rm -rf build"), 2)
	if !slices.Equal(f.activities, []activityReport{{"asked", "Bash"}, {"answered", "Bash"}}) {
		t.Fatalf("activities = %+v", f.activities)
	}
}

// answered sends a request and puts an answer to it into the store, from the sender with the payload's fields after the question id.
func (f *fixture) answered(t *testing.T, sender string, fields string) asked {
	t.Helper()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, sender, fmt.Sprintf(`{"questionId":%q,%s}`, question.ID, fields))
	f.run(t)
	return question
}

// isStillOpen is whether the request stays open with its answer left for ordinary hand-over.
func (f *fixture) isStillOpen(t *testing.T) bool {
	t.Helper()
	return len(f.state(t).Requests) == 1 && len(f.state(t).Grants) == 0 && len(f.asker.taken) == 0 && len(f.asker.kept) == 1
}

func TestAnAnswerToAnotherQuestionIsLeftForOrdinaryHandOver(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	f.asker.replies = append(f.asker.replies, Reply{DeliveryID: "dlv_x", SenderShipID: anOwnerID, InReplyTo: "msg_other", Payload: `{"questionId":"00000000-0000-4000-8000-000000000099","option":1}`})
	f.run(t)
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v, taken %v kept %v", f.state(t), f.asker.taken, f.asker.kept)
	}
}

func TestAnAnswerNamingAnotherRequestIsNotCounted(t *testing.T) {
	f := newFixture()
	f.answered(t, anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000099","decidedBy":{"kind":"person"},"chain":["build-7"]}`)
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v", f.state(t))
	}
}

func TestAnAnswerFromAShipThatIsNotTheOwnerIsNotCounted(t *testing.T) {
	f := newFixture()
	f.answered(t, "shp_01m8s4rna3g26z83n019rpjr77", `"option":1`)
	if !f.isStillOpen(t) || len(f.asker.asks) != 1 {
		t.Fatalf("state = %+v, asks %d", f.state(t), len(f.asker.asks))
	}
}

func TestTheFormerOwnersAnswerIsNotCountedAndTheCurrentOwnerIsAskedAfresh(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	first := f.asker.lastAsked(t)
	f.owners.owner = Owner{ShipID: aNewOwnerID, Name: "thomas-phone", Kind: "person", Root: "person"}
	f.asker.answer(first, anOwnerID, answerOf(first, 1))
	f.run(t)
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v", f.state(t))
	}
	if !slices.Equal(f.asker.withdrawn, []string{first.ID}) {
		t.Fatalf("withdrawn = %v, want the former owner's question", f.asker.withdrawn)
	}
	second := f.asker.lastAsked(t)
	if second.OwnerID != aNewOwnerID || second.ID == first.ID || string(second.Approval) != string(first.Approval) {
		t.Fatalf("asked again = %+v, want a new question with the same approval to the new owner", second)
	}
	f.asker.answer(second, aNewOwnerID, answerOf(second, 1))
	f.run(t)
	if got := f.check(t, aBashCall("rm -rf build")); !got.IsAllowed {
		t.Fatalf("retry = %+v, want allowed by the new owner's yes", got)
	}
}

func TestAnAnswerWhenTheRootIsNowArgoEndsTheRequestNotAsked(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.owners.owner.Root = "argo"
	f.asker.answer(question, anOwnerID, answerOf(question, 1))
	f.run(t)
	state := f.state(t)
	if len(state.Grants) != 0 || len(state.Requests) != 0 || state.Recent[0].Outcome != "not-asked" {
		t.Fatalf("state = %+v, want not asked and no grant", state)
	}
}

func TestAnAnswerWaitsInTheStoreWhileWhoamiDoesNotAnswer(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, answerOf(question, 1))
	f.owners.err = errors.New("the fleet did not answer")
	f.run(t)
	if len(f.asker.taken)+len(f.asker.kept) != 0 || len(f.state(t).Requests) != 1 {
		t.Fatalf("taken %v kept %v, want the answer left unread", f.asker.taken, f.asker.kept)
	}
	f.owners.err = nil
	f.run(t)
	if len(f.state(t).Grants) != 1 {
		t.Fatalf("grants = %+v, want the answer counted once whoami answers", f.state(t).Grants)
	}
}

func anAgentOwner() Owner {
	return Owner{ShipID: anOwnerID, Name: "orchestrator", Kind: "agent", Root: "person"}
}

func TestABareAgentAnswerIsTheAgentsDecisionNeverAPersons(t *testing.T) {
	f := newFixture()
	f.owners.owner = anAgentOwner()
	f.answered(t, anOwnerID, `"option":1`)
	if decided := f.state(t).Recent[0].DecidedBy; decided == nil || *decided != (DecidedBy{Kind: "agent", Name: "orchestrator"}) {
		t.Fatalf("decidedBy = %+v, want the agent", decided)
	}
}

func TestAnAgentRelayingAPersonsAnswerRecordsAPersonAndTheChain(t *testing.T) {
	f := newFixture()
	f.owners.owner = anAgentOwner()
	f.answered(t, anOwnerID, `"option":2,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"person"},"chain":["build-7","orchestrator"]}`)
	recent := f.state(t).Recent[0]
	if recent.DecidedBy == nil || *recent.DecidedBy != (DecidedBy{Kind: "person"}) || !slices.Equal(recent.Chain, []string{"build-7", "orchestrator"}) {
		t.Fatalf("recent = %+v", recent)
	}
}

func TestAnAgentAnswerNamingAShipOutsideItsChainIsNotCounted(t *testing.T) {
	f := newFixture()
	f.owners.owner = anAgentOwner()
	f.answered(t, anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"agent","name":"someone-else"},"chain":["build-7","orchestrator"]}`)
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v", f.state(t))
	}
}

func TestAnAgentAnswerWhoseChainDoesNotStartWithTheAskingShipIsNotCounted(t *testing.T) {
	f := newFixture()
	f.owners.owner = anAgentOwner()
	f.answered(t, anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"person"},"chain":["other-ship","orchestrator"]}`)
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v", f.state(t))
	}
}

func TestAPersonOwnersAnswerIsAPersonsWhateverItCarries(t *testing.T) {
	f := newFixture()
	f.answered(t, anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"agent","name":"mallory"},"chain":["build-7"]}`)
	if decided := f.state(t).Recent[0].DecidedBy; decided == nil || *decided != (DecidedBy{Kind: "person"}) {
		t.Fatalf("decidedBy = %+v, want a person", decided)
	}
}

func TestAnUnansweredRequestIsWithdrawnAndAskedOfTheNewOwnerWhenTheOwnerChanges(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	first := f.asker.lastAsked(t)
	f.owners.owner = Owner{ShipID: aNewOwnerID, Name: "thomas-phone", Kind: "person", Root: "person"}
	f.run(t)
	if !slices.Equal(f.asker.withdrawn, []string{first.ID}) {
		t.Fatalf("withdrawn = %v, want the former owner's question", f.asker.withdrawn)
	}
	if second := f.asker.lastAsked(t); second.OwnerID != aNewOwnerID || second.ID == first.ID {
		t.Fatalf("asked = %+v, want a new question to the new owner", second)
	}
}

func TestAnUnansweredRequestIsWithdrawnAndEndsNotAskedWhenTheRootTurnsArgo(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	first := f.asker.lastAsked(t)
	f.owners.owner = Owner{ShipID: aNewOwnerID, Name: "orchestrator", Kind: "agent", Root: "argo"}
	f.run(t)
	state := f.state(t)
	if !slices.Equal(f.asker.withdrawn, []string{first.ID}) || len(state.Requests) != 0 || state.Recent[0].Outcome != "not-asked" {
		t.Fatalf("withdrawn = %v, state = %+v, want withdrawn and not asked", f.asker.withdrawn, state)
	}
	if !slices.Equal(state.Lines, []string{"No person at the root of this ship's owner chain: Run `rm -rf build` was not asked."}) {
		t.Fatalf("lines = %q", state.Lines)
	}
}

func TestAnAnswerWhenTheRootIsNowArgoWithdrawsTheQuestion(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.owners.owner.Root = "argo"
	f.asker.answer(question, anOwnerID, answerOf(question, 1))
	f.run(t)
	if !slices.Equal(f.asker.withdrawn, []string{question.ID}) {
		t.Fatalf("withdrawn = %v, want the question withdrawn", f.asker.withdrawn)
	}
}

func TestTheCurrentOwnersAnswerToAQuestionSentToTheFormerOwnerIsNotCounted(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	first := f.asker.lastAsked(t)
	f.owners.owner = Owner{ShipID: aNewOwnerID, Name: "thomas-phone", Kind: "person", Root: "person"}
	f.asker.answer(first, aNewOwnerID, answerOf(first, 1))
	f.run(t)
	if got := f.check(t, aBashCall("rm -rf build")); got.IsAllowed || len(f.state(t).Grants) != 0 {
		t.Fatalf("retry = %+v, grants %+v, want the answer not counted", got, f.state(t).Grants)
	}
}
