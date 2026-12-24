package sessions

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/hold"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpconfiguration"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/proxytoken"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/testsocket"
)

const scout = "shp_01m6jyczpnpp5c0vxh54c966cy"

// TestMain lets this test binary be the trierarch program a hold is started as: `<binary> hold ...`.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "hold" {
		os.Exit(hold.Main(os.Args[2:], "1.2.3", os.Environ()))
	}
	os.Exit(m.Run())
}

// aHarness writes its pid and environment into its folder, then answers each line with a result.
const aHarness = `echo $$ > harness.pid; env > harness.env; while read -r line; do echo "{\"type\":\"result\",\"got\":$line}"; done`

func aRuntime(t *testing.T) Runtime {
	t.Helper()
	sessions := testsocket.Dir(t)
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Sessions: sessions, Program: []string{program}, Version: "1.2.3", BootedAt: func() time.Time { return time.Now().Add(-time.Hour) }}
	t.Cleanup(func() {
		_ = runtime.Stop(scout)
		_ = os.RemoveAll(sessions)
	})
	return runtime
}

func started(t *testing.T, runtime Runtime, script string) string {
	t.Helper()
	folder := t.TempDir()
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "claude-code", Command: []string{"sh", "-c", script}, Env: map[string]string{"AEOLUS_LAUNCH": "launch-1"}}); err != nil {
		t.Fatalf("start: %v", err)
	}
	return folder
}

