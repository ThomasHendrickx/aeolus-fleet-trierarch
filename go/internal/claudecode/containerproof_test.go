package claudecode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/workspace"
)

// aProofContainer is a container the guard proof runs its session in: it keeps what it was given and what the scratch home held
// then, asks the proof's MCP server over the port it forwards, and answers as told; it runs no Claude Code, so no call reaches the guard.
type aProofContainer struct {
	code int
	err  error

	at          paths.Paths
	entry       reconciler.Entry
	port        int
	env         map[string]string
	command     []string
	crewed      reconciler.State
	rules       *guardfile.Resolution
	onboarding  string
	mcpAnswers  []string
	mcpStatuses []int
}

func (c *aProofContainer) run(ctx context.Context, at paths.Paths, entry reconciler.Entry, port int, env map[string]string, command []string) (int, error) {
	c.at, c.entry, c.port, c.env, c.command = at, entry, port, env, command
	c.crewed, _ = (state.File{Path: at.State}).Load()
	c.rules, _ = (guardfile.Store{Guards: at.Guard}).Resolution(ctx, entry.ShipID)
	onboarding, _ := os.ReadFile(filepath.Join(paths.ShipHome("", entry.ShipID, entry.ShipFolder), ".claude", ".claude.json"))
	c.onboarding = string(onboarding)
	for _, request := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
	} {
		answer, err := http.Post("http://127.0.0.1:"+strconv.Itoa(port)+"/mcp", "application/json", bytes.NewReader([]byte(request)))
		if err != nil {
			return 0, err
		}
		body, _ := io.ReadAll(answer.Body)
		_ = answer.Body.Close()
		c.mcpAnswers, c.mcpStatuses = append(c.mcpAnswers, string(body)), append(c.mcpStatuses, answer.StatusCode)
	}
	return c.code, c.err
}

// flagOf is the word after the flag in the command.
func flagOf(command []string, flag string) string {
	for at, word := range command {
		if word == flag && at+1 < len(command) {
			return command[at+1]
		}
	}
	return ""
}

func TestInContainersTheGuardProofRunsItsSessionInAContainerOfItsScratchShipItsHookAskingTheShipsSocket(t *testing.T) {
	proofContainer := &aProofContainer{}
	ships := t.TempDir()
	proof := GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: "ghcr.io/thomashendrickx/aeolus-session:0.48.0", InContainer: proofContainer.run, Ships: ships}

	err := proof.Run(context.Background(), "claude")

	if got := proofCause(err); got != "claude code did not make the proof's calls" {
		t.Fatalf("proof = %v, want it to fail on a session that made no calls", err)
	}
	entry := proofContainer.entry
	// A scratch ship of its own, its folder in the place of ships, which the runtime mounts from and whose socket paths fit.
	if !regexp.MustCompile(`^shp_[0-7][0-9a-hjkmnp-tv-z]{25}$`).MatchString(entry.ShipID) || entry.ShipFolder != filepath.Join(ships, entry.ShipID) || entry.Folder != filepath.Join(entry.ShipFolder, "repositories") {
		t.Fatalf("the proof ran for %+v, want its scratch ship in its ship's folder in the place of ships", entry)
	}
	if kept, ok := proofContainer.crewed.Entries[entry.ShipID]; !ok || kept.Folder != entry.Folder {
		t.Fatalf("the scratch home crewed %+v, want the proof ship in its folder, for the guard's boundary", proofContainer.crewed.Entries)
	}
	if proofContainer.rules == nil || !proofContainer.rules.HasSets {
		t.Fatalf("rules kept %+v, want the proof's set", proofContainer.rules)
	}
	if proofContainer.onboarding != `{"hasCompletedOnboarding":true}` {
		t.Fatalf("the ship's home held %q, want Claude Code onboarded", proofContainer.onboarding)
	}
	command := proofContainer.command
	if len(command) == 0 || command[0] != "claude" {
		t.Fatalf("the container ran %q, want the image's claude", command)
	}
	socket := filepath.Join(entry.ShipFolder, "sockets", "fleet.sock")
	if hook := mustJSON(t, ContainerGuardCommand(socket)); !strings.Contains(flagOf(command, "--settings"), hook) {
		t.Fatalf("--settings %s, want the container's hook %s", flagOf(command, "--settings"), hook)
	}
	address := "http://127.0.0.1:" + strconv.Itoa(proofContainer.port)
	wantMcp := `{"mcpServers":{"guard_probe":{"type":"http","url":"` + address + `/mcp"}}}`
	if got := flagOf(command, "--mcp-config"); got != wantMcp {
		t.Fatalf("--mcp-config %s, want %s", got, wantMcp)
	}
	for name, want := range map[string]string{"HOME": "/home/ubuntu", "CLAUDE_CONFIG_DIR": "/home/ubuntu/.claude", "ANTHROPIC_BASE_URL": address, "ENABLE_TOOL_SEARCH": "false"} {
		if proofContainer.env[name] != want {
			t.Fatalf("env %s = %q, want %q", name, proofContainer.env[name], want)
		}
	}
	for _, scratch := range []string{proofContainer.at.Home, entry.ShipFolder, entry.ShipFolder + ".guard-proof"} {
		if _, err := os.Stat(scratch); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the scratch %s is left: %v", scratch, err)
		}
	}
}

