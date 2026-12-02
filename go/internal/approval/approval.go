// Package approval is the trierarch's approval check and the asking behind it
// (aeolus-fleet docs/design/approval-path, sections 4.2 and 4.3): one check
// answers every entrance at once, from the ship's state alone, and the run
// pass asks the ship's owner, takes its answer and tells the session.
package approval

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"time"
)

// The check's refusals, as the session reads them.
const (
	ReasonNoPerson = "no person at the root of this ship's owner chain: nobody is asked"
	ReasonWaiting  = "still waiting for your owner on this exact action"
	ReasonAsked    = "asked your owner; a yes lets you retry this exact action"
	// ReasonUnreadable fails closed when the ship's approvals cannot be read or kept.
	ReasonUnreadable = "the approvals of this ship could not be read: nobody is asked"
)

// The outcomes a request ends with (approval path 4.8).
const (
	OutcomeAllowedOnce    = "allowed-once"
	OutcomeAllowedSession = "allowed-session"
	OutcomeDenied         = "denied"
	OutcomeNotAsked       = "not-asked"
	OutcomeWithdrawn      = "withdrawn"
)

// The kinds whoami names an owner root by.
const (
	RootPerson = "person"
	RootArgo   = "argo"
)

// recentMax is how many decided requests a ship keeps for its crew status.
const recentMax = 20

// problemsMax is how many approval problems a ship keeps for its crew status.
const problemsMax = 20

// The kinds of an approval problem (aeolus-fleet docs/design/approval-problems, A1).
const (
	ProblemAskingFailed     = "asking-failed"
	ProblemAnswerNotCounted = "answer-not-counted"
)

// The approval path 4.1 check an answer not counted failed, as its problem's cause (approval-problems, A4).
const (
	CheckQuestion  = "question"
	CheckOwner     = "owner"
	CheckRoot      = "root"
	CheckDecidedBy = "decided-by"
)

// Call is one exact action of a session: the harness, the tool and its whole, unmasked input.
type Call struct {
	Harness string          `json:"harness"`
	Tool    string          `json:"tool"`
	Input   json.RawMessage `json:"input"`
}

// isSame compares the exact action: the same harness and tool, and the same input whatever its key order and spacing.
func (c Call) isSame(other Call) bool {
	return c.Harness == other.Harness && c.Tool == other.Tool && bytes.Equal(canonical(c.Input), canonical(other.Input))
}

// canonical is the input as Go writes it again: keys sorted, no spacing, numbers as written.
func canonical(input json.RawMessage) []byte {
	decoder := json.NewDecoder(bytes.NewReader(input))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return input
	}
	text, err := json.Marshal(value)
	if err != nil {
		return input
	}
	return text
}

// Trigger is what asked: a guard ask rule, with its set and commit, or the harness's own permission prompt.
type Trigger struct {
	Kind   string `json:"kind"`
	Rule   string `json:"rule,omitempty"`
	Set    string `json:"set,omitempty"`
	Commit string `json:"commit,omitempty"`
}

// HarnessPermission is Claude Code's permission prompt.
var HarnessPermission = Trigger{Kind: "harness-permission"}

// Verdict is the check's answer: allowed, or refused with the reason the session reads.
type Verdict struct {
	IsAllowed bool
	Reason    string
}

// Ship is a crewed ship by its id and name.
type Ship struct{ ID, Name string }

// Owner is the ship's direct owner and the kind at its owner chain's root, as whoami answers them now.
type Owner struct {
	ShipID, Name string
	// Kind is the direct owner's kind: person, agent, app or argo.
	Kind string
	// Root is the kind at the root of the owner chain: person or argo.
	Root string
}

// Owners read whoami as the ship.
type Owners interface {
	Whoami(ctx context.Context, ship string) (Owner, error)
}

// Task is the task handed to the session: its message and headline; none when nothing is handed.
type Task struct{ MessageID, Headline string }

// Question is an approval request as the plugin's ask script sends it to the owner.
type Question struct {
	ID, Title, Context string
	// OwnerID is the direct owner it goes to.
	OwnerID  string
	Approval json.RawMessage
}

// Reply is an answer still in the plugin's store, not handed to the session.
type Reply struct {
	DeliveryID, MessageID, SenderShipID, SenderName, InReplyTo, Payload string
}