func eventually(t *testing.T, what string, isIt func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !isIt() {
		if time.Now().After(deadline) {
			t.Fatalf("%s did not happen within 5 s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func read(path string) string {
	text, _ := os.ReadFile(path)
	return strings.TrimSpace(string(text))
}

// processOf is a field of the running process as ps says it, on Linux and macOS alike, which has no /proc.
func processOf(t *testing.T, pid string, field string) string {
	t.Helper()
	said, err := exec.Command("ps", "-o", field+"=", "-p", pid).Output()
	if err != nil {
		t.Fatalf("ps -o %s= -p %s: %v", field, pid, err)
	}
	return strings.TrimSpace(string(said))
}

func listed(t *testing.T, runtime Runtime) []Observed {
	t.Helper()
	sessions, err := runtime.List()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	return sessions
}

func TestAStartedSessionIsListedRunning(t *testing.T) {
	runtime := aRuntime(t)
	started(t, runtime, aHarness)

	sessions := listed(t, runtime)

	if len(sessions) != 1 || sessions[0].ShipID != scout || sessions[0].Status != "running" {
		t.Fatalf("listed: %+v", sessions)
	}
}

func TestTheSessionRunsUnderAHoldThatIsNoChildOfTheTrierarch(t *testing.T) {
	runtime := aRuntime(t)
	folder := started(t, runtime, aHarness)
	eventually(t, "the harness's pid", func() bool { return read(filepath.Join(folder, "harness.pid")) != "" })

	holdPID := read(hold.FilesOf(runtime.Sessions, scout).PID)

	if parent := processOf(t, read(filepath.Join(folder, "harness.pid")), "ppid"); parent != holdPID {
		t.Fatalf("the harness's parent is %q, not the hold %s", parent, holdPID)
	}
	if parent := processOf(t, holdPID, "ppid"); parent == strconv.Itoa(os.Getpid()) {
		t.Fatalf("the hold %s is the trierarch's child", holdPID)
	}
}

func TestTheHarnessGetsOnlyTheHoldsFewVariablesAndThoseGiven(t *testing.T) {
	t.Setenv("AEOLUS_TRIERARCH_CONFIG", "/secret/config.json")
	runtime := aRuntime(t)
	folder := started(t, runtime, aHarness)
	eventually(t, "the harness's environment", func() bool { return read(filepath.Join(folder, "harness.env")) != "" })

	env := read(filepath.Join(folder, "harness.env"))

	if !strings.Contains(env, "AEOLUS_LAUNCH=launch-1") || strings.Contains(env, "AEOLUS_TRIERARCH_CONFIG") || !strings.Contains(env, "PATH=") {
		t.Fatalf("environment:\n%s", env)
	}
}

func TestALineSentReachesTheHarness(t *testing.T) {
	runtime := aRuntime(t)
	started(t, runtime, aHarness)

	if err := runtime.Send(scout, `{"type":"user"}`); err != nil {
		t.Fatalf("send: %v", err)
	}

	eventually(t, "the result in the events", func() bool {
		return strings.Contains(read(hold.FilesOf(runtime.Sessions, scout).Events), `"got":{"type":"user"}`)
	})
}

// endedHarness lets Send return before the harness exits, then waits for the hold to end.
func endedHarness(t *testing.T, runtime Runtime) {
	t.Helper()
	gate := filepath.Join(t.TempDir(), "gate")
	if err := syscall.Mkfifo(gate, 0o600); err != nil {
		t.Fatal(err)
	}
	started(t, runtime, `read -r line; read -r line < `+gate+`; exit 1`)
	if err := runtime.Send(scout, "{}"); err != nil {
		t.Fatalf("send: %v", err)
	}
	if err := os.WriteFile(gate, []byte("exit\n"), 0o600); err != nil {
		t.Fatalf("release harness: %v", err)
	}
	eventually(t, "the session listed exited", func() bool {
		sessions := listed(t, runtime)
		return len(sessions) == 1 && sessions[0].Status == "exited"
	})
}

func TestASessionWhoseHarnessEndedIsListedExited(t *testing.T) {
	runtime := aRuntime(t)
	endedHarness(t, runtime)

	eventually(t, "the session listed exited", func() bool {
		sessions := listed(t, runtime)
		return len(sessions) == 1 && sessions[0].Status == "exited"
	})
}

func TestAHoldFromBeforeTheMachineStartedIsNotListed(t *testing.T) {
	runtime := aRuntime(t)
	endedHarness(t, runtime)
	runtime.BootedAt = func() time.Time { return time.Now().Add(time.Hour) }

	eventually(t, "the session gone from the list", func() bool { return len(listed(t, runtime)) == 0 })
}

func TestAStoppedSessionEndsWithItsHoldAndItsFilesGo(t *testing.T) {
	runtime := aRuntime(t)
	folder := started(t, runtime, aHarness)
	eventually(t, "the harness's pid", func() bool { return read(filepath.Join(folder, "harness.pid")) != "" })
	harness := read(filepath.Join(folder, "harness.pid"))

	if err := runtime.Stop(scout); err != nil {
		t.Fatalf("stop: %v", err)
	}

	if _, err := os.Stat(hold.FilesOf(runtime.Sessions, scout).Folder); err == nil {
		t.Fatalf("the session's files stayed")
	}
	if len(listed(t, runtime)) != 0 {
		t.Fatalf("still listed")
	}
	eventually(t, "the harness ended", func() bool {
		pid := 0
		for _, digit := range harness {
			pid = pid*10 + int(digit-'0')
		}
		return syscall.Kill(pid, 0) != nil
	})
}

func TestStoppingASessionThatRunsNotIsNoError(t *testing.T) {
	runtime := aRuntime(t)

	if err := runtime.Stop(scout); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

func TestUnderASystemdUnitAHoldStartsInAScopeOfItsOwnExpandingNothingFrom254(t *testing.T) {
	cases := []struct {
		platform, invocation string
		version              int
		want                 string
	}{
		{"linux", "abc", 254, "systemd-run --user --scope --quiet --collect --expand-environment=no --"},
		{"linux", "abc", 253, "systemd-run --user --scope --quiet --collect --"},
		{"linux", "", 259, ""},
		{"darwin", "abc", 259, ""},
	}
	for _, each := range cases {
		if got := strings.Join(Launch(each.platform, each.invocation, each.version), " "); got != each.want {
			t.Errorf("%+v: %q", each, got)
		}
	}
}

// aClaudeCodeHarness answers a turn per line but one saying slowly, which runs until the interrupt control request ends it.
const aClaudeCodeHarness = `while read -r line; do case "$line" in *control_request*) echo '{"type":"control_response","response":{"subtype":"success","request_id":"aeolus-interrupt-1"}}'; echo '{"type":"result","subtype":"error_during_execution"}' ;; *slowly*) : ;; *) echo '{"type":"result","subtype":"success"}' ;; esac; done`

func TestAnInterruptStopsTheSessionsBusyTurn(t *testing.T) {
	runtime := aRuntime(t)
	started(t, runtime, aClaudeCodeHarness)
	if err := runtime.Send(scout, `{"type":"user","text":"slowly"}`); err != nil {
		t.Fatal(err)
	}

	if err := runtime.Interrupt(scout); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	events, _ := os.ReadFile(hold.FilesOf(runtime.Sessions, scout).Events)
	if !strings.Contains(string(events), "error_during_execution") {
		t.Fatalf("events = %s, want the turn ended by the interrupt", events)
	}
}

func TestASessionAnotherVersionHoldsIsListedAsOfAnotherVersion(t *testing.T) {
	runtime := aRuntime(t)
	started(t, runtime, aHarness)
	runtime.Version = "9.9.9"

	listed, err := runtime.List()

	if err != nil || len(listed) != 1 || !listed[0].IsOtherVersion || listed[0].Status != "running" {
		t.Fatalf("List = %+v %v, want the session running, of another version", listed, err)
	}
}

func TestASessionOfThisVersionIsNotOfAnotherVersion(t *testing.T) {
	runtime := aRuntime(t)
	started(t, runtime, aHarness)

	listed, err := runtime.List()

	if err != nil || len(listed) != 1 || listed[0].IsOtherVersion {
		t.Fatalf("List = %+v %v, want the session of this version", listed, err)
	}
}

func TestTheRootOfASessionIsItsHold(t *testing.T) {
	runtime := aRuntime(t)
	folder := started(t, runtime, aHarness)
	eventually(t, "the harness's pid", func() bool { _, err := os.Stat(filepath.Join(folder, "harness.pid")); return err == nil })
	pid, _ := os.ReadFile(hold.FilesOf(runtime.Sessions, scout).PID)

	if got := runtime.Root(scout); strconv.Itoa(got) != strings.TrimSpace(string(pid)) {
		t.Fatalf("Root = %d, want the hold's pid %s", got, pid)
	}
	if got := runtime.Root("shp_01m6jyczpnpp5c0vxh54c966cz"); got != 0 {
		t.Fatalf("Root of a ship with no session = %d, want 0", got)
	}
}

func TestASessionsProxyTokenIsKeptInItsFolderAndHandedToItsHarnessInItsVariableNeverOnACommandLine(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	token := &ProxyToken{Harness: "claude-code", Variable: "ANTHROPIC_AUTH_TOKEN", Token: "scouts-proxy-token"}
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "claude-code", Command: []string{"sh", "-c", aHarness}, Env: map[string]string{"ANTHROPIC_BASE_URL": "http://127.0.0.1:1/anthropic"}, ProxyToken: token}); err != nil {
		t.Fatalf("start: %v", err)
	}
	eventually(t, "the harness's environment", func() bool { return read(filepath.Join(folder, "harness.env")) != "" })

	env := read(filepath.Join(folder, "harness.env"))
	if !strings.Contains(env, "ANTHROPIC_AUTH_TOKEN=scouts-proxy-token") || !strings.Contains(env, "ANTHROPIC_BASE_URL=http://127.0.0.1:1/anthropic") {
		t.Fatalf("environment:\n%s", env)
	}
	kept, ok := proxytoken.Read(hold.FilesOf(runtime.Sessions, scout).Folder)
	if !ok || kept != (proxytoken.Token{Harness: "claude-code", Token: "scouts-proxy-token"}) {
		t.Fatalf("the session's folder keeps %+v, %v, want its token", kept, ok)
	}
	for _, pid := range []string{read(hold.FilesOf(runtime.Sessions, scout).PID), read(filepath.Join(folder, "harness.pid"))} {
		if line := processOf(t, pid, "command"); strings.Contains(line, "scouts-proxy-token") {
			t.Fatalf("the command line of %s holds the token: %q", pid, line)
		}
	}
}

func TestASessionsMCPAccessAndConfigurationAreKeptInItsFolderForItsUserOnlyNeverOnACommandLine(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	files := hold.FilesOf(runtime.Sessions, scout)
	mcp := &Mcp{Access: mcpproxy.Access{Token: "scouts-mcp-token", Servers: []string{"company-graph"}}, Config: []byte(`{"mcpServers":{}}`)}
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "claude-code", Command: []string{"sh", "-c", aHarness, "sh", "--mcp-config", files.McpConfig}, Mcp: mcp}); err != nil {
		t.Fatalf("start: %v", err)
	}
	eventually(t, "the harness's pid", func() bool { _, err := os.Stat(filepath.Join(folder, "harness.pid")); return err == nil })

	for _, path := range []string{files.McpConfig, filepath.Join(files.Folder, "mcp-access")} {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v, %v, want a file of mode 600", path, info, err)
		}
	}
	if got := read(files.McpConfig); got != `{"mcpServers":{}}` {
		t.Fatalf("the MCP configuration = %q, want the one given", got)
	}
	if !strings.Contains(read(filepath.Join(files.Folder, "mcp-access")), "scouts-mcp-token") {
		t.Fatal("the session's folder keeps no MCP access with its token")
	}
	for _, pid := range []string{read(files.PID), read(filepath.Join(folder, "harness.pid"))} {
		if line := processOf(t, pid, "command"); strings.Contains(line, "scouts-mcp-token") {
			t.Fatalf("the command line of %s holds the token: %q", pid, line)
		}
	}
}

