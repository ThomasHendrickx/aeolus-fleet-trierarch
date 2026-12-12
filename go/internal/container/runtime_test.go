package container

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/hold"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
)

const scout = "shp_01m6ny0nbtx4jc6hf1pqr2fx2f"

// aBinary is the runtime's binary as the container runtime calls it: what it was asked, and what it answers each command.
type aBinary struct {
	calls   []string
	answers map[string]string
	fails   map[string]bool
}

func (b *aBinary) run(args ...string) (string, error) {
	b.calls = append(b.calls, strings.Join(args, " "))
	if b.fails[args[0]] {
		return "", errors.New(args[0] + " failed")
	}
	return b.answers[args[0]], nil
}

func aContainerRuntime(t *testing.T) (Runtime, *aBinary) {
	t.Helper()
	home := t.TempDir()
	token := filepath.Join(home, "model-token")
	if err := os.WriteFile(token, []byte("sk-ant-oat01-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := &aBinary{answers: map[string]string{}, fails: map[string]bool{}}
	return Runtime{
		Holds:      sessions.Runtime{Sessions: filepath.Join(home, "sessions"), Version: "1.2.3", BootedAt: func() time.Time { return time.Now().Add(-time.Hour) }},
		Binary:     "podman",
		Image:      "ghcr.io/thomashendrickx/aeolus-session:1.2.3",
		ModelToken: token,
		ProxyURL:   func() (string, bool) { return "http://127.0.0.1:41000", true },
		Homes:      filepath.Join(home, "homes"),
		Sockets:    filepath.Join(home, "sockets"),
		Memory:     "4g",
		Cpus:       2,
		Run:        binary.run,
	}, binary
}

func aSession(folder string) sessions.Start {
	return sessions.Start{ShipID: scout, Folder: folder, Harness: "claude-code", Command: []string{"claude", "-p"}, Env: map[string]string{"AEOLUS_LAUNCH": "launch-1"}}
}

func filesOf(t *testing.T, r Runtime) hold.Files {
	t.Helper()
	files := hold.FilesOf(r.Holds.Sessions, scout)
	if err := os.MkdirAll(files.Folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return files
}

func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestTheHoldRunsTheSessionInAContainerOfItsOwnSeeingOnlyItsFolderHomeAndSocket(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	session := aSession("/worktrees/aeolus-fleet/scout")

	held, err := r.heldAs(session, files)

	home, sockets := filepath.Join(r.Homes, scout), filepath.Join(r.Sockets, scout)
	want := []string{
		"podman", "run", "--rm", "-i", "--read-only", "--name", "trierarch-" + scout, "--label", "aeolus.trierarch=aeolus-trierarch",
		"--memory-swap", "4g", "--memory", "4g", "--cpus", "2", "--pids-limit", "4096", "--userns=keep-id:uid=1000,gid=1000",
		"--device", "/dev/fuse", "--device", "/dev/net/tun", "--cap-add", "SYS_ADMIN", "--security-opt", "unmask=ALL",
		"--volume", "/worktrees/aeolus-fleet/scout:/worktrees/aeolus-fleet/scout", "--volume", home + ":/home/ubuntu", "--volume", sockets + ":" + sockets,
		"--env", "HOME=/home/ubuntu", "--workdir", "/worktrees/aeolus-fleet/scout", "--env-file", filepath.Join(files.Folder, "session.env"),
		"ghcr.io/thomashendrickx/aeolus-session:1.2.3", "claude", "-p",
	}
	if err != nil || !reflect.DeepEqual(held.Command, want) || len(held.Env) != 0 {
		t.Fatalf("held as %q with %v, %v; want %q", held.Command, held.Env, err, want)
	}
}

func TestTheSessionsEnvironmentAndTheModelTokenGoInAnEnvFileOnlyItsOwnerReads(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)

	held, err := r.heldAs(aSession(t.TempDir()), files)

	envFile := filepath.Join(files.Folder, "session.env")
	if got := withoutSocketToken(readFile(t, envFile)); err != nil || got != "AEOLUS_LAUNCH=launch-1\nCLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-token\n" || modeOf(t, envFile) != 0o600 {
		t.Fatalf("env file %q (%v), %v", got, modeOf(t, envFile), err)
	}
	if strings.Contains(strings.Join(held.Command, " "), "sk-ant-oat01-token") {
		t.Fatalf("the model token is on the command line: %q", held.Command)
	}
}

func TestTheShipsHomeAndSocketFolderAreMadeForTheirOwnerAlone(t *testing.T) {
	r, _ := aContainerRuntime(t)

	if _, err := r.heldAs(aSession(t.TempDir()), filesOf(t, r)); err != nil {
		t.Fatal(err)
	}

	for _, folder := range []string{filepath.Join(r.Homes, scout), filepath.Join(r.Sockets, scout)} {
		if mode := modeOf(t, folder); mode != 0o700 {
			t.Errorf("%s has mode %v, want 0700", folder, mode)
		}
	}
}

func TestASessionOnAnAPIKeyGetsNoModelTokenAndOnlyItsProxyPort(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	session := aSession(t.TempDir())
	session.ProxyToken = &sessions.ProxyToken{Harness: "claude-code", Variable: "ANTHROPIC_AUTH_TOKEN", Token: "proxy-token"}

	held, err := r.heldAs(session, files)

	if err != nil || strings.Contains(readFile(t, filepath.Join(files.Folder, "session.env")), "CLAUDE_CODE_OAUTH_TOKEN") {
		t.Fatalf("env file %q, %v", readFile(t, filepath.Join(files.Folder, "session.env")), err)
	}
	at := slices.Index(held.Command, "HOME=/home/ubuntu")
	if got := held.Command[at+1 : at+5]; !slices.Equal(got, []string{"--env", "ANTHROPIC_AUTH_TOKEN", "--network", "pasta:--no-map-gw,-t,none,-u,none,-T,41000,-U,none"}) || strings.Contains(strings.Join(held.Command, " "), "proxy-token") {
		t.Fatalf("held as %q", held.Command)
	}
}

func TestASessionOfMCPServersReachesOnlyItsProxyPortAndKeepsTheModelToken(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	session := aSession(t.TempDir())
	session.Mcp = &sessions.Mcp{Access: mcpproxy.Access{Token: "mcp-token", Servers: []string{"company-graph"}}, Config: []byte(`{}`)}

	held, err := r.heldAs(session, files)

	if err != nil || !strings.Contains(readFile(t, filepath.Join(files.Folder, "session.env")), "CLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-token") {
		t.Fatalf("env file %q, %v", readFile(t, filepath.Join(files.Folder, "session.env")), err)
	}
	at := slices.Index(held.Command, "--network")
	if at < 0 || held.Command[at+1] != "pasta:--no-map-gw,-t,none,-u,none,-T,41000,-U,none" || strings.Contains(strings.Join(held.Command, " "), "mcp-token") {
		t.Fatalf("held as %q, want only the proxy port forwarded and no token on the command line", held.Command)
	}
}

func TestASessionOfMCPServersSeesItsConfigurationOnlyReadOnlyAtItsOwnPath(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	session := aSession(t.TempDir())
	session.Mcp = &sessions.Mcp{Access: mcpproxy.Access{Token: "mcp-token", Servers: []string{"company-graph"}}, Config: []byte(`{}`)}

	held, err := r.heldAs(session, files)

	mount := files.McpConfig + ":" + files.McpConfig + ":ro"
	if at := slices.Index(held.Command, mount); err != nil || at < 1 || held.Command[at-1] != "--volume" || slices.Contains(held.Command, files.Folder+":"+files.Folder) {
		t.Fatalf("held as %q, %v; want --volume %s and nothing else of the session's folder", held.Command, err, mount)
	}
}

func TestASessionOfNoMCPServersSeesNoConfiguration(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)

	held, err := r.heldAs(aSession(t.TempDir()), files)

	if err != nil || strings.Contains(strings.Join(held.Command, " "), files.McpConfig) {
		t.Fatalf("held as %q, %v; want no MCP configuration mounted", held.Command, err)
	}
}

func TestAnEnvironmentValueOverMoreThanOneLineIsRefused(t *testing.T) {
	r, _ := aContainerRuntime(t)
	session := aSession(t.TempDir())
	session.Env["FIRST_PROMPT"] = "one\ntwo"

	if _, err := r.heldAs(session, filesOf(t, r)); err == nil {
		t.Fatal("an env file was written with a value over two lines")
	}
}

func TestAProxyURLIsReachedOnTheContainersLoopback(t *testing.T) {
	if got := ProxyURL("http://127.0.0.1:41234"); got != "http://127.0.0.1:41234" {
		t.Fatalf("ProxyURL = %q", got)
	}
}

func TestAContainerNoHoldHoldsIsListedAsOfAnotherVersion(t *testing.T) {
	r, binary := aContainerRuntime(t)
	other := "shp_01m6ny0nbtx4jc6hf1pqr2fx2g"
	binary.answers["ps"] = "trierarch-" + scout + " running\ntrierarch-" + other + " exited\nsomething-else running\n"

	listed, err := r.List()

	want := []sessions.Observed{{ShipID: scout, Status: "running", IsOtherVersion: true}, {ShipID: other, Status: "exited", IsOtherVersion: true}}
	if err != nil || !reflect.DeepEqual(listed, want) {
		t.Fatalf("List = %+v, %v; want %+v", listed, err, want)
	}
	if !slices.Equal(binary.calls, []string{"ps --all --filter label=aeolus.trierarch=aeolus-trierarch --format {{.Names}} {{.State}}"}) {
		t.Fatalf("asked %q", binary.calls)
	}
}

func TestAListTheRuntimeRefusesFails(t *testing.T) {
	r, binary := aContainerRuntime(t)
	binary.fails["ps"] = true

	if _, err := r.List(); err == nil {
		t.Fatal("List answered no error")
	}
}

func TestAStoppedSessionsContainerIsKilledThenRemoved(t *testing.T) {
	r, binary := aContainerRuntime(t)

	if err := r.Stop(scout); err != nil {
		t.Fatal(err)
	}

	if want := []string{"kill trierarch-" + scout, "rm --force trierarch-" + scout, "ps --all --filter label=aeolus.trierarch=aeolus-trierarch --format {{.Names}} {{.State}}"}; !slices.Equal(binary.calls, want) {
		t.Fatalf("asked %q, want %q", binary.calls, want)
	}
}

func TestAStopFailsWhileTheShipsContainerIsStillListedSoItsFolderIsNotRead(t *testing.T) {
	r, binary := aContainerRuntime(t)
	binary.fails["rm"] = true
	binary.answers["ps"] = "trierarch-" + scout + " running\n"

	err := r.Stop(scout)

	if err == nil || !strings.Contains(err.Error(), "the container of "+scout+" is still there after its stop: rm failed") {
		t.Fatalf("Stop = %v, want it to say the container is still there", err)
	}
}

func TestPodmanNetworkCleanupFailurePointsToTheTrierarchFinding(t *testing.T) {
	r, _ := aContainerRuntime(t)
	r.Run = func(args ...string) (string, error) {
		switch args[0] {
		case "rm":
			return "", errors.New("rootless netns: kill network process: permission denied")
		case "ps":
			return "trierarch-" + scout + " running\n", nil
		default:
			return "", nil
		}
	}
	err := r.Stop(scout)
	if err == nil || !strings.Contains(err.Error(), "pasta AppArmor") || !strings.Contains(err.Error(), "trierarch ship") {
		t.Fatalf("Stop = %v, want a pointer to the trierarch ship's pasta AppArmor finding", err)
	}
}

func TestAStopFailsWhenTheContainersCannotBeListedAfterItSoItsFolderIsNotRead(t *testing.T) {
	r, binary := aContainerRuntime(t)
	binary.fails["ps"] = true

	if err := r.Stop(scout); err == nil {
		t.Fatal("Stop answered no error")
	}
}

func TestAShipWhoseContainerIsGoneIsStoppedWhateverItsKillAndRemoveSaid(t *testing.T) {
	r, binary := aContainerRuntime(t)
	binary.fails["kill"] = true
	binary.fails["rm"] = true

	if err := r.Stop(scout); err != nil {
		t.Fatalf("Stop = %v, want none", err)
	}
}

func TestTheSessionsRootIsItsContainersFirstProcess(t *testing.T) {
	tests := []struct {
		inspected string
		fails     bool
		want      int
	}{
		{"4242\n", false, 4242},
		{"0\n", false, 0},
		{"1\n", false, 0},
		{"", true, 0},
	}
	for _, test := range tests {
		r, binary := aContainerRuntime(t)
		binary.answers["inspect"] = test.inspected
		binary.fails["inspect"] = test.fails

		if got := r.Root(scout); got != test.want {
			t.Errorf("Root with inspect %q (fails %v) = %d, want %d", test.inspected, test.fails, got, test.want)
		}
		if !slices.Equal(binary.calls, []string{"inspect --format {{.State.Pid}} trierarch-" + scout}) {
			t.Errorf("asked %q", binary.calls)
		}
	}
}

// withoutSocketToken is the env file without its socket token's line, which is random at each start.
func withoutSocketToken(envFile string) string {
	var kept strings.Builder
	for _, line := range strings.SplitAfter(envFile, "\n") {
		if !strings.HasPrefix(line, "AEOLUS_SOCKET_TOKEN=") {
			kept.WriteString(line)
		}
	}
	return kept.String()
}

// socketTokenIn is the socket token the env file gives the session; empty without one.
func socketTokenIn(envFile string) string {
	for _, line := range strings.Split(envFile, "\n") {
		if token, ok := strings.CutPrefix(line, "AEOLUS_SOCKET_TOKEN="); ok {
			return token
		}
	}
	return ""
}

func TestEachStartGivesTheSessionAFreshSocketTokenOfItsOwnThroughItsEnvFileAlone(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	envFile := filepath.Join(files.Folder, "session.env")

	held, err := r.heldAs(aSession(t.TempDir()), files)
	if err != nil {
		t.Fatal(err)
	}
	first := socketTokenIn(readFile(t, envFile))
	if _, err := r.heldAs(aSession(t.TempDir()), files); err != nil {
		t.Fatal(err)
	}
	second := socketTokenIn(readFile(t, envFile))

	if len(first) < 32 || len(second) < 32 || first == second {
		t.Fatalf("socket tokens of two starts %q and %q, want two random ones", first, second)
	}
	if strings.Contains(strings.Join(held.Command, " "), first) {
		t.Fatalf("the socket token is on the command line: %q", held.Command)
	}
}

func TestTheShipsSocketTokenIsTheOneItsRunningSessionHolds(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	if _, err := r.heldAs(aSession(t.TempDir()), files); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(files.PID, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}

	if got, want := SocketTokenOf(r.Holds.Sessions, scout), socketTokenIn(readFile(t, filepath.Join(files.Folder, "session.env"))); got == "" || got != want {
		t.Fatalf("SocketTokenOf(%s) = %q, want the env file's %q", scout, got, want)
	}
	if got := SocketTokenOf(r.Holds.Sessions, "shp_01m6ny0nbtx4jc6hf1pqr2fx2g"); got != "" {
		t.Fatalf("SocketTokenOf(another ship) = %q, want none", got)
	}
}

func TestAShipWhoseSessionNoLongerRunsHasNoSocketToken(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	if _, err := r.heldAs(aSession(t.TempDir()), files); err != nil {
		t.Fatal(err)
	}

	if got := SocketTokenOf(r.Holds.Sessions, scout); got != "" {
		t.Fatalf("SocketTokenOf(%s) with no hold running = %q, want none", scout, got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestAPathIsRemovedWithinTheRuntimesUserNamespace(t *testing.T) {
	var ran []string
	runtime := Runtime{Run: func(args ...string) (string, error) { ran = args; return "", nil }}

	if err := runtime.RemoveWithinUserNamespace("/worktrees/aeolus-fleet/.trash/scout.1"); err != nil {
		t.Fatal(err)
	}

	if want := []string{"unshare", "rm", "-rf", "--", "/worktrees/aeolus-fleet/.trash/scout.1"}; !slices.Equal(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

func TestAFolderIsMovedWithinTheRuntimesUserNamespaceItsOwnWriteGivenFirst(t *testing.T) {
	var ran [][]string
	runtime := Runtime{Run: func(args ...string) (string, error) { ran = append(ran, args); return "", nil }}

	if err := runtime.MoveWithinUserNamespace("/worktrees/aeolus-fleet/scout", "/worktrees/aeolus-fleet/.trash/scout.1"); err != nil {
		t.Fatal(err)
	}

	want := [][]string{
		{"unshare", "chmod", "u+rwx", "--", "/worktrees/aeolus-fleet/scout"},
		{"unshare", "mv", "-T", "--", "/worktrees/aeolus-fleet/scout", "/worktrees/aeolus-fleet/.trash/scout.1"},
	}
	if !reflect.DeepEqual(ran, want) {
		t.Errorf("ran %q, want %q", ran, want)
	}
}

func TestAFolderIsNotMovedWithinTheRuntimesUserNamespaceWhenItsOwnWriteCannotBeGiven(t *testing.T) {
	var ran [][]string
	runtime := Runtime{Run: func(args ...string) (string, error) { ran = append(ran, args); return "", errors.New("chmod failed") }}

	if err := runtime.MoveWithinUserNamespace("/worktrees/aeolus-fleet/scout", "/worktrees/aeolus-fleet/.trash/scout.1"); err == nil {
		t.Error("MoveWithinUserNamespace() with chmod failing = nil, want why")
	}

	if len(ran) != 1 {
		t.Errorf("ran %q, want the chmod alone", ran)
	}
}

func TestACallWithinTheRuntimesUserNamespaceEndsAtItsTimeLimit(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "podman")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	runtime := Runtime{Binary: binary}
	started := time.Now()

	err := runtime.withinUserNamespace(100*time.Millisecond, "rm", "-rf", "--", "/worktrees/aeolus-fleet/.trash/scout.1")

	if err == nil || time.Since(started) > 5*time.Second {
		t.Errorf("withinUserNamespace() of a runtime that hangs = %v after %v, want it ended at its time limit", err, time.Since(started))
	}
}

func TestASessionsSecretVariablesGoInItsEnvFileAloneNeverOnTheCommandLine(t *testing.T) {
	r, _ := aContainerRuntime(t)
	files := filesOf(t, r)
	session := aSession(t.TempDir())
	session.Env["AEOLUS_EXAMPLE"] = "plain"
	session.SecretEnv = map[string]string{"AEOLUS_MCP_TOKEN": "scouts-mcp-token"}

	held, err := r.heldAs(session, files)

	envFile := filepath.Join(files.Folder, "session.env")
	want := "AEOLUS_EXAMPLE=plain\nAEOLUS_LAUNCH=launch-1\nAEOLUS_MCP_TOKEN=scouts-mcp-token\nCLAUDE_CODE_OAUTH_TOKEN=sk-ant-oat01-token\n"
	if got := withoutSocketToken(readFile(t, envFile)); err != nil || got != want || modeOf(t, envFile) != 0o600 {
		t.Fatalf("env file %q (%v), %v; want %q", got, modeOf(t, envFile), err, want)
	}
	if strings.Contains(strings.Join(held.Command, " "), "scouts-mcp-token") || len(held.SecretEnv) != 0 {
		t.Fatalf("held as %q with secret variables %v, want the token in the env file alone", held.Command, held.SecretEnv)
	}
}

func TestContainerStartsWithAnEmptyShipTempMountedAtTmp(t *testing.T) {
	r, _ := aContainerRuntime(t)
	shipFolder := filepath.Join(t.TempDir(), "ships", scout)
	temp := filepath.Join(shipFolder, "tmp")
	if err := os.MkdirAll(temp, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(temp, "old"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	session := aSession(t.TempDir())
	session.ShipFolder = shipFolder
	held, err := r.heldAs(session, filesOf(t, r))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(held.Command, temp+":/tmp") {
		t.Fatalf("command %q does not mount ship temp", held.Command)
	}
	if _, err := os.Stat(filepath.Join(temp, "old")); !os.IsNotExist(err) {
		t.Fatalf("old temp remains: %v", err)
	}
	if mode := modeOf(t, temp); mode != 0700 {
		t.Fatalf("temp mode %v, want 0700", mode)
	}
}

func TestAShipCrewedFreshHasItsHomeAndItsSocketFolderInItsShipsFolderMadeForItsOwnerAlone(t *testing.T) {
	r, _ := aContainerRuntime(t)
	shipFolder := filepath.Join(t.TempDir(), "ships", scout)
	session := aSession(filepath.Join(shipFolder, "worktree"))
	session.ShipFolder = shipFolder

	held, err := r.heldAs(session, filesOf(t, r))

	home, sockets := filepath.Join(shipFolder, "home"), filepath.Join(shipFolder, "sockets")
	words := strings.Join(held.Command, " ")
	if err != nil || !strings.Contains(words, "--volume "+home+":/home/ubuntu ") || !strings.Contains(words, "--volume "+sockets+":"+sockets+" ") {
		t.Fatalf("held as %q, %v", held.Command, err)
	}
	for _, folder := range []string{home, sockets} {
		if mode := modeOf(t, folder); mode != 0o700 {
			t.Errorf("%s has mode %v, want 0700", folder, mode)
		}
	}
	for _, folder := range []string{filepath.Join(r.Homes, scout), filepath.Join(r.Sockets, scout)} {
		if _, err := os.Lstat(folder); !os.IsNotExist(err) {
			t.Errorf("%s was made: %v", folder, err)
		}
	}
}
