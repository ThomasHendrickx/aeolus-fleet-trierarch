package approval

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/plugin"
)

func aWhoami(t *testing.T, body string, status int) Whoami {
	t.Helper()
	fleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ship/whoami" || r.Header.Get("Authorization") != "Bearer aeolus_ct_v1_build" {
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		w.WriteHeader(status)
		fmt.Fprint(w, body)
	}))
	t.Cleanup(fleet.Close)
	return Whoami{URL: fleet.URL, TokenOf: func(string) string { return "aeolus_ct_v1_build" }}
}

func TestWhoamiReadsTheDirectOwnerItsKindAndTheRootKind(t *testing.T) {
	owners := aWhoami(t, `{"shipId":"`+aShipID+`","name":"build-7","ownerShipId":"`+anOwnerID+`","ownerName":"orchestrator","ownerKind":"agent","ownerRoot":"person"}`, http.StatusOK)
	owner, err := owners.Whoami(context.Background(), aShipID)
	if err != nil || owner != (Owner{ShipID: anOwnerID, Name: "orchestrator", Kind: "agent", Root: "person"}) {
		t.Fatalf("Whoami = %+v, %v", owner, err)
	}
}

func TestWhoamiOfAShipWithNoOwnerHasNoPersonAtTheRoot(t *testing.T) {
	owners := aWhoami(t, `{"shipId":"`+aShipID+`","ownerShipId":null,"ownerName":null,"ownerKind":null,"ownerRoot":null}`, http.StatusOK)
	owner, err := owners.Whoami(context.Background(), aShipID)
	if err != nil || owner.Root != "argo" {
		t.Fatalf("Whoami = %+v, %v; want argo at the root", owner, err)
	}
}

func TestWhoamiFailsOnAnAnswerItCannotTrust(t *testing.T) {
	for name, body := range map[string]string{
		"an unknown root":   `{"ownerShipId":"` + anOwnerID + `","ownerName":"x","ownerKind":"agent","ownerRoot":"robot"}`,
		"an unknown kind":   `{"ownerShipId":"` + anOwnerID + `","ownerName":"x","ownerKind":"robot","ownerRoot":"person"}`,
		"an invalid owner":  `{"ownerShipId":"nope","ownerName":"x","ownerKind":"agent","ownerRoot":"person"}`,
		"no root at all":    `{"ownerShipId":"` + anOwnerID + `","ownerName":"x","ownerKind":"agent"}`,
		"an older core":     `{"ownerShipId":"` + anOwnerID + `","ownerName":"x"}`,
		"not json":          `<html>`,
		"an owner unnamed":  `{"ownerShipId":"` + anOwnerID + `","ownerName":"","ownerKind":"agent","ownerRoot":"person"}`,
		"a person own root": `{"ownerShipId":"` + anOwnerID + `","ownerName":"x","ownerKind":"person","ownerRoot":"argo"}`,
	} {
		t.Run(name, func(t *testing.T) {
			if owner, err := aWhoami(t, body, http.StatusOK).Whoami(context.Background(), aShipID); err == nil {
				t.Fatalf("Whoami(%s) = %+v, want an error", body, owner)
			}
		})
	}
	if _, err := aWhoami(t, `{}`, http.StatusServiceUnavailable).Whoami(context.Background(), aShipID); err == nil {
		t.Fatal("a refused whoami did not fail")
	}
}

// fakeScripts stand in for the plugin's scripts of one session.
type fakeScripts struct {
	context  string
	reply    string
	asked    []plugin.ApprovalQuestion
	finished []string
}

func (s *fakeScripts) PermissionContext(context.Context, string) (string, error) {
	return s.context, nil
}

func (s *fakeScripts) AskApproval(_ context.Context, _ string, question plugin.ApprovalQuestion) (string, error) {
	s.asked = append(s.asked, question)
	return "msg_01m8s4rna3g26z83n019rpjr55", nil
}

func (s *fakeScripts) WithdrawQuestion(context.Context, string, string, string) error { return nil }

func (s *fakeScripts) ApprovalReply(context.Context, string, ...string) (string, error) {
	return s.reply, nil
}

