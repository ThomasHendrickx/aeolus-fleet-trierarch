package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

const (
	aShipID     = "shp_01m8s4rna3g26z83n019rpjr00"
	anOwnerID   = "shp_01m8s4rna3g26z83n019rpjr01"
	aNewOwnerID = "shp_01m8s4rna3g26z83n019rpjr02"
	aShipName   = "build-7"
)

// memoryStore keeps each ship's state in memory, as a restart would read it from disk.
type memoryStore struct {
	mu     sync.Mutex
	states map[string][]byte
}

func newMemoryStore() *memoryStore { return &memoryStore{states: map[string][]byte{}} }

func (s *memoryStore) Load(ship string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var state State
	text, ok := s.states[ship]
	if !ok {
		return state, nil
	}
	return state, json.Unmarshal(text, &state)
}

func (s *memoryStore) Save(ship string, state State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	text, err := json.Marshal(state)
	s.states[ship] = text
	return err
}

func (s *memoryStore) Remove(ship string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.states, ship)
	return nil
}

// fakeOwners answers whoami as the fleet would now.
type fakeOwners struct {
	owner Owner
	err   error
	reads int
	// queue is what whoami answers at its next reads, one each, as the owner chain changes between two reads; the last stays.
	queue []Owner
}

func (o *fakeOwners) Whoami(context.Context, string) (Owner, error) {
	o.reads++
	if len(o.queue) > 0 {
		o.owner, o.queue = o.queue[0], o.queue[1:]
	}
	return o.owner, o.err
}

func aPersonOwner() Owner {
	return Owner{ShipID: anOwnerID, Name: "thomas", Kind: "person", Root: "person"}
}

// asked is one question as the plugin's ask script sent it.
type asked struct {
	Question
	Ship string
}

// fakeAsker stands in for the plugin's scripts: asks, withdrawals, the handed task and the answers in its store.
type fakeAsker struct {
	task     Task
	asks     []asked
	failAsks int
	// askFailure is what a failing ask answers; the fleet not answering when unset.
	askFailure error
	withdrawn  []string
	// failWithdraws is how many withdrawals fail before one goes through.
	failWithdraws int
	replies       []Reply
	taken         []string
	kept          []string
}

func (a *fakeAsker) Task(context.Context, string) (Task, error) { return a.task, nil }

func (a *fakeAsker) Ask(_ context.Context, ship string, question Question) (string, error) {
	a.asks = append(a.asks, asked{Question: question, Ship: ship})
	if a.failAsks > 0 {
		a.failAsks--
		if a.askFailure != nil {
			return "", a.askFailure
		}
		return "", errors.New("the fleet did not answer")
	}
	return "msg_" + question.ID, nil
}

func (a *fakeAsker) Withdraw(_ context.Context, _ string, questionID string) error {
	if a.failWithdraws > 0 {
		a.failWithdraws--
		return errors.New("the fleet did not answer")
	}
	a.withdrawn = append(a.withdrawn, questionID)
	return nil
}

func (a *fakeAsker) Receive(context.Context, string) (Reply, bool, error) {
	for _, reply := range a.replies {
		if !a.isFinished(reply.DeliveryID) {
			return reply, true, nil
		}
	}
	return Reply{}, false, nil
}

func (a *fakeAsker) isFinished(delivery string) bool {
	for _, finished := range append(append([]string{}, a.taken...), a.kept...) {
		if finished == delivery {
			return true
		}
	}
	return false
}

func (a *fakeAsker) Finish(_ context.Context, _ string, delivery string, isTaken bool) error {
	if isTaken {
		a.taken = append(a.taken, delivery)
	} else {
		a.kept = append(a.kept, delivery)
	}
	return nil
}

// lastAsked is the last question sent, failing the test when none was.
func (a *fakeAsker) lastAsked(t *testing.T) asked {
	t.Helper()
	if len(a.asks) == 0 {
		t.Fatal("no question was sent")
	}
	return a.asks[len(a.asks)-1]
}

// answer puts the owner's answer to the question into the plugin's store.
func (a *fakeAsker) answer(question asked, sender string, payload string) {
	a.replies = append(a.replies, Reply{DeliveryID: fmt.Sprintf("dlv_%d", len(a.replies)), MessageID: fmt.Sprintf("msg_01m8s4rna3g26z83n019rpja%02d", len(a.replies)), SenderShipID: sender, InReplyTo: "msg_" + question.ID, Payload: payload})
}

type activityReport struct{ Kind, Tool string }

type fixture struct {
	store      *memoryStore
	owners     *fakeOwners
	asker      *fakeAsker
	activities []activityReport
	approvals  *Approvals
	ids        int
	// now is the fixture's clock, moved by the test.
	now time.Time
}

// newFixture is a crewed ship whose owner chain has a person at its root, as the trierarch read it before its session started.
func newFixture() *fixture {
	f := newUnreadFixture()
	if err := f.store.Save(aShipID, State{OwnerRoot: RootPerson}); err != nil {
		panic(err)
	}
	return f
}

// newUnreadFixture is a ship whose owner root the trierarch has not read yet.
func newUnreadFixture() *fixture {
	f := &fixture{store: newMemoryStore(), owners: &fakeOwners{owner: aPersonOwner()}, asker: &fakeAsker{}, now: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)}
	f.approvals = f.over(f.store)
	return f
}

// over is the approvals of a trierarch over the store, as a restarted one reads it.
func (f *fixture) over(store Store) *Approvals {
	return &Approvals{
		Store:  store,
		Owners: f.owners,
		Asker:  f.asker,
		Now:    func() time.Time { return f.now },
		NewID: func() string {
			f.ids++
			return fmt.Sprintf("00000000-0000-4000-8000-%012d", f.ids)
		},
		Mask:       func(text string) string { return text },
		Background: func(read func()) { read() },
		Activity: func(_ string, kind, tool string, _ time.Time) {
			f.activities = append(f.activities, activityReport{kind, tool})
		},
		Log: func(string) {},
	}
}

func (f *fixture) check(t *testing.T, call Call) Verdict {
	t.Helper()
	return f.approvals.Check(context.Background(), aShipID, call, HarnessPermission)
}

func (f *fixture) run(t *testing.T) {
	t.Helper()
	f.approvals.Run(context.Background(), Ship{ID: aShipID, Name: aShipName})
}

func aBashCall(command string) Call {
	input, _ := json.Marshal(map[string]string{"command": command})
	return Call{Harness: "claude-code", Tool: "Bash", Input: input}
}

func (f *fixture) state(t *testing.T) State {
	t.Helper()
	state, err := f.store.Load(aShipID)
	if err != nil {
		t.Fatal(err)
	}
	return state
}