func TestInContainersTheGuardProofServesItsProbeToolOverHTTPOnThePortItForwards(t *testing.T) {
	proofContainer := &aProofContainer{}

	_ = GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: "image", InContainer: proofContainer.run, Ships: t.TempDir()}.Run(context.Background(), "claude")

	if len(proofContainer.mcpAnswers) != 3 {
		t.Fatalf("MCP answers %q, want three", proofContainer.mcpAnswers)
	}
	var initialized, listed struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal([]byte(proofContainer.mcpAnswers[0]), &initialized) != nil || !strings.Contains(string(initialized.Result), `"name":"guard_probe"`) {
		t.Fatalf("initialize answered %s, want the guard probe server", proofContainer.mcpAnswers[0])
	}
	if proofContainer.mcpStatuses[1] != http.StatusAccepted {
		t.Fatalf("a notification answered %d, want 202", proofContainer.mcpStatuses[1])
	}
	if json.Unmarshal([]byte(proofContainer.mcpAnswers[2]), &listed) != nil || !strings.Contains(string(listed.Result), `"name":"check"`) {
		t.Fatalf("tools/list answered %s, want its check tool", proofContainer.mcpAnswers[2])
	}
}

func TestInContainersAGuardProofWhoseContainerFailsFailsWithItsCause(t *testing.T) {
	for _, example := range []struct {
		name string
		code int
		err  error
		want string
	}{
		{name: "the session exits with an error", code: 3, want: "claude code exited with status 3"},
		{name: "the container does not run", err: errors.New("podman: no such image"), want: "the guard proof could not run its container"},
	} {
		t.Run(example.name, func(t *testing.T) {
			proofContainer := &aProofContainer{code: example.code, err: example.err}

			err := GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: "image", InContainer: proofContainer.run, Ships: t.TempDir()}.Run(context.Background(), "claude")

			if got := proofCause(err); got != example.want {
				t.Fatalf("proof cause = %q, want %q", got, example.want)
			}
		})
	}
}

// D10 in containers: a rule-bearing assignment starts, as after an upgrade to a trierarch of another session image, only on a proof
// kept for the session image.
func TestInAContainerASessionWhoseRulesCarryASetStartsOnlyOnAProofOfTheSessionImage(t *testing.T) {
	harness, running, _ := aContainerGuardedHarness(t)
	harness.GuardVersion = func(context.Context) string { return "" }

	err := harness.Launch(anEntry(t), true, "launch-1")

	var disabled *guard.DisabledError
	if !errors.As(err, &disabled) || disabled.Error() != "guard disabled: Claude Code version has no proof" || len(running.started) != 0 {
		t.Fatalf("Launch = %v, started %d, want no proof and nothing started", err, len(running.started))
	}
}