// Asker reaches the owner through the plugin's scripts only.
type Asker interface {
	Task(ctx context.Context, ship string) (Task, error)
	// Ask sends the question and answers its message id; the same id is sent again with the same key.
	Ask(ctx context.Context, ship string, question Question) (string, error)
	Withdraw(ctx context.Context, ship string, questionID string) error
	// Receive answers the next answer in the plugin's store not yet finished; false when there is none.
	Receive(ctx context.Context, ship string) (Reply, bool, error)
	// Finish acknowledges the answer: taken before hand-over, or left for ordinary hand-over.
	Finish(ctx context.Context, ship string, deliveryID string, isTaken bool) error
}

// Store keeps each ship's approvals outside its worktree, across restarts.
type Store interface {
	Load(ship string) (State, error)
	Save(ship string, state State) error
	Remove(ship string) error
}

// State is one ship's approvals: what its owner root last read, its open requests, its grants, the lines to tell its session and its
// recent outcomes.
type State struct {
	OwnerRoot string    `json:"ownerRoot,omitempty"`
	Requests  []Request `json:"requests,omitempty"`
	Grants    []Grant   `json:"grants,omitempty"`
	Lines     []string  `json:"lines,omitempty"`
	Recent    []Recent  `json:"recent,omitempty"`
	// Problems are the last 20 asking failures and answers not counted, newest first, kept after their request moves on.
	Problems []Problem `json:"problems,omitempty"`
	// Revision counts every change to what the crew status shows.
	Revision int `json:"revision,omitempty"`
}

// Request is one open approval request. Its question is built once and sent again unchanged until it goes.
type Request struct {
	RequestID  string    `json:"requestId"`
	QuestionID string    `json:"questionId"`
	Call       Call      `json:"call"`
	Trigger    Trigger   `json:"trigger"`
	At         time.Time `json:"at"`
	// Question is the question as built at its first send, kept for every retry; none before.
	Question *Question `json:"question,omitempty"`
	// MessageID is the question's message once sent; empty while it is not.
	MessageID string `json:"messageId,omitempty"`
	Failure   string `json:"failure,omitempty"`
}

// Grant allows one exact call: once, or for the ship's session until it is released.
type Grant struct {
	Call   Call `json:"call"`
	IsOnce bool `json:"isOnce,omitempty"`
}

// DecidedBy is who decided: an agent or app by its ship name, or a person, never named.
type DecidedBy struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
}

// Recent is one ended request, as the crew status shows it.
type Recent struct {
	At        time.Time  `json:"at"`
	Action    string     `json:"action"`
	Trigger   Trigger    `json:"trigger"`
	Outcome   string     `json:"outcome"`
	DecidedBy *DecidedBy `json:"decidedBy"`
	Chain     []string   `json:"chain"`
}

// Problem is an approval that could not go on while its request stayed open: one per request and kind, with the first and latest time,
// how often, and the latest cause (approval-problems, A3). It names no ship or person (A5).
type Problem struct {
	RequestID string    `json:"requestId"`
	Kind      string    `json:"kind"`
	At        time.Time `json:"at"`
	FirstAt   time.Time `json:"firstAt"`
	Count     int       `json:"count"`
	Action    string    `json:"action"`
	Trigger   Trigger   `json:"trigger"`
	// Cause is the masked reading of an asking failure, or the failed check of an answer not counted.
	Cause string `json:"cause"`
	// MessageID is the answer not counted; none for an asking failure.
	MessageID string `json:"messageId,omitempty"`
}

// Approvals is the approval check and the asking behind it, for every ship of this trierarch.
type Approvals struct {
	Store  Store
	Owners Owners
	Asker  Asker
	Now    func() time.Time
	// NewID is a new uuid.
	NewID func() string
	// Mask replaces the credentials the trierarch holds before text leaves the computer.
	Mask func(string) string
	// Background runs the read of whoami a refusal for no person starts, never holding the call.
	Background func(func())
	// Activity reports the session's asked and answered events with the tool's name.
	Activity func(ship, kind, tool string, at time.Time)
	Log      func(string)

	locks sync.Map
	// rootsRead holds each ship whose owner root this process read in a run, so the first run after a start reads it afresh.
	rootsRead sync.Map
}

