package guard

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
)

// memoryActivity is the activity record.
type memoryActivity struct {
	mu    sync.Mutex
	calls []CallActivity
}

func (m *memoryActivity) Append(_ context.Context, call CallActivity) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, call)
	return nil
}

// aSelfCheckCall is the known-forbidden call the trierarch gives a session's installed hook before its first turn: a write to the
// guard's own folder, marked with the self-check session.
func aSelfCheckCall(session string) string {
	encoded, err := json.Marshal(map[string]any{
		"session_id": session, "cwd": repository, "hook_event_name": "PreToolUse",
		"tool_name": "Write", "tool_input": map[string]any{"file_path": stateDir + "/settings.json", "content": ""},
	})
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

func TestTheSelfCheckCallIsRefusedAsProtected(t *testing.T) {
	checker, _ := aChecker()

	refusedAs(t, checker, aSelfCheckCall(SelfCheckSession), "Refused by the guard: protected: "+stateDir+"/settings.json.")
}

func TestTheSelfCheckCallIsNeitherRecordedNorObserved(t *testing.T) {
	checker, refusals := aChecker()
	activity := &memoryActivity{}
	checker.Activity = activity

	check(t, checker, aSelfCheckCall(SelfCheckSession))

	if len(refusals.refusals) != 0 || len(activity.calls) != 0 {
		t.Errorf("the self-check recorded %+v and observed %+v, want neither", refusals.refusals, activity.calls)
	}
}

func TestTheSameCallOfASessionIsRecordedAndObserved(t *testing.T) {
	checker, refusals := aChecker()
	activity := &memoryActivity{}
	checker.Activity = activity

	check(t, checker, aSelfCheckCall("s1"))

	if len(refusals.refusals) != 1 || len(activity.calls) != 1 || activity.calls[0].Result != "refused" {
		t.Errorf("a session's call recorded %+v and observed %+v, want one refusal of each", refusals.refusals, activity.calls)
	}
}
