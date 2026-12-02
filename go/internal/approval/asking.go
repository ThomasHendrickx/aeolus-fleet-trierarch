package approval

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// repliesPerRun is how many answers one run takes out of the plugin's store at most.
const repliesPerRun = 10

// Run reads whoami as the ship, then asks the owner for every request the ship has not sent, withdraws and asks afresh every request
// sent to a former owner, ends every request not asked when no person is at the root, and takes the answers to those sent (approval path
// 4.3). It reads whoami at its first run after a start and at every run while a request is open, as the trierarch sees no owner change
// of an ancestor. The run pass calls it for each running ship, never while a call waits.
func (a *Approvals) Run(ctx context.Context, ship Ship) {
	state, err := a.load(ship.ID)
	if err != nil {
		a.Log(err.Error())
		return
	}
	if _, isRead := a.rootsRead.Load(ship.ID); isRead && len(state.Requests) == 0 {
		return
	}
	owner, err := a.readRoot(ctx, ship.ID)
	if err != nil {
		// The fleet not answering whoami fails every send and leaves every answer in the store until a read succeeds.
		for _, request := range state.Requests {
			if request.MessageID == "" {
				a.fail(ship, request, fmt.Errorf("whoami: %w", err))
			}
		}
		a.Log(fmt.Sprintf("%s (%s): answers wait until whoami answers: %v", ship.Name, ship.ID, err))
		return
	}
	a.rootsRead.Store(ship.ID, true)
	for _, request := range state.Requests {
		switch {
		case owner.Root != RootPerson:
			a.endNotAsked(ctx, ship, request)
		case request.MessageID == "":
			a.send(ctx, ship, request, owner)
		case request.Question == nil || request.Question.OwnerID != owner.ShipID:
			a.askAfresh(ctx, ship, request, owner)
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

// send asks the direct owner whoami named, with the request's question as built at its first send, so a retry is the same question with
// the same key. A question built for a former owner, whose send may have reached it, is withdrawn there and asked of the owner afresh.
func (a *Approvals) send(ctx context.Context, ship Ship, request Request, owner Owner) {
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
	if question.OwnerID != "" && question.OwnerID != owner.ShipID {
		if err := a.withdraw(ctx, ship, question.ID); err != nil {
			a.fail(ship, request, err)
			return
		}
		question.ID = a.NewID()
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

// askAfresh asks the current owner a request sent to a former one: its question is withdrawn there first (approval path 4.3).
func (a *Approvals) askAfresh(ctx context.Context, ship Ship, request Request, owner Owner) {
	if !a.apply(ship, request.RequestID, func(open *Request) { open.MessageID = "" }) {
		return
	}
	request.MessageID = ""
	a.send(ctx, ship, request, owner)
}

// endNotAsked ends a request when no person is at the root: a question that may have reached the owner is withdrawn, and the session
// told it was not asked.
func (a *Approvals) endNotAsked(ctx context.Context, ship Ship, request Request) {
	if request.Question != nil {
		if err := a.withdraw(ctx, ship, request.Question.ID); err != nil {
			a.Log(fmt.Sprintf("%s (%s): %v", ship.Name, ship.ID, err))
		}
	}
	a.end(ship, request, ended{outcome: OutcomeNotAsked})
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

// causeLimit is how long an asking failure's cause may be, in the UTF-16 units the fleet counts.
const causeLimit = 500

// fail keeps the request open, sent again on the next run, and reports why it was not, masked, in the crew status.
func (a *Approvals) fail(ship Ship, request Request, cause error) {
	failure := "asking its owner failed: " + cause.Error()
	a.Log(fmt.Sprintf("%s (%s): %s", ship.Name, ship.ID, failure))
	reading := cutUnits(strings.TrimSpace(a.Mask(cause.Error())), causeLimit)
	if reading == "" {
		reading = "asking its owner failed"
	}
	err := a.update(ship.ID, func(state *State) bool {
		at := slices.IndexFunc(state.Requests, func(open Request) bool { return open.RequestID == request.RequestID })
		if at < 0 {
			return false
		}
		state.Requests[at].Failure = failure
		state.note(Problem{RequestID: request.RequestID, Kind: ProblemAskingFailed, At: a.Now(), Action: a.summary(request.Call), Trigger: request.Trigger, Cause: reading})
		return true
	})
	if err != nil {
		a.Log(err.Error())
	}
}

func (a *Approvals) withdraw(ctx context.Context, ship Ship, questionID string) error {
	if err := a.Asker.Withdraw(ctx, ship.ID, questionID); err != nil {
		return fmt.Errorf("question %s not withdrawn: %w", questionID, err)
	}
	return nil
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
		return open.MessageID != "" && open.MessageID == reply.InReplyTo
	})
	if at < 0 {
		return a.finish(ctx, ship, reply, false)
	}
	request := state.Requests[at]
	if request.QuestionID != given.QuestionID {
		// It replies to the request's question message but names another question (approval path 4.1, check 1).
		a.notCounted(ship, request, reply, CheckQuestion)
		return a.finish(ctx, ship, reply, false)
	}
	owner, err := a.readRoot(ctx, ship.ID)
	if err != nil {
		a.Log(fmt.Sprintf("%s (%s): an answer waits until whoami answers: %v", ship.Name, ship.ID, err))
		return false
	}
	if owner.Root != RootPerson {
		a.notCounted(ship, request, reply, CheckRoot)
		a.endNotAsked(ctx, ship, request)
		return a.finish(ctx, ship, reply, true)
	}
	isAskedOfOwner := request.Question != nil && request.Question.OwnerID == owner.ShipID
	if reply.SenderShipID != owner.ShipID || !isAskedOfOwner {
		// Counted only from the owner whoami names now, the same owner the question went to (approval path 4.1, check 2).
		a.notCounted(ship, request, reply, CheckOwner)
		if !isAskedOfOwner {
			a.askAfresh(ctx, ship, request, owner)
		}
		return a.finish(ctx, ship, reply, false)
	}
	if given.Approval != nil && given.Approval.RequestID != request.RequestID {
		a.notCounted(ship, request, reply, CheckQuestion)
		return a.finish(ctx, ship, reply, false)
	}
	decidedBy, ok := decidedByOf(owner, given, ship.Name)
	if !ok {
		a.notCounted(ship, request, reply, CheckDecidedBy)
		return a.finish(ctx, ship, reply, false)
	}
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
		// An answer naming no option of the request is not an answer to its question.
		a.notCounted(ship, request, reply, CheckQuestion)
		return a.finish(ctx, ship, reply, false)
	}
	a.end(ship, request, how)
	a.Activity(ship.ID, "answered", request.Call.Tool, a.Now())
	return a.finish(ctx, ship, reply, true)
}

// notCounted reports the answer not counted in the crew status by the check it failed and its message, never its sender (approval-problems,
// A4 and A5).
func (a *Approvals) notCounted(ship Ship, request Request, reply Reply, check string) {
	a.Log(fmt.Sprintf("%s (%s): answer %s not counted: it failed the %s check", ship.Name, ship.ID, reply.MessageID, check))
	err := a.update(ship.ID, func(state *State) bool {
		state.note(Problem{RequestID: request.RequestID, Kind: ProblemAnswerNotCounted, At: a.Now(), Action: a.summary(request.Call), Trigger: request.Trigger, Cause: check, MessageID: reply.MessageID})
		return true
	})
	if err != nil {
		a.Log(err.Error())
	}
}

// finish acknowledges the answer, taken or left for ordinary hand-over; false when it could not, so the run reads no further.
func (a *Approvals) finish(ctx context.Context, ship Ship, reply Reply, isTaken bool) bool {
	if err := a.Asker.Finish(ctx, ship.ID, reply.DeliveryID, isTaken); err != nil {
		a.Log(fmt.Sprintf("%s (%s): answer %s not finished: %v", ship.Name, ship.ID, reply.DeliveryID, err))
		return false
	}
	return true
}

// decidedByOf is who decided, from the owner's kind as whoami names it, never the answer's own fields alone (approval path 4.1, check 4).
func decidedByOf(owner Owner, given answer, asker string) (DecidedBy, bool) {
	switch owner.Kind {
	case "person":
		return DecidedBy{Kind: "person"}, true
	case "agent", "app":
		if given.Approval == nil {
			return DecidedBy{Kind: owner.Kind, Name: owner.Name}, true
		}
		chain, decided := given.Approval.Chain, given.Approval.DecidedBy
		if len(chain) == 0 || chain[0] != asker {
			return DecidedBy{}, false
		}
		if decided.Kind == "person" {
			return DecidedBy{Kind: "person"}, true
		}
		if decided.Name == owner.Name {
			return decided, true
		}
		if at := slices.Index(chain, owner.Name); at >= 0 && slices.Contains(chain[at+1:], decided.Name) {
			return decided, true
		}
	}
	return DecidedBy{}, false
}