// lock serialises one ship's state between the check and the run pass.
func (a *Approvals) lock(ship string) func() {
	value, _ := a.locks.LoadOrStore(ship, &sync.Mutex{})
	mu, _ := value.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// update applies change to the ship's state under its lock, saving it when change says it changed.
func (a *Approvals) update(ship string, change func(*State) bool) error {
	unlock := a.lock(ship)
	defer unlock()
	state, err := a.Store.Load(ship)
	if err != nil {
		return fmt.Errorf("load the approvals of %s: %w", ship, err)
	}
	if !change(&state) {
		return nil
	}
	if err := a.Store.Save(ship, state); err != nil {
		return fmt.Errorf("keep the approvals of %s: %w", ship, err)
	}
	return nil
}

// Check answers a call of the ship at once, from its state alone (approval path 4.2): a grant allows, a root without a person refuses
// with nobody asked, a root not read yet refuses as unreadable with nobody asked, an open request for the same call refuses as still waiting, and otherwise the request is recorded and refused as
// asked. It never calls the fleet.
func (a *Approvals) Check(_ context.Context, ship string, call Call, trigger Trigger) Verdict {
	verdict := Verdict{Reason: ReasonUnreadable}
	isRootArgo, isRootUnread := false, false
	err := a.update(ship, func(state *State) bool {
		if at := slices.IndexFunc(state.Grants, func(grant Grant) bool { return grant.Call.isSame(call) }); at >= 0 {
			verdict = Verdict{IsAllowed: true}
			if state.Grants[at].IsOnce {
				state.Grants = slices.Delete(state.Grants, at, at+1)
				return true
			}
			return false
		}
		if state.OwnerRoot == "" {
			// Not read yet: nobody may be at the root, so nothing is asked until the read lands.
			isRootUnread = true
			return false
		}
		if state.OwnerRoot == RootArgo {
			isRootArgo = true
			verdict = Verdict{Reason: ReasonNoPerson}
			state.record(Recent{At: a.Now(), Action: a.summary(call), Trigger: trigger, Outcome: OutcomeNotAsked, Chain: []string{}})
			return true
		}
		if slices.ContainsFunc(state.Requests, func(request Request) bool { return request.Call.isSame(call) }) {
			verdict = Verdict{Reason: ReasonWaiting}
			return false
		}
		id := a.NewID()
		state.Requests = append(state.Requests, Request{RequestID: id, QuestionID: id, Call: call, Trigger: trigger, At: a.Now()})
		state.Revision++
		verdict = Verdict{Reason: ReasonAsked}
		return true
	})
	if err != nil {
		a.Log(fmt.Sprintf("approval check of %s: %v", ship, err))
		return Verdict{Reason: ReasonUnreadable}
	}
	if isRootArgo || isRootUnread {
		// The stored root may be stale the other way, or not read yet: read it afresh, so the next retry is asked once a person is at
		// the root.
		a.Background(func() { a.readRoot(context.Background(), ship) })
	}
	return verdict
}

// ReadOwnerRoot reads whoami and keeps the owner root it answers, as the trierarch does before a session starts, so its first call is
// never asked of a chain with no person at its root (approval path 4.3).
func (a *Approvals) ReadOwnerRoot(ctx context.Context, ship string) error {
	_, err := a.readRoot(ctx, ship)
	return err
}

// readRoot reads whoami and keeps the owner root it answers.
func (a *Approvals) readRoot(ctx context.Context, ship string) (Owner, error) {
	owner, err := a.Owners.Whoami(ctx, ship)
	if err != nil {
		return owner, err
	}
	return owner, a.update(ship, func(state *State) bool {
		if state.OwnerRoot == owner.Root {
			return false
		}
		state.OwnerRoot = owner.Root
		return true
	})
}

// record keeps an ended request among the recent ones, the last 20.
func (s *State) record(recent Recent) {
	s.Recent = append(s.Recent, recent)
	if len(s.Recent) > recentMax {
		s.Recent = s.Recent[len(s.Recent)-recentMax:]
	}
	s.Revision++
}

// note keeps a problem newest first: it updates the request's entry of its kind, counting it again from its first time, or adds one, the
// last 20 kept.
func (s *State) note(problem Problem) {
	problem.Count, problem.FirstAt = 1, problem.At
	at := slices.IndexFunc(s.Problems, func(kept Problem) bool { return kept.RequestID == problem.RequestID && kept.Kind == problem.Kind })
	if at >= 0 {
		problem.Count, problem.FirstAt = s.Problems[at].Count+1, s.Problems[at].FirstAt
		s.Problems = slices.Delete(s.Problems, at, at+1)
	}
	s.Problems = append([]Problem{problem}, s.Problems...)
	if len(s.Problems) > problemsMax {
		s.Problems = s.Problems[:problemsMax]
	}
	s.Revision++
}