func TestASessionsMCPAccessIsBoundToTheFleetAndPluginShipOfTheConfigurationItStartsUnder(t *testing.T) {
	runtime := aRuntime(t)
	runtime.McpIdentity = func() (mcpconfiguration.Identity, bool) {
		return mcpconfiguration.Identity{FleetID: "flt_01m3tb1zgr5h2ffee12xnch8sv", PluginShipID: "shp_01m3tb1zhjs6kthtcs2zvksacv"}, true
	}
	folder := t.TempDir()
	files := hold.FilesOf(runtime.Sessions, scout)
	mcp := &Mcp{Access: mcpproxy.Access{Token: "scouts-mcp-token", Servers: []string{"company-graph"}}}
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "codex", Command: []string{"sh", "-c", aHarness}, Mcp: mcp}); err != nil {
		t.Fatalf("start: %v", err)
	}
	eventually(t, "the harness's pid", func() bool { _, err := os.Stat(filepath.Join(folder, "harness.pid")); return err == nil })

	var access map[string]any
	if err := json.Unmarshal([]byte(read(filepath.Join(files.Folder, "mcp-access"))), &access); err != nil || access["fleetId"] != "flt_01m3tb1zgr5h2ffee12xnch8sv" || access["pluginShipId"] != "shp_01m3tb1zhjs6kthtcs2zvksacv" {
		t.Fatalf("the MCP access = %v, %v, want it bound to the fleet and plugin ship", access, err)
	}
}

