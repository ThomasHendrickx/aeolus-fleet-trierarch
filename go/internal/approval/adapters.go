package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/plugin"
)

// whoamiTimeout bounds one whoami read; it is read in the run pass only, never while a call waits.
const whoamiTimeout = 10 * time.Second

// Whoami reads whoami as the ship, with its crew token, in the trierarch only.
type Whoami struct {
	URL     string
	TokenOf func(ship string) string
}

// Whoami answers the ship's direct owner, its kind and the kind at its owner chain's root (core 0.50.0). A ship with no owner has no
// person at its root.
func (w Whoami) Whoami(ctx context.Context, ship string) (Owner, error) {
	token := w.TokenOf(ship)
	if token == "" {
		return Owner{}, errors.New("ship has no crew")
	}
	ctx, cancel := context.WithTimeout(ctx, whoamiTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, w.URL+"/api/v1/ship/whoami", nil)
	if err != nil {
		return Owner{}, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	answer, err := http.DefaultClient.Do(request)
	if err != nil {
		return Owner{}, err
	}
	defer answer.Body.Close()
	if answer.StatusCode != http.StatusOK {
		return Owner{}, fmt.Errorf("whoami status %d", answer.StatusCode)
	}
	var fields struct {
		OwnerShipID *string `json:"ownerShipId"`
		OwnerName   *string `json:"ownerName"`
		OwnerKind   *string `json:"ownerKind"`
		OwnerRoot   *string `json:"ownerRoot"`
	}
	var keys map[string]json.RawMessage
	text, err := io.ReadAll(io.LimitReader(answer.Body, 64<<10))
	if err != nil {
		return Owner{}, err
	}
	if err := json.Unmarshal(text, &keys); err != nil {
		return Owner{}, fmt.Errorf("read whoami: %w", err)
	}
	if _, ok := keys["ownerRoot"]; !ok {
		return Owner{}, errors.New("whoami names no owner root: core older than 0.50.0")
	}
	if err := json.Unmarshal(text, &fields); err != nil {
		return Owner{}, fmt.Errorf("read whoami: %w", err)
	}
	if fields.OwnerShipID == nil {
		return Owner{Kind: RootArgo, Root: RootArgo}, nil
	}
	owner := Owner{ShipID: *fields.OwnerShipID, Name: valueOf(fields.OwnerName), Kind: valueOf(fields.OwnerKind), Root: valueOf(fields.OwnerRoot)}
	switch {
	case !crew.IsShipID(owner.ShipID) || owner.Name == "":
		return Owner{}, errors.New("whoami names an invalid owner")
	case owner.Kind != "person" && owner.Kind != "agent" && owner.Kind != "app" && owner.Kind != RootArgo:
		return Owner{}, fmt.Errorf("whoami names an unknown owner kind %q", owner.Kind)
	case owner.Root != RootPerson && owner.Root != RootArgo:
		return Owner{}, fmt.Errorf("whoami names an unknown owner root %q", owner.Root)
	case owner.Kind == "person" && owner.Root != RootPerson:
		// A person ship is its own chain's root (decision 0045).
		return Owner{}, errors.New("whoami names a person owner under another root")
	}
	return owner, nil
}

func valueOf(text *string) string {
	if text == nil {
		return ""
	}
	return *text
}

// Scripts are the plugin's scripts the asking reaches the fleet through.
type Scripts interface {
	PermissionContext(ctx context.Context, folder string) (string, error)
	AskApproval(ctx context.Context, folder string, question plugin.ApprovalQuestion) (string, error)
	WithdrawQuestion(ctx context.Context, folder, id, model string) error
	ApprovalReply(ctx context.Context, folder string, otherQuestions ...string) (string, error)
	FinishApprovalReply(ctx context.Context, folder, id string, take bool) error
}

// Session is a running session's plugin, folder and model, the model stated on every question.
type Session struct {
	Scripts       Scripts
	Folder, Model string
}

// PluginAsker reaches the owner through the session's plugin scripts only.
type PluginAsker struct {
	Session func(ship string) (Session, error)
}

// Task reads the task handed to the session from the plugin's store: its message, and its first line as the headline.
func (p PluginAsker) Task(ctx context.Context, ship string) (Task, error) {
	session, err := p.Session(ship)
	if err != nil {
		return Task{}, err
	}
	text, err := session.Scripts.PermissionContext(ctx, session.Folder)
	if err != nil {
		return Task{}, err
	}
	var delivery struct {
		MessageID string `json:"messageId"`
		Payload   string `json:"payload"`
	}
	if err := json.Unmarshal([]byte(text), &delivery); err != nil {
		return Task{}, fmt.Errorf("read the handed task: %w", err)
	}
	if delivery.MessageID == "" {
		return Task{}, nil
	}
	headline := delivery.MessageID
	for line := range strings.Lines(delivery.Payload) {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			headline = trimmed
			break
		}
	}
	return Task{MessageID: delivery.MessageID, Headline: headline}, nil
}

// Ask asks through the plugin, stating the session's model.
func (p PluginAsker) Ask(ctx context.Context, ship string, question Question) (string, error) {
	session, err := p.Session(ship)
	if err != nil {
		return "", err
	}
	return session.Scripts.AskApproval(ctx, session.Folder, plugin.ApprovalQuestion{ID: question.ID, Title: question.Title, Context: question.Context, OwnerID: question.OwnerID, Approval: string(question.Approval), Model: session.Model})
}

// Withdraw withdraws at the ship the plugin kept as asked.
func (p PluginAsker) Withdraw(ctx context.Context, ship string, questionID string) error {
	session, err := p.Session(ship)
	if err != nil {
		return err
	}
	return session.Scripts.WithdrawQuestion(ctx, session.Folder, questionID, session.Model)
}

// Receive reads the next answer into the plugin's store, without handing it over.
func (p PluginAsker) Receive(ctx context.Context, ship string) (Reply, bool, error) {
	session, err := p.Session(ship)
	if err != nil {
		return Reply{}, false, err
	}
	text, err := session.Scripts.ApprovalReply(ctx, session.Folder)
	if err != nil {
		return Reply{}, false, err
	}
	var delivery struct {
		DeliveryID   string `json:"deliveryId"`
		MessageID    string `json:"messageId"`
		SenderShipID string `json:"senderShipId"`
		SenderName   string `json:"senderName"`
		InReplyTo    string `json:"inReplyTo"`
		Payload      string `json:"payload"`
	}
	if err := json.Unmarshal([]byte(text), &delivery); err != nil {
		return Reply{}, false, fmt.Errorf("read an approval answer: %w", err)
	}
	if delivery.DeliveryID == "" {
		return Reply{}, false, nil
	}
	return Reply(delivery), true, nil
}

// Finish acknowledges the answer, taken before hand-over or left for it.
func (p PluginAsker) Finish(ctx context.Context, ship string, deliveryID string, isTaken bool) error {
	session, err := p.Session(ship)
	if err != nil {
		return err
	}
	return session.Scripts.FinishApprovalReply(ctx, session.Folder, deliveryID, isTaken)
}
