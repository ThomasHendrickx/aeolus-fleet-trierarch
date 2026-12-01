package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
)

// repliesPerRun is how many answers one run takes out of the plugin's store at most.
const repliesPerRun = 10

// Run asks the owner for every request the ship has not sent, then takes the answers to those it sent (approval path 4.3). The run pass
// calls it for each running ship, never while a call waits.
func (a *Approvals) Run(ctx context.Context, ship Ship) {
	state, err := a.load(ship.ID)
	if err != nil {
		a.Log(err.Error())
		return
	}
	for _, request := range state.Requests {
		if request.MessageID == "" {
			a.send(ctx, ship, request)
		}
	}
	for range repliesPerRun {
		if state, err = a.load(ship.ID); err != nil || !slices.ContainsFunc(state.Requests, func(request Request) bool { return request.MessageID != "" }) {
			return
		}
		reply, ok, err := a.Asker.Receive(ctx, ship.ID)
		if err != nil {
			a.Log(fmt.Sprintf("approvals of %s: no answer read: %v", ship.Name, err))
			return
		}
		if !ok || !a.take(ctx, ship, reply) {
			return
		}
	}
}

func (a *Approvals) load(ship string) (State, error) {
	unlock := a.lock(ship)
	defer unlock()
	state, err := a.Store.Load(ship)
	if err != nil {
		return state, fmt.Errorf("load the approvals of %s: %w", ship, err)
	}
	return state, nil
}

// send asks the direct owner whoami names now, with the request's question as built at its first send, so a retry is the same question
// with the same key. No person at the root ends the request not asked.
func (a *Approvals) send(ctx context.Context, ship Ship, request Request) {
	owner, err := a.readRoot(ctx, ship.ID)
	if err != nil {
		a.fail(ship, request, fmt.Errorf("whoami: %w", err))
		return
	}
	question := request.Question
	if question == nil {
		task, err := a.Asker.Task(ctx, ship.ID)
		if err != nil {
			a.fail(ship, request, fmt.Errorf("read the handed task: %w", err))
			return
		}
		built, err := a.question(ship, request, task)
		if err != nil {
			a.fail(ship, request, err)
			return
		}
		question = &built
	}
	question.OwnerID = owner.ShipID
	if !a.apply(ship, request.RequestID, func(open *Request) { open.Question = question; open.QuestionID = question.ID }) {
		return
	}
	message, err := a.Asker.Ask(ctx, ship.ID, *question)
	if err != nil {
		a.fail(ship, request, err)
		return
	}
	a.apply(ship, request.RequestID, func(open *Request) { open.MessageID = message; open.Failure = "" })
	a.Activity(ship.ID, "asked", request.Call.Tool, a.Now())
}

// apply changes the open request by its id; false when it is no longer open.
func (a *Approvals) apply(ship Ship, requestID string, change func(*Request)) bool {
	isOpen := false
	err := a.update(ship.ID, func(state *State) bool {
		at := slices.IndexFunc(state.Requests, func(open Request) bool { return open.RequestID == requestID })
		if at < 0 {
			return false
		}
		isOpen = true
		change(&state.Requests[at])
		return true
	})
	if err != nil {
		a.Log(err.Error())
		return false
	}
	return isOpen
}

// fail keeps the request open, sent again on the next run, and says why it was not.
func (a *Approvals) fail(ship Ship, request Request, cause error) {
	failure := "asking its owner failed: " + cause.Error()
	a.Log(fmt.Sprintf("%s (%s): %s", ship.Name, ship.ID, failure))
	a.apply(ship, request.RequestID, func(open *Request) { open.Failure = failure })
}

// ended is how a request ends: its outcome, who decided and the chain, and the owner's note.
type ended struct {
	outcome   string
	decidedBy *DecidedBy
	chain     []string
	note      string
}

