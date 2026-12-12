package runpass

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
)

type keptEnd struct {
	ExitReason, SessionID, StartedAt, EndedAt string
	Lines                                     []struct{ Line string }
}

func anExitedSession(t *testing.T, beforeStop ...func(*aPass, string)) (*aPass, string, string, []byte, keptEnd) {
	t.Helper()
	p := aRunPass(t)
	p.crewed(t)
	at := paths.Of(t.TempDir(), "")
	p.pass.Paths = at
	data, err := json.Marshal(p.store.state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at.State, data, 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(at.Sessions, scout)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "session-id"), []byte("session-first"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "secret-env.json"), []byte(`{"END_SECRET":"fake-end-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	var events strings.Builder
	for i := 1; i <= 201; i++ {
		fmt.Fprintf(&events, "line %03d aeolus_ct_v1_scout fake-end-secret\n", i)
	}
	if err := os.WriteFile(filepath.Join(folder, "events.jsonl"), []byte(events.String()), 0600); err != nil {
		t.Fatal(err)
	}
	if len(beforeStop) > 0 {
		p.sessions.beforeStop = func(id string) { beforeStop[0](p, id) }
	}
	p.sessions.observed = []sessions.Observed{{ShipID: scout, Status: "exited", ExitReason: "exit status 101 aeolus_ct_v1_scout"}}
	p.run(t)
	path := filepath.Join(at.Home, "ended", scout+".json")
	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var end keptEnd
	if err := json.Unmarshal(kept, &end); err != nil {
		t.Fatal(err)
	}
	return p, folder, path, kept, end
}

func TestExitedSessionMasksEnd(t *testing.T) {
	_, _, _, kept, end := anExitedSession(t)
	if end.ExitReason != "exit status 101 [masked: crew token]" {
		t.Errorf("exit reason = %q, want masked exit status", end.ExitReason)
	}
	for _, secret := range []string{"aeolus_ct_v1_scout", "fake-end-secret"} {
		if strings.Contains(string(kept), secret) {
			t.Errorf("kept end contains %q, want masked", secret)
		}
	}
}

func TestExitedSessionKeepsLast200Lines(t *testing.T) {
	_, _, _, _, end := anExitedSession(t)
	if len(end.Lines) != 200 {
		t.Fatalf("line count = %d, want 200", len(end.Lines))
	}
	for i, want := range map[int]string{0: "line 002 [masked: crew token] [masked: secret variable END_SECRET]", 199: "line 201 [masked: crew token] [masked: secret variable END_SECRET]"} {
		if got := end.Lines[i].Line; got != want {
			t.Errorf("line %d = %q, want %q", i, got, want)
		}
	}
}

func TestExitedSessionKeepsSessionFacts(t *testing.T) {
	_, _, _, _, end := anExitedSession(t)
	if end.SessionID != "session-first" {
		t.Errorf("session ID = %q, want session-first", end.SessionID)
	}
	if end.StartedAt == "" || end.EndedAt == "" {
		t.Errorf("times = %q, %q, want both populated", end.StartedAt, end.EndedAt)
	}
}

func TestExitedSessionKeepsPrivateEnd(t *testing.T) {
	_, _, path, _, _ := anExitedSession(t)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Errorf("mode of %s = %o, want 600", path, got)
	}
}

func restartExitedSession(t *testing.T, p *aPass) {
	t.Helper()
	p.fleet.requests = []reconciler.Request{aRequest("restarting")}
	p.pass.Now = func() time.Time { return now.Add(5 * time.Second) }
	p.run(t)
}

func TestEndExistsBeforeHoldRemoval(t *testing.T) {
	called := false
	p, _, _, _, _ := anExitedSession(t, func(p *aPass, shipID string) {
		called = true
		if shipID != scout {
			t.Fatalf("stopping %s, want %s", shipID, scout)
		}
		path := filepath.Join(p.pass.Paths.Home, "ended", scout+".json")
		if _, err := os.Stat(path); err != nil {
			t.Errorf("stat end before stop = %v, want file", err)
		}
	})
	p.fleet.requests = []reconciler.Request{aRequest("releasing")}
	p.run(t)
	if !called {
		t.Fatal("stop called = false, want true")
	}
}

func TestEndIsKeptAcrossRestart(t *testing.T) {
	p, _, path, kept, _ := anExitedSession(t)
	restartExitedSession(t, p)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(kept) {
		t.Errorf("end after restart = %s, want %s", after, kept)
	}
}

func TestNextEndReplacesPreviousEnd(t *testing.T) {
	p, _, path, _, _ := anExitedSession(t)
	restartExitedSession(t, p)
	p.fleet.requests = []reconciler.Request{aRequest("running")}
	p.sessions.observed = []sessions.Observed{{ShipID: scout, Status: "exited", ExitReason: "exit status 2"}}
	p.run(t)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(after), "exit status 2") {
		t.Errorf("next end = %s, want exit status 2", after)
	}
}

func TestReleaseRemovesEnd(t *testing.T) {
	p, _, path, _, _ := anExitedSession(t)
	restartExitedSession(t, p)
	p.fleet.requests = []reconciler.Request{aRequest("releasing")}
	p.run(t)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("stat released end %s = %v, want not exist", path, err)
	}
}

func TestFailedEndWriteIsLoggedAndSessionStillRestarts(t *testing.T) {
	p := aRunPass(t)
	p.crewed(t)
	at := paths.Of(t.TempDir(), "")
	p.pass.Paths = at
	if err := os.MkdirAll(at.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at.Home, "ended"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	p.sessions.observed = []sessions.Observed{{ShipID: scout, Status: "exited", ExitReason: "exit status 1"}}
	p.run(t)
	if !strings.Contains(strings.Join(p.logged, "\n"), "keep last end") {
		t.Fatalf("missing end failure log: %q", p.logged)
	}
	p.fleet.requests = []reconciler.Request{aRequest("restarting")}
	p.pass.Now = func() time.Time { return now.Add(5 * time.Second) }
	p.run(t)
	if p.store.state.Entries[scout].State != "running" {
		t.Fatalf("restart state = %s", p.store.state.Entries[scout].State)
	}
}

// aGivenBackSession crews scout, its session writing events with a crew token and a secret variable in them, then lets its launch window pass with no activity: its request is given back. It answers the pass and where the given-back end is kept.
func aGivenBackSession(t *testing.T) (*aPass, string) {
	t.Helper()
	p := aRunPass(t)
	at := paths.Of(t.TempDir(), "")
	p.pass.Paths = at
	p.fleet.requests = []reconciler.Request{aRequest("")}
	p.run(t)
	data, err := json.Marshal(p.store.state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at.State, data, 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(at.Sessions, scout)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "secret-env.json"), []byte(`{"END_SECRET":"fake-end-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	events := `{"type":"aeolus.stderr","line":"Error: aeolus_ct_v1_scout fake-end-secret"}` + "\n"
	if err := os.WriteFile(filepath.Join(folder, "events.jsonl"), []byte(events), 0600); err != nil {
		t.Fatal(err)
	}
	p.fleet.requests = []reconciler.Request{aRequest("crewing")}
	p.pass.Now = func() time.Time { return now.Add(time.Minute) }
	p.run(t)
	return p, filepath.Join(at.Home, "given-back", scout+".json")
}

func TestAGiveBackKeepsTheMaskedEndOfItsSessionPastTheShipsRemovalAndLogsWhere(t *testing.T) {
	p, path := aGivenBackSession(t)

	kept, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the given-back end: %v; logged %q", err, p.logged)
	}
	var end keptEnd
	if err := json.Unmarshal(kept, &end); err != nil {
		t.Fatal(err)
	}
	want := `{"type":"aeolus.stderr","line":"Error: [masked: crew token] [masked: secret variable END_SECRET]"}`
	if end.ExitReason != "no activity within a minute of its start" || len(end.Lines) != 1 || end.Lines[0].Line != want {
		t.Fatalf("kept %s, want the reason and the masked line %s", kept, want)
	}
	machine, _ := p.fleet.Name()
	if line := scout + ": given back, " + machine + ": no activity within a minute of its start; its session's end is kept in " + path; !slices.Contains(p.logged, line) {
		t.Fatalf("logged %q, want %q", p.logged, line)
	}
	if len(p.store.state.Entries) != 0 {
		t.Fatalf("entries %+v, want none", p.store.state.Entries)
	}
}

func TestAGiveBackWhoseEndCannotBeKeptIsStillGivenBackAndLogsWhy(t *testing.T) {
	p := aRunPass(t)
	at := paths.Of(t.TempDir(), "")
	p.pass.Paths = at
	if err := os.MkdirAll(at.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(at.Home, "given-back"), []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at.State, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}

	p.givenBack(t)

	machine, _ := p.fleet.Name()
	if len(p.store.state.Entries) != 0 || !slices.ContainsFunc(p.logged, func(line string) bool {
		return strings.HasPrefix(line, scout+": given back, "+machine+": no activity within a minute of its start; its session's end could not be kept: ")
	}) {
		t.Fatalf("entries %+v, logged %q, want it given back with why its end was not kept", p.store.state.Entries, p.logged)
	}
}

func TestAGivenBackReasonIsMaskedBeforeItReachesTheFleetAndTheLog(t *testing.T) {
	p := aRunPass(t)
	at := paths.Of(t.TempDir(), "")
	p.pass.Paths = at
	p.harness.problem = errors.New("Error: fake-end-secret")
	p.fleet.requests = []reconciler.Request{aRequest("")}
	p.run(t)
	data, err := json.Marshal(p.store.state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(at.Home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(at.State, data, 0600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(at.Sessions, scout)
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "secret-env.json"), []byte(`{"END_SECRET":"fake-end-secret"}`), 0600); err != nil {
		t.Fatal(err)
	}

	p.run(t)
	p.run(t)

	machine, _ := p.fleet.Name()
	want := "giveBack " + scout + " 1 " + machine + ": crew failed 3 times: Error: [masked: secret variable END_SECRET]"
	if !slices.Contains(p.fleet.calls, want) {
		t.Fatalf("calls %q, want %q", p.fleet.calls, want)
	}
	for _, text := range append(slices.Clone(p.fleet.calls), p.logged...) {
		if (strings.HasPrefix(text, "giveBack ") || strings.Contains(text, ": given back, ")) && strings.Contains(text, "fake-end-secret") {
			t.Errorf("%q holds a secret", text)
		}
	}
}
