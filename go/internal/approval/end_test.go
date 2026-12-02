package approval

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestEndingTheShipWithdrawsEveryRequestSentAndRemovesEveryGrant(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	open := f.asker.lastAsked(t)
	f.check(t, aBashCall("rm -rf dist"))
	if err := f.approvals.End(t.Context(), Ship{ID: aShipID, Name: aShipName}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.asker.withdrawn, []string{open.ID}) {
		t.Fatalf("withdrawn = %v, want the open request's question", f.asker.withdrawn)
	}
	if got := f.check(t, aBashCall("npm publish")); got.IsAllowed {
		t.Fatalf("a call after the end = %+v, want its grant gone", got)
	}
}

func TestEndingAShipWithNoApprovalsWithdrawsNothing(t *testing.T) {
	f := newFixture()
	if err := f.approvals.End(t.Context(), Ship{ID: aShipID, Name: aShipName}); err != nil {
		t.Fatal(err)
	}
	if len(f.asker.withdrawn) != 0 {
		t.Fatalf("withdrawn = %v", f.asker.withdrawn)
	}
}

func TestTheLinesAreHandedInTheOrderTheAnswersCameEachOnce(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	f.granted(t, aBashCall("npm test"), 1)
	var handed []string
	for {
		line, ok := f.approvals.NextLine(aShipID)
		if !ok {
			break
		}
		handed = append(handed, line)
		if err := f.approvals.LineHanded(aShipID, line); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"Your owner allowed for this session: Run `npm publish`. Retry this exact action.", "Your owner allowed once: Run `npm test`. Retry this exact action."}
	if !slices.Equal(handed, want) {
		t.Fatalf("handed = %q, want %q", handed, want)
	}
}

func TestTheCrewStatusShowsTheOpenCountAndTheRecentOutcomes(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	f.check(t, aBashCall("rm -rf build"))
	status, err := f.approvals.Status(aShipID)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(status)
	want := `{"open":1,"recent":[{"at":"2026-12-01T09:00:00.000Z","action":"Run ` + "`npm publish`" + `","trigger":{"kind":"harness-permission"},"outcome":"allowed-session","decidedBy":{"kind":"person"},"chain":["build-7"]}],"problems":[]}`
	if string(got) != want {
		t.Fatalf("status = %s, want %s", got, want)
	}
}

func TestTheCrewStatusKeepsTheLast20Outcomes(t *testing.T) {
	f := newFixture()
	if err := f.store.Save(aShipID, State{OwnerRoot: "argo"}); err != nil {
		t.Fatal(err)
	}
	f.owners.owner = Owner{Kind: "argo", Root: "argo"}
	for range 21 {
		f.check(t, aBashCall("rm -rf build"))
	}
	status, _ := f.approvals.Status(aShipID)
	if len(status.Recent) != 20 {
		t.Fatalf("recent = %d, want 20", len(status.Recent))
	}
}

func TestEndingTheShipWithdrawsAQuestionWhoseSendAnswerWasLost(t *testing.T) {
	f := newFixture()
	f.asker.failAsks = 1
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	sent := f.asker.lastAsked(t)
	if err := f.approvals.End(t.Context(), Ship{ID: aShipID, Name: aShipName}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.asker.withdrawn, []string{sent.ID}) {
		t.Fatalf("withdrawn = %v, want the question that may have reached the owner", f.asker.withdrawn)
	}
}

func TestAWithdrawalThatFailsKeepsItsRequestToWithdrawAtTheNextEndAndRemovesEveryGrant(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	open := f.asker.lastAsked(t)
	f.asker.failWithdraws = 1
	if err := f.approvals.End(t.Context(), Ship{ID: aShipID, Name: aShipName}); err == nil {
		t.Fatal("end = nil, want the failed withdrawal")
	}
	if got := f.check(t, aBashCall("npm publish")); got.IsAllowed {
		t.Fatalf("a call after the end = %+v, want its grant gone", got)
	}
	if err := f.approvals.End(t.Context(), Ship{ID: aShipID, Name: aShipName}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.asker.withdrawn, []string{open.ID}) {
		t.Fatalf("withdrawn = %v, want the question withdrawn at the next end", f.asker.withdrawn)
	}
}

func TestForgettingTheShipRemovesEveryRequestAndGrantWhateverItsWithdrawals(t *testing.T) {
	f := newFixture()
	f.granted(t, aBashCall("npm publish"), 2)
	f.check(t, aBashCall("rm -rf build"))
	f.run(t)
	f.asker.failWithdraws = 1
	f.approvals.Forget(t.Context(), Ship{ID: aShipID, Name: aShipName})
	if state := f.state(t); len(state.Requests)+len(state.Grants) != 0 {
		t.Fatalf("state = %+v, want nothing kept", state)
	}
}