// end closes the request: a yes becomes its grant, and the session is told the outcome by one line.
func (a *Approvals) end(ship Ship, request Request, how ended) {
	summary := a.summary(request.Call)
	err := a.update(ship.ID, func(state *State) bool {
		at := slices.IndexFunc(state.Requests, func(open Request) bool { return open.RequestID == request.RequestID })
		if at < 0 {
			return false
		}
		state.Requests = slices.Delete(state.Requests, at, at+1)
		switch how.outcome {
		case OutcomeAllowedOnce:
			state.Grants = append(state.Grants, Grant{Call: request.Call, IsOnce: true})
		case OutcomeAllowedSession:
			state.Grants = append(state.Grants, Grant{Call: request.Call})
		}
		if line := lineOf(summary, how); line != "" {
			state.Lines = append(state.Lines, line)
		}
		chain := how.chain
		if chain == nil {
			chain = []string{}
		}
		state.record(Recent{At: a.Now(), Action: summary, Trigger: request.Trigger, Outcome: how.outcome, DecidedBy: how.decidedBy, Chain: chain})
		return true
	})
	if err != nil {
		a.Log(err.Error())
	}
}

// lineOf is what the session is told of the outcome (approval path 4.7).
func lineOf(action string, how ended) string {
	switch how.outcome {
	case OutcomeAllowedOnce:
		return "Your owner allowed once: " + action + ". Retry this exact action."
	case OutcomeAllowedSession:
		return "Your owner allowed for this session: " + action + ". Retry this exact action."
	case OutcomeDenied:
		if how.note == "" {
			return "Your owner denied: " + action + "."
		}
		return "Your owner denied: " + action + ". " + how.note
	case OutcomeNotAsked:
		return "No person at the root of this ship's owner chain: " + action + " was not asked."
	}
	return ""
}

// answer is a 0038 answer, with the approval an agent or app owner may add.
type answer struct {
	QuestionID string `json:"questionId"`
	Option     int    `json:"option"`
	Note       string `json:"note"`
	Approval   *struct {
		RequestID string    `json:"requestId"`
		DecidedBy DecidedBy `json:"decidedBy"`
		Chain     []string  `json:"chain"`
	} `json:"approval"`
}

// take counts an answer only when it passes the checks of approval path 4.1, read now: it answers a request this ship holds open, comes
// from the direct owner whoami names, the root is still a person, and who decided agrees with the owner's kind. It answers false when
// the answer stays in the store, unread, until whoami answers.
func (a *Approvals) take(ctx context.Context, ship Ship, reply Reply) bool {
	var given answer
	_ = json.Unmarshal([]byte(reply.Payload), &given)
	state, err := a.load(ship.ID)
	if err != nil {
		a.Log(err.Error())
		return false
	}
	at := slices.IndexFunc(state.Requests, func(open Request) bool {
		return open.MessageID != "" && open.QuestionID == given.QuestionID && open.MessageID == reply.InReplyTo
	})
	if at < 0 {
		return a.finish(ctx, ship, reply, false)
	}
	request := state.Requests[at]
	owner, err := a.readRoot(ctx, ship.ID)
	if err != nil {
		a.Log(fmt.Sprintf("%s (%s): an answer waits until whoami answers: %v", ship.Name, ship.ID, err))
		return false
	}
	if reply.SenderShipID != owner.ShipID {
		return a.finish(ctx, ship, reply, false)
	}
	decidedBy := DecidedBy{Kind: "person"}
	how := ended{decidedBy: &decidedBy, chain: []string{ship.Name}, note: given.Note}
	if given.Approval != nil {
		how.chain = given.Approval.Chain
	}
	switch {
	case given.Option == 1:
		how.outcome = OutcomeAllowedOnce
	case given.Option == 2:
		how.outcome = OutcomeAllowedSession
	case given.Option == 3 || given.Option == 0 && given.Note != "":
		how.outcome = OutcomeDenied
	default:
		a.notCounted(ship, "it names no option of the request")
		return a.finish(ctx, ship, reply, false)
	}
	a.end(ship, request, how)
	a.Activity(ship.ID, "answered", request.Call.Tool, a.Now())
	return a.finish(ctx, ship, reply, true)
}

func (a *Approvals) notCounted(ship Ship, why string) {
	a.Log(fmt.Sprintf("%s (%s): answer not counted: %s", ship.Name, ship.ID, why))
}

// finish acknowledges the answer, taken or left for ordinary hand-over; false when it could not, so the run reads no further.
func (a *Approvals) finish(ctx context.Context, ship Ship, reply Reply, isTaken bool) bool {
	if err := a.Asker.Finish(ctx, ship.ID, reply.DeliveryID, isTaken); err != nil {
		a.Log(fmt.Sprintf("%s (%s): answer %s not finished: %v", ship.Name, ship.ID, reply.DeliveryID, err))
		return false
	}
	return true
}
