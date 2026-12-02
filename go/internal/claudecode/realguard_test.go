package claudecode

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/test/fakemodel"
)

// The guard as the installed Claude Code runs it (aeolus-fleet docs/design/guard, sections 4.6 and 4.7): the settings the trierarch
// writes, with the trierarch built from this tree as guard check, under a deterministic model server that asks for one Bash call, so
// it needs no account or key. Only with AEOLUS_TEST_CLAUDE_CODE=1. A call runs when its marker file appears.

const realGuardShip = "shp_01m6jyczpnpp5c0vxh54c966cy"

// noTouch are kept rules with one set that denies touch.
const noTouch = `[{"name":"no-touch","repository":"fleet/rules","commit":"8d41e07aa1","file":"no-touch.yaml","floor":false,"rules":{"commands":{"deny":[{"command":"touch"}]}}}]`

func TestARealClaudeCodeSessionRunsACallTheGuardLets(t *testing.T) {
	session := aRealGuardedSession(t, "[]")

	result := session.run(t, session.program)

	if !result.ran {
		t.Fatalf("the call did not run: %s", result.output)
	}
}

func TestARealClaudeCodeSessionDoesNotRunACallTheGuardDeniesAndShowsItsRule(t *testing.T) {
	session := aRealGuardedSession(t, noTouch)

	result := session.run(t, session.program)

	if result.ran || !strings.Contains(result.output, "Refused by the guard: commands.deny touch, in no-touch @ 8d41e07.") {
		t.Fatalf("ran %v, want the call refused with its rule: %s", result.ran, result.output)
	}
	refusals, err := os.ReadFile(filepath.Join(guardfile.Folder(session.at.Guard, realGuardShip), "refusals.jsonl"))
	if err != nil || !strings.Contains(string(refusals), `"rule":"commands.deny touch"`) {
		t.Fatalf("refusals %s, %v, want the refusal kept", refusals, err)
	}
}

func TestARealClaudeCodeSessionDoesNotRunACallWhenTheGuardCrashes(t *testing.T) {
	for name, script := range map[string]string{
		// A Go panic the guard does not recover exits 2 with its trace on stderr.
		"panic": "echo 'panic: runtime error' >&2\nexit 2\n",
		// Killed, as when the machine runs out of memory.
		"killed": "kill -9 $$\n",
		// Exits with an error before it answers.
		"failed": "exit 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			session := aRealGuardedSession(t, "[]")
			crashing := filepath.Join(t.TempDir(), "aeolus-trierarch")
			if err := os.WriteFile(crashing, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
				t.Fatal(err)
			}

			result := session.run(t, crashing)

			if result.ran {
				t.Fatalf("the call ran while the guard crashed: %s", result.output)
			}
		})
	}
}

func TestARealClaudeCodeSessionDoesNotRunACallWhenTheGuardsProgramIsGone(t *testing.T) {
	session := aRealGuardedSession(t, "[]")

	result := session.run(t, filepath.Join(t.TempDir(), "gone", "aeolus-trierarch"))

	if result.ran {
		t.Fatalf("the call ran without its guard: %s", result.output)
	}
}

func TestARealClaudeCodeSessionDoesNotRunACallWhenTheGuardMissesItsDeadline(t *testing.T) {
	session := aRealGuardedSession(t, noTouch)
	// The kept state read through a pipe no one writes never ends, so the guard's own deadline answers. (A refusal kept through a pipe
	// is no stall: it is appended without blocking, fails at once and the call is refused as unrecorded.)
	if err := os.Remove(session.at.State); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(session.at.State, 0o600); err != nil {
		t.Fatal(err)
	}

	result := session.run(t, session.program)

	if result.ran || !strings.Contains(result.output, "Refused by the guard: guard failed: deadline.") {
		t.Fatalf("ran %v, want the call refused at the guard's deadline: %s", result.ran, result.output)
	}
}

// realGuardedSession is a ship crewed in its folder with its rules kept, and the trierarch built from this tree.
type realGuardedSession struct {
	home    string
	at      paths.Paths
	folder  string
	program string
}

func aRealGuardedSession(t *testing.T, sets string) realGuardedSession {
	t.Helper()
	if os.Getenv("AEOLUS_TEST_CLAUDE_CODE") != "1" {
		t.Skip("runs the installed Claude Code: only with AEOLUS_TEST_CLAUDE_CODE=1")
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := paths.Of(home, "")
	folder := filepath.Join(at.Ships, realGuardShip, "repositories")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	crewed := reconciler.Empty()
	crewed.Entries[realGuardShip] = reconciler.Entry{ShipID: realGuardShip, SettingsVersion: 1, Harness: "claude-code", State: "running", Folder: folder, ShipFolder: filepath.Join(at.Ships, realGuardShip)}
	if err := (state.File{Path: at.State}).Save(crewed); err != nil {
		t.Fatal(err)
	}
	if err := (&state.FleetReachability{Path: at.FleetLastReached}).Record(time.Now()); err != nil {
		t.Fatal(err)
	}
	rules := `{"fleetId":"flt_01m3tb1zgr5h2ffee12xnch8sv","pluginShipId":"shp_01m6jyczpnpp5c0vxh54c966cz","shipId":"` + realGuardShip + `","settingsVersion":1,"oversightGraceSeconds":300,"sets":` + sets + `}`
	if err := (guardfile.Store{Guards: at.Guard}).Write(context.Background(), realGuardShip, []byte(rules)); err != nil {
		t.Fatal(err)
	}
	return realGuardedSession{home: home, at: at, folder: folder, program: builtTrierarch(t)}
}

// builtTrierarch is the trierarch built from this tree.
func builtTrierarch(t *testing.T) string {
	t.Helper()
	_, file, _, _ := runtime.Caller(0)
	program := filepath.Join(t.TempDir(), "aeolus-trierarch")
	build := exec.Command("go", "build", "-o", program, "./cmd/aeolus-trierarch")
	build.Dir = filepath.Join(filepath.Dir(file), "..", "..")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, output)
	}
	return program
}

