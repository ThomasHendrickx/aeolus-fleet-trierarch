package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// problems are the ship's approval problems as its crew status sends them.
func (f *fixture) problems(t *testing.T) string {
	t.Helper()
	status, err := f.approvals.Status(aShipID)
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(status.Problems)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestAFailedSendIsReportedAsAskingFailedWithItsCause(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 1
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	want := `[{"kind":"asking-failed","at":"2026-12-01T09:00:00.000Z","firstAt":"2026-12-01T09:00:00.000Z","count":1,"action":"Run ` + "`rm -rf build`" + `","trigger":{"kind":"harness-permission"},"cause":"the fleet did not answer"}]`
	if got := f.problems(t); got != want {
		t.Fatalf("problems = %s, want %s", got, want)
	}
}

func TestAnUnansweredWhoamiIsReportedAsAskingFailed(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.owners.err = errors.New("the fleet did not answer")
	f.run(t)
	status, _ := f.approvals.Status(aShipID)
	if len(status.Problems) != 1 || status.Problems[0].Kind != "asking-failed" || status.Problems[0].Cause != "whoami: the fleet did not answer" {
		t.Fatalf("problems = %+v, want the whoami failure", status.Problems)
	}
}

func TestARepeatedFailureUpdatesOneEntryWithItsCountTimesAndLatestCause(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.owners.err = errors.New("the fleet did not answer")
	f.run(t)
	f.owners.err = nil
	f.now = f.now.Add(5 * time.Second)
	f.asker.failAsks = 1
	f.asker.askFailure = errors.New("the owner ship is unknown")
	f.run(t)
	want := `[{"kind":"asking-failed","at":"2026-12-01T09:00:05.000Z","firstAt":"2026-12-01T09:00:00.000Z","count":2,"action":"Run ` + "`rm -rf build`" + `","trigger":{"kind":"harness-permission"},"cause":"the owner ship is unknown"}]`
	if got := f.problems(t); got != want {
		t.Fatalf("problems = %s, want %s", got, want)
	}
}

func TestAProblemStaysAfterItsRequestIsSent(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 1
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	f.run(t)
	if status, _ := f.approvals.Status(aShipID); len(status.Problems) != 1 || len(f.state(t).Requests[0].MessageID) == 0 {
		t.Fatalf("problems = %+v, want the failure kept once the request is sent", status.Problems)
	}
}

func TestOnlyTheLast20ProblemsAreKeptNewestFirst(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 21
	for at := range 21 {
		f.check(t, aBashCall(fmt.Sprintf("rm -rf build-%d", at)))
	}
	f.run(t)
	status, _ := f.approvals.Status(aShipID)
	if len(status.Problems) != 20 || status.Problems[0].Action != "Run `rm -rf build-20`" || status.Problems[19].Action != "Run `rm -rf build-1`" {
		t.Fatalf("problems = %+v, want the last 20, newest first", status.Problems)
	}
}

func TestTheAskingFailedCauseIsMasked(t *testing.T) {
	f := newFixture()
	f.approvals.Mask = func(text string) string { return strings.ReplaceAll(text, "s3cr3t", "***") }
	f.asker.failAsks = 1
	f.asker.askFailure = errors.New("refused the crew token s3cr3t")
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	if got := f.problems(t); strings.Contains(got, "s3cr3t") || !strings.Contains(got, `"cause":"refused the crew token ***"`) {
		t.Fatalf("problems = %s, want the cause masked", got)
	}
}

func TestTheAskingFailedCauseIsCutTo500Characters(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 1
	f.asker.askFailure = errors.New(strings.Repeat("é", 600))
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	status, _ := f.approvals.Status(aShipID)
	if got := []rune(status.Problems[0].Cause); len(got) != 500 {
		t.Fatalf("cause = %d characters, want 500", len(got))
	}
}

func TestAnAnswerNotCountedIsReportedWithTheFailedCheckAndItsMessage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		owner  Owner
		sender string
		fields string
		cause  string
	}{
		{"another request", aPersonOwner(), anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000099","decidedBy":{"kind":"person"},"chain":["build-7"]}`, "question"},
		{"no option", aPersonOwner(), anOwnerID, `"option":7`, "question"},
		{"not the owner", aPersonOwner(), "shp_01m8s4rna3g26z83n019rpjr77", `"option":1`, "owner"},
		{"who decided", anAgentOwner(), anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"agent","name":"someone-else"},"chain":["build-7","orchestrator"]}`, "decided-by"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture()
			f.owners.owner = tc.owner
			f.answered(t, tc.sender, tc.fields)
			want := `[{"kind":"answer-not-counted","at":"2026-12-01T09:00:00.000Z","firstAt":"2026-12-01T09:00:00.000Z","count":1,"action":"Run ` + "`rm -rf build`" + `","trigger":{"kind":"harness-permission"},"cause":"` + tc.cause + `","messageId":"msg_01m8s4rna3g26z83n019rpja00"}]`
			if got := f.problems(t); got != want {
				t.Fatalf("problems = %s, want %s", got, want)
			}
		})
	}
}

func TestAnAnswerWhenTheRootIsNowArgoIsReportedNotCountedForTheRoot(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, answerOf(question, 1))
	argo := aPersonOwner()
	argo.Root = RootArgo
	f.owners.queue = []Owner{aPersonOwner(), argo}
	f.run(t)
	status, _ := f.approvals.Status(aShipID)
	if len(status.Problems) != 1 || status.Problems[0].Kind != "answer-not-counted" || status.Problems[0].Cause != "root" {
		t.Fatalf("problems = %+v, want the root check", status.Problems)
	}
}

func TestARepeatedRejectedAnswerKeepsTheLatestMessage(t *testing.T) {
	f := newFixture()
	question := f.answered(t, "shp_01m8s4rna3g26z83n019rpjr77", `"option":1`)
	f.now = f.now.Add(time.Minute)
	f.asker.answer(question, "shp_01m8s4rna3g26z83n019rpjr77", answerOf(question, 1))
	f.run(t)
	status, _ := f.approvals.Status(aShipID)
	if len(status.Problems) != 1 || status.Problems[0].Count != 2 || status.Problems[0].MessageID != "msg_01m8s4rna3g26z83n019rpja01" {
		t.Fatalf("problems = %+v, want one entry with the latest answer", status.Problems)
	}
}

func TestNoProblemNamesAShipOrAPerson(t *testing.T) {
	f := newFixture()
	f.owners.owner = anAgentOwner()
	f.answered(t, anOwnerID, `"option":1,"approval":{"requestId":"00000000-0000-4000-8000-000000000001","decidedBy":{"kind":"agent","name":"someone-else"},"chain":["build-7","orchestrator"]}`)
	got := f.problems(t)
	for _, name := range []string{aShipName, "orchestrator", "someone-else", aShipID, anOwnerID} {
		if strings.Contains(got, name) {
			t.Fatalf("problems = %s, want no %q", got, name)
		}
	}
}

func TestAnAnswerToTheOpenRequestMessageWithAnotherQuestionIDIsReportedNotCountedForTheQuestion(t *testing.T) {
	f := newFixture()
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	question := f.asker.lastAsked(t)
	f.asker.answer(question, anOwnerID, `{"questionId":"00000000-0000-4000-8000-000000000099","option":1}`)
	f.run(t)
	want := `[{"kind":"answer-not-counted","at":"2026-12-01T09:00:00.000Z","firstAt":"2026-12-01T09:00:00.000Z","count":1,"action":"Run ` + "`rm -rf build`" + `","trigger":{"kind":"harness-permission"},"cause":"question","messageId":"msg_01m8s4rna3g26z83n019rpja00"}]`
	if got := f.problems(t); got != want {
		t.Fatalf("problems = %s, want %s", got, want)
	}
	if !f.isStillOpen(t) {
		t.Fatalf("state = %+v, want the request open and the answer left for ordinary hand-over", f.state(t))
	}
}