func TestASessionsMCPAccessWithNoConfigurationKeepsNoConfigurationFile(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	files := hold.FilesOf(runtime.Sessions, scout)
	mcp := &Mcp{Access: mcpproxy.Access{Token: "scouts-mcp-token", Servers: []string{"company-graph"}}}
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "codex", Command: []string{"sh", "-c", aHarness}, Mcp: mcp}); err != nil {
		t.Fatalf("start: %v", err)
	}
	eventually(t, "the harness's pid", func() bool { _, err := os.Stat(filepath.Join(folder, "harness.pid")); return err == nil })

	if !strings.Contains(read(filepath.Join(files.Folder, "mcp-access")), "scouts-mcp-token") {
		t.Fatal("the session's folder keeps no MCP access with its token")
	}
	if _, err := os.Stat(files.McpConfig); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s: %v, want no MCP configuration file", files.McpConfig, err)
	}
}

func TestASessionsMCPConfigurationIsMode600EvenWhereAWiderFileWasBefore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp-config.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeMcpConfig(path, []byte(`{"mcpServers":{}}`)); err != nil {
		t.Fatalf("write: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v, %v, want a file of mode 600", path, info, err)
	}
	if got := read(path); got != `{"mcpServers":{}}` {
		t.Fatalf("the MCP configuration = %q, want the one given", got)
	}
}