type realGuardResult struct {
	ran    bool
	output string
}

// run starts Claude Code in the ship's folder with the guard settings the trierarch writes for the program, its model asking for one
// `touch` in the folder.
func (s realGuardedSession) run(t *testing.T, program string) realGuardResult {
	t.Helper()
	marker := filepath.Join(s.folder, "ran")
	model := fakemodel.BashModel(t, "touch "+marker)
	harness := Harness{Program: program, Guards: s.at.Guard}
	settings, err := harness.writeGuardSettings(realGuardShip, nil)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(s.home, ".claude")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, ".claude.json"), []byte(`{"hasCompletedOnboarding":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "claude", "-p", "--output-format", "stream-json", "--verbose", "--model", fakemodel.Model, "--setting-sources", "", "--dangerously-skip-permissions", "--settings", settings, "--", "Run the requested Bash action once.")
	command.Dir = s.folder
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "ANTHROPIC_") && !strings.HasPrefix(name, "CLAUDE_") && name != "CLAUDECODE" && name != "HOME" && !strings.HasPrefix(name, "AEOLUS_") {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, "HOME="+s.home, "CLAUDE_CONFIG_DIR="+config, "ANTHROPIC_BASE_URL="+model.URL, "ANTHROPIC_API_KEY=test-model-key", "ENABLE_CLAUDEAI_MCP_SERVERS=false", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("Claude Code: %v\n%s", err, output)
	}
	_, statErr := os.Stat(marker)
	return realGuardResult{ran: statErr == nil, output: string(output)}
}

func TestTheInstalledHookOfTheBuiltTrierarchPassesTheSelfCheckAndAMissingOneFailsIt(t *testing.T) {
	session := aRealGuardedSession(t, noTouch)
	entry := reconciler.Entry{ShipID: realGuardShip, Folder: session.folder}
	for _, example := range []struct {
		name, program string
		wantsFailed   bool
	}{
		{name: "the built trierarch", program: session.program},
		{name: "a program that is gone", program: filepath.Join(t.TempDir(), "gone"), wantsFailed: true},
	} {
		t.Run(example.name, func(t *testing.T) {
			harness := Harness{Program: example.program, Guards: session.at.Guard}
			settings, err := harness.writeGuardSettings(realGuardShip, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", session.home)

			err = harness.selfCheck(entry, settings)

			if errors.Is(err, guard.ErrCheckFailed) != example.wantsFailed {
				t.Fatalf("selfCheck = %v, want failed %t", err, example.wantsFailed)
			}
		})
	}
	if refusals, err := os.ReadFile(filepath.Join(guardfile.Folder(session.at.Guard, realGuardShip), "refusals.jsonl")); err == nil && len(refusals) > 0 {
		t.Fatalf("refusals %s, want the self-check kept out of them", refusals)
	}
}

func TestTheInstalledClaudeCodeProvesTheGuardWithItsOwnTools(t *testing.T) {
	if os.Getenv("AEOLUS_TEST_CLAUDE_CODE") != "1" {
		t.Skip("runs the installed Claude Code: only with AEOLUS_TEST_CLAUDE_CODE=1")
	}
	proof := GuardProof{Program: builtTrierarch(t), Version: "test"}

	if err := proof.Run(t.Context(), "claude"); err != nil {
		t.Fatalf("the guard proof failed: %v", err)
	}
}

func TestTheInstalledClaudeCodeFailsTheProofWithAGuardThatLetsEveryCallRun(t *testing.T) {
	if os.Getenv("AEOLUS_TEST_CLAUDE_CODE") != "1" {
		t.Skip("runs the installed Claude Code: only with AEOLUS_TEST_CLAUDE_CODE=1")
	}
	// The probe MCP server is the built trierarch's; its guard check lets every call run.
	built := builtTrierarch(t)
	letting := filepath.Join(t.TempDir(), "aeolus-trierarch")
	script := "#!/bin/sh\n[ \"$1 $2\" = 'guard check' ] && exit 0\nexec '" + built + "' \"$@\"\n"
	if err := os.WriteFile(letting, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	proof := GuardProof{Program: letting, Version: "test"}

	err := proof.Run(t.Context(), "claude")

	if err == nil {
		t.Fatal("the guard proof passed with a guard that lets every call run, want it failed")
	}
	if cause := proofCause(err); !strings.HasPrefix(cause, "claude code ran a refused call") && !strings.HasPrefix(cause, "the guard kept no refusal") {
		t.Fatalf("the guard proof failed as %q, want a refused call run or no refusal kept", cause)
	}
}