func TestInAContainerASessionWithoutARuleSetStartsWithoutAProof(t *testing.T) {
	harness, running, _ := aContainerGuardedHarness(t)
	harness.GuardVersion = func(context.Context) string { return "" }
	withKeptRules(t, harness, noRuleSet)

	if err := harness.Launch(anEntry(t), true, "launch-1"); err != nil || len(running.started) != 1 {
		t.Fatalf("Launch = %v, started %d, want it started", err, len(running.started))
	}
}

// curl says its own error before the body it was answered with, the guard's refusal.
func TestInAContainerASessionStartsWhenItsHookRefusesAfterCurlsOwnLine(t *testing.T) {
	harness, running, _ := aContainerGuardedHarness(t)
	harness.Runtime.(aContainerRuntime).hooks.answer = func(context.Context, string, []byte) (string, int) {
		return "curl: (22) The requested URL returned error: 403\nRefused by the guard: protected: /home/ubuntu/.claude/settings.json.\n", 2
	}

	if err := harness.Launch(anEntry(t), true, "launch-1"); err != nil || len(running.started) != 1 {
		t.Fatalf("Launch = %v, started %d, want it started on the refusal", err, len(running.started))
	}
}

func TestInContainersAGuardProofsShipFolderIsNoStrayOfAPassWhileItRuns(t *testing.T) {
	ships := t.TempDir()
	var listed []string
	var listErr error
	var entry reconciler.Entry
	run := func(ctx context.Context, at paths.Paths, given reconciler.Entry, port int, env map[string]string, command []string) (int, error) {
		entry = given
		listed, listErr = (workspace.Places{Root: ships}).FoldersUnderRoot()
		return 0, nil
	}

	_ = GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: "image", InContainer: run, Ships: ships}.Run(context.Background(), "claude")

	if listErr != nil || entry.ShipFolder == "" {
		t.Fatalf("listed %q, %v for %+v, want the folders under the place of ships while the proof ran", listed, listErr, entry)
	}
	for _, folder := range listed {
		if folder == entry.ShipFolder || strings.HasPrefix(folder, entry.ShipFolder+"/") {
			t.Fatalf("a pass lists %s while the proof runs in %s, want no stray of the running proof", folder, entry.ShipFolder)
		}
	}
}

func TestInContainersTwoGuardProofsAtOnceEachRunInAScratchShipOfItsOwn(t *testing.T) {
	ships := t.TempDir()
	var mu sync.Mutex
	entries := []reconciler.Entry{}
	both := make(chan struct{})
	run := func(ctx context.Context, at paths.Paths, entry reconciler.Entry, port int, env map[string]string, command []string) (int, error) {
		mu.Lock()
		entries = append(entries, entry)
		if len(entries) == 2 {
			close(both)
		}
		mu.Unlock()
		select {
		case <-both:
		case <-time.After(5 * time.Second):
		}
		if _, err := os.Stat(entry.Folder); err != nil {
			return 0, err
		}
		return 0, nil
	}
	proof := GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: "image", InContainer: run, Ships: ships}
	causes := make(chan string, 2)

	for range 2 {
		go func() { causes <- proofCause(proof.Run(context.Background(), "claude")) }()
	}

	for range 2 {
		// The fake runs no Claude Code, so each proof fails on the calls it did not make, never on its folder taken by the other.
		if cause := <-causes; cause != "claude code did not make the proof's calls" {
			t.Fatalf("a proof failed with %q, want each to reach its own session's calls", cause)
		}
	}
	if len(entries) != 2 || entries[0].ShipID == entries[1].ShipID || entries[0].ShipFolder == entries[1].ShipFolder {
		t.Fatalf("the proofs ran for %+v, want two scratch ships, each in its own ship's folder", entries)
	}
}