func (s *fakeScripts) FinishApprovalReply(_ context.Context, _ string, delivery string, isTaken bool) error {
	s.finished = append(s.finished, fmt.Sprint(delivery, " ", isTaken))
	return nil
}

func aPluginAsker(scripts *fakeScripts) PluginAsker {
	return PluginAsker{Session: func(string) (Session, error) {
		return Session{Scripts: scripts, Folder: "/ships/build-7", Model: "claude-opus-5-5"}, nil
	}}
}

func TestTheHandedTaskIsItsMessageAndItsFirstLineAsTheHeadline(t *testing.T) {
	scripts := &fakeScripts{context: `{"messageId":"msg_01m8s4rna3g26z83n019rpjr09","senderName":"orchestrator-1","payload":"\n Clean and rebuild the site\n\nThe build folder is stale."}`}
	task, err := aPluginAsker(scripts).Task(context.Background(), aShipID)
	if err != nil || task != (Task{MessageID: "msg_01m8s4rna3g26z83n019rpjr09", Headline: "Clean and rebuild the site"}) {
		t.Fatalf("Task = %+v, %v", task, err)
	}
}

func TestNoHandedTaskIsNone(t *testing.T) {
	task, err := aPluginAsker(&fakeScripts{context: "{}\n"}).Task(context.Background(), aShipID)
	if err != nil || task != (Task{}) {
		t.Fatalf("Task = %+v, %v", task, err)
	}
}

func TestAHandedTaskWithNoTextIsHeadedByItsMessage(t *testing.T) {
	task, _ := aPluginAsker(&fakeScripts{context: `{"messageId":"msg_01m8s4rna3g26z83n019rpjr09","payload":"  "}`}).Task(context.Background(), aShipID)
	if task.Headline != "msg_01m8s4rna3g26z83n019rpjr09" {
		t.Fatalf("headline = %q", task.Headline)
	}
}

func TestTheQuestionGoesThroughThePluginWithTheSessionsModel(t *testing.T) {
	scripts := &fakeScripts{}
	message, err := aPluginAsker(scripts).Ask(context.Background(), aShipID, Question{ID: "q", Title: "t", Context: "c", OwnerID: anOwnerID, Approval: []byte(`{"a":1}`)})
	if err != nil || message != "msg_01m8s4rna3g26z83n019rpjr55" {
		t.Fatalf("Ask = %q, %v", message, err)
	}
	if got := scripts.asked[0]; got != (plugin.ApprovalQuestion{ID: "q", Title: "t", Context: "c", OwnerID: anOwnerID, Approval: `{"a":1}`, Model: "claude-opus-5-5"}) {
		t.Fatalf("asked = %+v", got)
	}
}

func TestAnAnswerInTheStoreIsRead(t *testing.T) {
	scripts := &fakeScripts{reply: `{"deliveryId":"dlv_1","messageId":"msg_3","senderShipId":"` + anOwnerID + `","senderName":"thomas","inReplyTo":"msg_2","contentType":"application/vnd.aeolus.answer+json","payload":"{\"option\":1}"}`}
	reply, ok, err := aPluginAsker(scripts).Receive(context.Background(), aShipID)
	if err != nil || !ok || reply != (Reply{DeliveryID: "dlv_1", MessageID: "msg_3", SenderShipID: anOwnerID, SenderName: "thomas", InReplyTo: "msg_2", Payload: `{"option":1}`}) {
		t.Fatalf("Receive = %+v, %v, %v", reply, ok, err)
	}
}

func TestNoAnswerInTheStoreIsNone(t *testing.T) {
	if _, ok, err := aPluginAsker(&fakeScripts{reply: "{}\n"}).Receive(context.Background(), aShipID); ok || err != nil {
		t.Fatalf("Receive = %v, %v; want none", ok, err)
	}
}

func TestAShipWithNoSessionAsksNothing(t *testing.T) {
	asker := PluginAsker{Session: func(string) (Session, error) { return Session{}, errors.New("no longer crewed") }}
	if _, err := asker.Ask(context.Background(), aShipID, Question{}); err == nil {
		t.Fatal("asked without a session")
	}
}