func TestALineSentToACodexSessionWaitsForItsLastTurnToEndAsLongAsForAnInterruptedTurn(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	turn := `cat > /dev/null; echo '{"type":"thread.started","thread_id":"thread-1"}'; case "$*" in *first*) sleep 3 ;; esac; echo "$*" >> turns`
	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "codex", Command: []string{"sh", "-c", turn, "sh", "exec", "--json", "--", "first"}}); err != nil {
		t.Fatalf("start: %v", err)
	}

	if err := runtime.Send(scout, "hello"); err != nil {
		t.Fatalf("Send = %v, want the line's turn started once the first turn ended", err)
	}
	eventually(t, "the line's turn", func() bool { return strings.Contains(read(filepath.Join(folder, "turns")), "-- hello") })
}

func TestAPidFileNamingAnUnrelatedLiveProcessSignalsNothingAndIsNoRoot(t *testing.T) {
	runtime := aRuntime(t)
	unrelated := exec.Command("sleep", "60")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() { _ = unrelated.Wait(); close(ended) }()
	t.Cleanup(func() { _ = unrelated.Process.Kill(); <-ended })
	files := hold.FilesOf(runtime.Sessions, scout)
	if err := os.MkdirAll(files.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.PID, []byte(strconv.Itoa(unrelated.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := runtime.Root(scout); got != 0 {
		t.Fatalf("Root = %d, want 0 for a pid that is not the ship's hold", got)
	}
	if err := runtime.Stop(scout); err != nil {
		t.Fatalf("Stop = %v", err)
	}

	select {
	case <-ended:
		t.Fatalf("the unrelated process (pid %d) was signalled", unrelated.Process.Pid)
	case <-time.After(200 * time.Millisecond):
	}
	if _, err := os.Stat(files.Folder); err == nil {
		t.Fatal("the session's folder stays, want it removed")
	}
}

func TestHeldAsReplacesWhatTheHoldRunsOnceTheShipsLastSessionStoppedAndItsFolderIsNew(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	var given Start
	runtime.HeldAs = func(session Start, files hold.Files) (Start, error) {
		given = session
		if err := os.WriteFile(filepath.Join(files.Folder, "held-as"), []byte("kept"), 0o600); err != nil {
			return Start{}, err
		}
		session.Command = []string{"sh", "-c", "cat " + filepath.Join(files.Folder, "held-as") + " > held.txt; env > harness.env; " + aHarness}
		session.Env = map[string]string{}
		return session, nil
	}

	if err := runtime.Start(Start{ShipID: scout, Folder: folder, Harness: "claude-code", Command: []string{"claude"}, Env: map[string]string{"AEOLUS_LAUNCH": "launch-1"}}); err != nil {
		t.Fatal(err)
	}

	eventually(t, "the held command's output", func() bool {
		return read(filepath.Join(folder, "held.txt")) != "" && read(filepath.Join(folder, "harness.env")) != ""
	})
	if got := read(filepath.Join(folder, "held.txt")); got != "kept" || given.Command[0] != "claude" {
		t.Fatalf("held %q, given %q", got, given.Command)
	}
	if env := read(filepath.Join(folder, "harness.env")); strings.Contains(env, "AEOLUS_LAUNCH") {
		t.Fatalf("the hold was given the session's own environment:\n%s", env)
	}
}

func TestASessionGetsNoAipVariablesNorTheTrierarchsAipOnItsPath(t *testing.T) {
	runtime := aRuntime(t)
	folder := started(t, runtime, aHarness)
	eventually(t, "the harness's environment", func() bool { return read(filepath.Join(folder, "harness.env")) != "" })

	if env := read(filepath.Join(folder, "harness.env")); strings.Contains(env, "AIP_") || strings.Contains(env, "aip-command") {
		t.Fatalf("environment:\n%s\nwant no AIP variable and no aip folder on its PATH", env)
	}
}

func TestAnExitedSessionCarriesItsProcessReasonIntoTheNextPass(t *testing.T) {
	runtime := aRuntime(t)
	endedHarness(t, runtime)
	got := listed(t, runtime)
	if len(got) != 1 || got[0].ExitReason != "session process exited with code 1" {
		t.Fatalf("sessions = %+v, want the process exit reason", got)
	}
}

func TestAnExitedHoldWithoutARecordSaysItsCauseIsUnknown(t *testing.T) {
	runtime := aRuntime(t)
	endedHarness(t, runtime)
	if err := os.Remove(hold.FilesOf(runtime.Sessions, scout).ExitReason); err != nil {
		t.Fatal(err)
	}
	got := listed(t, runtime)
	if len(got) != 1 || got[0].ExitReason != "session hold ended without an exit record" {
		t.Fatalf("sessions = %+v, want an explicit unknown cause", got)
	}
}

// writesInTemp writes a file through TMPDIR, as a session's tools do, then reports the variable.
const writesInTemp = `echo $$ > harness.pid; echo "$TMPDIR" > harness.tmpdir; echo kept > "$TMPDIR/note"; while read -r line; do echo "{\"type\":\"result\",\"got\":$line}"; done`

func TestASessionWritesInItsShipsScratchFolderThroughTmpdir(t *testing.T) {
	runtime := aRuntime(t)
	folder := t.TempDir()
	shipFolder := t.TempDir()

	if err := runtime.Start(Start{ShipID: scout, Folder: folder, ShipFolder: shipFolder, Harness: "claude-code", Command: []string{"sh", "-c", writesInTemp}, Env: map[string]string{"TMPDIR": "/tmp"}}); err != nil {
		t.Fatal(err)
	}

	scratch := filepath.Join(shipFolder, ".scratch")
	eventually(t, "the harness's note in the scratch folder", func() bool { return read(filepath.Join(scratch, "note")) != "" })
	if got := read(filepath.Join(folder, "harness.tmpdir")); got != scratch {
		t.Fatalf("TMPDIR is %q, want %q", got, scratch)
	}
}

// startedInTemp starts the ship's session writing through TMPDIR, its ship's folder shipFolder, and answers the TMPDIR it saw.
func startedInTemp(t *testing.T, runtime Runtime, shipID string, shipFolder string) string {
	t.Helper()
	folder := t.TempDir()
	t.Cleanup(func() { _ = runtime.Stop(shipID) })
	if err := runtime.Start(Start{ShipID: shipID, Folder: folder, ShipFolder: shipFolder, Harness: "claude-code", Command: []string{"sh", "-c", writesInTemp}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the harness's TMPDIR", func() bool { return read(filepath.Join(folder, "harness.tmpdir")) != "" })
	return read(filepath.Join(folder, "harness.tmpdir"))
}

func TestASessionsTmpdirIsAShortLinkToItsShipsScratchFolder(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	shipFolder := t.TempDir()

	tmpdir := startedInTemp(t, runtime, scout, shipFolder)

	// Six characters after the links' folder: a socket under TMPDIR fits macOS's 104 bytes (#731).
	if filepath.Dir(tmpdir) != runtime.ScratchLinks || len(filepath.Base(tmpdir)) != 6 {
		t.Fatalf("TMPDIR is %q, want a six-character name in %q", tmpdir, runtime.ScratchLinks)
	}
	eventually(t, "the harness's note in the scratch folder", func() bool { return read(filepath.Join(shipFolder, ".scratch", "note")) == "kept" })
}

func TestTwoShipsSessionsHaveTmpdirsOfTheirOwn(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	other := "shp_01other0000000000000000000"

	first := startedInTemp(t, runtime, scout, t.TempDir())
	second := startedInTemp(t, runtime, other, t.TempDir())

	if first == second {
		t.Fatalf("both ships' TMPDIR is %q, want one each", first)
	}
}

func TestAStartRemovesALeftLinkWhoseScratchFolderIsGone(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	left := filepath.Join(runtime.ScratchLinks, "gone00")
	if err := os.Symlink(filepath.Join(t.TempDir(), "released", ".scratch"), left); err != nil {
		t.Fatal(err)
	}

	startedInTemp(t, runtime, scout, t.TempDir())

	if _, err := os.Lstat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the released ship's link %s: %v, want it removed", left, err)
	}
}

// names answers the given link names in turn, as a runtime's LinkName.
func names(given ...string) func() string {
	next := 0
	return func() string {
		name := given[next%len(given)]
		next++
		return name
	}
}

func TestEachSessionOfAShipHasALinkOfItsOwn(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	runtime.LinkName = names("first1", "secnd2")
	shipFolder := t.TempDir()

	first := startedInTemp(t, runtime, scout, shipFolder)
	second := startedInTemp(t, runtime, scout, shipFolder)

	if first != filepath.Join(runtime.ScratchLinks, "first1") || second != filepath.Join(runtime.ScratchLinks, "secnd2") {
		t.Fatalf("the two sessions' TMPDIR are %q and %q, want first1 then secnd2", first, second)
	}
}

func TestAStartLeavesALinkOfTheSameNameToAnotherShipsScratchFolderAlone(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	runtime.LinkName = names("taken1", "free02")
	others := filepath.Join(t.TempDir(), ".scratch")
	if err := os.MkdirAll(others, 0o700); err != nil {
		t.Fatal(err)
	}
	taken := filepath.Join(runtime.ScratchLinks, "taken1")
	if err := os.Symlink(others, taken); err != nil {
		t.Fatal(err)
	}

	tmpdir := startedInTemp(t, runtime, scout, t.TempDir())

	if target, err := os.Readlink(taken); err != nil || target != others {
		t.Fatalf("the other ship's link points at %q (%v), want %q", target, err, others)
	}
	if tmpdir != filepath.Join(runtime.ScratchLinks, "free02") {
		t.Fatalf("TMPDIR is %q, want the next free name free02", tmpdir)
	}
}

func TestAStopRemovesItsSessionsLink(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	link := startedInTemp(t, runtime, scout, t.TempDir())

	if err := runtime.Stop(scout); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(link); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the stopped session's link %s: %v, want it removed", link, err)
	}
}

func TestAStopLeavesItsLinksNameAloneOnceItPointsAtAnotherShipsScratchFolder(t *testing.T) {
	runtime := aRuntime(t)
	runtime.ScratchLinks = t.TempDir()
	link := startedInTemp(t, runtime, scout, t.TempDir())
	others := filepath.Join(t.TempDir(), ".scratch")
	if err := os.MkdirAll(others, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(others, link); err != nil {
		t.Fatal(err)
	}

	if err := runtime.Stop(scout); err != nil {
		t.Fatal(err)
	}

	if target, err := os.Readlink(link); err != nil || target != others {
		t.Fatalf("the other ship's link points at %q (%v), want %q", target, err, others)
	}
}
