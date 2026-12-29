package cli

import (
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloud"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
)

const cloudShipID = "shp_01m6jwb5xwnnezed207ddz58es"

// aCloudProcess is the cloud trierarch's process as run keeps it.
type aCloudProcess struct {
	exited    chan struct{}
	isStopped bool
}

func (p *aCloudProcess) Exited() <-chan struct{} { return p.exited }

func (p *aCloudProcess) Stop() {
	p.isStopped = true
	p.end()
}

// end is the process ending by itself.
func (p *aCloudProcess) end() {
	select {
	case <-p.exited:
	default:
		close(p.exited)
	}
}

// cloudDoubles are what a test sees of the cloud trierarch on a machine.
type cloudDoubles struct {
	isSignedIn bool
	passes     int
	started    []*aCloudProcess
	// kept is the crew file and configuration the cloud process read.
	kept          crew.File
	configuration cloud.Configuration
}

// aCloudMain is a machine whose claude program is signed in to claude.ai.
func aCloudMain(t *testing.T) (Machine, *anInstalledService, *aFleet, *cloudDoubles) {
	t.Helper()
	machine, installed, fleet := aMain(t)
	doubles := &cloudDoubles{isSignedIn: true}
	machine.CloudSignedIn = func() (bool, error) { return doubles.isSignedIn, nil }
	machine.NewCloudPass = func(_ paths.Paths, kept crew.File, configuration cloud.Configuration, _ string) (func(ctx context.Context) error, error) {
		doubles.kept, doubles.configuration = kept, configuration
		return func(context.Context) error { doubles.passes++; return nil }, nil
	}
	machine.StartCloud = func() (CloudProcess, error) {
		process := &aCloudProcess{exited: make(chan struct{})}
		doubles.started = append(doubles.started, process)
		return process, nil
	}
	return machine, installed, fleet, doubles
}

func cloudSetupWords() []string {
	return []string{"init", "--cloud", "--fleet-url", fleetURL, "--ship-id", cloudShipID, "--secret-stdin", "--plugin-ship-id", pluginShipID}
}

func textOfFile(t *testing.T, path string) string {
	t.Helper()
	text, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func TestInitCloudRegistersTheCloudTrierarchWritesItsFolderAndInstallsTheService(t *testing.T) {
	machine, installed, fleet, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")

	output, code := Main(cloudSetupWords(), machine)

	if code != 0 {
		t.Fatalf("init --cloud answered %q, %d", output, code)
	}
	if !reflect.DeepEqual(fleet.registered, []string{cloudShipID}) {
		t.Errorf("registered %v, want the cloud trierarch's ship once", fleet.registered)
	}
	kept, err := crew.Read(at.Cloud.CrewToken)
	if err != nil {
		t.Fatal(err)
	}
	if want := (crew.File{FleetURL: fleetURL, ShipID: cloudShipID, PluginShipID: pluginShipID, CrewToken: cloudShipID + "-crew-token-1"}); kept != want {
		t.Errorf("the cloud crew file holds %+v, want %+v", kept, want)
	}
	if info, err := os.Stat(at.Cloud.CrewToken); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the cloud crew file's mode is %v, %v, want 600", info, err)
	}
	configuration, err := cloud.LoadConfiguration(at.Cloud.Config)
	if err != nil || configuration != cloud.InitialConfiguration() {
		t.Errorf("the cloud configuration is %+v, %v, want the initial one", configuration, err)
	}
	if _, err := os.Stat(at.CrewToken); err == nil {
		t.Error("init --cloud wrote a crew token for a trierarch of the computer itself")
	}
	if !slices.Contains(installed.calls, "install") {
		t.Errorf("the service got %v, want it installed on a computer without a trierarch", installed.calls)
	}
	if strings.Contains(output, secret) {
		t.Errorf("init --cloud said the secret: %s", output)
	}
}

func TestInitCloudTrustsTheFolderOfItsClonesForTheClaudeProgram(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")
	claudeCode := &aClaudeCode{}
	machine.ClaudeCode = func(string, string) ClaudeCode { return claudeCode }

	output, code := Main(cloudSetupWords(), machine)

	if code != 0 {
		t.Fatalf("init --cloud answered %q, %d", output, code)
	}
	if !reflect.DeepEqual(claudeCode.trusted, []string{at.Cloud.Repositories}) {
		t.Errorf("the claude program trusts %v, want the folder of the cloud trierarch's clones, %s: a start in a folder it does not trust stops to ask", claudeCode.trusted, at.Cloud.Repositories)
	}
	if claudeCode.isOnboardingComplete {
		t.Error("init --cloud completed the claude program's onboarding, which the person who signs it in to claude.ai does")
	}
	if want := "The claude program trusts " + at.Cloud.Repositories + ", where the cloud trierarch keeps its clones: a start there asks no trust question."; !strings.Contains(output, want) {
		t.Errorf("init --cloud said %q, want it to say %q", output, want)
	}
}

func TestInitCloudOnAComputerWithATrierarchLeavesItsFilesAndItsServiceAlone(t *testing.T) {
	machine, installed, _, _ := aCloudMain(t)
	Main(setupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	own, configuration := textOfFile(t, at.CrewToken), textOfFile(t, at.Config)
	calls := len(installed.calls)

	output, code := Main(cloudSetupWords(), machine)

	if code != 0 {
		t.Fatalf("init --cloud answered %q, %d", output, code)
	}
	if textOfFile(t, at.CrewToken) != own || textOfFile(t, at.Config) != configuration {
		t.Error("init --cloud changed the crew file or the configuration of the computer's own trierarch")
	}
	if len(installed.calls) != calls {
		t.Errorf("the service got %v more, want it left as it runs", installed.calls[calls:])
	}
	if !strings.Contains(output, "The service runs already: it starts the cloud trierarch within a few seconds.") {
		t.Errorf("init --cloud said %q, want that the running service starts the cloud trierarch", output)
	}
}

func TestInitCloudRunAgainRegistersNothingAndKeepsTheConfiguration(t *testing.T) {
	machine, _, fleet, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")
	Main(cloudSetupWords(), machine)
	if err := cloud.WriteConfiguration(at.Cloud.Config, cloud.Configuration{Enabled: false, Caps: cloud.Caps{Ships: 3}, Environment: "fleet ships"}); err != nil {
		t.Fatal(err)
	}

	output, code := Main(cloudSetupWords(), machine)

	if code != 0 || len(fleet.registered) != 1 {
		t.Errorf("init --cloud again answered %q, %d and registered %v, want nothing registered again", output, code, fleet.registered)
	}
	configuration, err := cloud.LoadConfiguration(at.Cloud.Config)
	if want := (cloud.Configuration{Enabled: false, Caps: cloud.Caps{Ships: 3}, Environment: "fleet ships"}); err != nil || configuration != want {
		t.Errorf("the cloud configuration is %+v, %v, want it kept as %+v", configuration, err, want)
	}
}

func TestInitCloudTakesMaxShipsAsItsCap(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")

	if output, code := Main(append(cloudSetupWords(), "--max-ships", "3"), machine); code != 0 {
		t.Fatalf("init --cloud answered %q, %d", output, code)
	}

	configuration, err := cloud.LoadConfiguration(at.Cloud.Config)
	if want := (cloud.Configuration{Enabled: true, Caps: cloud.Caps{Ships: 3}}); err != nil || configuration != want {
		t.Errorf("the cloud configuration is %+v, %v, want %+v", configuration, err, want)
	}
}

func TestInitCloudRefusesWhatItCannotUseBeforeItRegisters(t *testing.T) {
	cases := []struct {
		name  string
		words []string
		want  string
	}{
		{"no secret", []string{"init", "--cloud", "--fleet-url", fleetURL, "--ship-id", cloudShipID}, "init needs --fleet-url, --ship-id and --secret-stdin: --secret-stdin is missing"},
		{"a cap that is no number", append(cloudSetupWords(), "--max-ships", "many"), "--max-ships is a whole number of at least 1"},
		{"a cap of zero", append(cloudSetupWords(), "--max-ships", "0"), "--max-ships is a whole number of at least 1"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			machine, _, fleet, _ := aCloudMain(t)

			output, code := Main(each.words, machine)

			if code != 1 || output != each.want {
				t.Errorf("init --cloud answered %q, %d, want %q, 1", output, code, each.want)
			}
			if len(fleet.registered) != 0 {
				t.Errorf("registered %v before the refusal", fleet.registered)
			}
		})
	}
}

func TestInitCloudRefusesTheShipOfTheComputersOwnTrierarch(t *testing.T) {
	machine, _, fleet, _ := aCloudMain(t)
	Main(setupWords(), machine)
	registered := len(fleet.registered)

	output, code := Main([]string{"init", "--cloud", "--fleet-url", fleetURL, "--ship-id", shipID, "--secret-stdin"}, machine)

	if code != 1 || !strings.Contains(output, shipID+" is the trierarch of this computer itself") {
		t.Errorf("init --cloud answered %q, %d, want the refusal of the computer's own ship", output, code)
	}
	if len(fleet.registered) != registered {
		t.Errorf("registered %v more", fleet.registered[registered:])
	}
}

func TestInitCloudSaysWhenTheClaudeProgramIsNotSignedInToClaudeAi(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	doubles.isSignedIn = false

	output, code := Main(cloudSetupWords(), machine)

	if code != 0 || !strings.Contains(output, "The claude program is not signed in to claude.ai") {
		t.Errorf("init --cloud answered %q, %d, want it to say the claude program is not signed in", output, code)
	}
}

func TestInitCloudNamesTheFlagsOfTheSetupLineACloudTrierarchDoesNotUse(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)

	output, code := Main(append(cloudSetupWords(), "--harnesses", "claude-code", "--max-running", "2", "--no-repositories"), machine)

	if code != 0 || !strings.Contains(output, "Not used by a cloud trierarch: --harnesses, --max-running, --no-repositories.") {
		t.Errorf("init --cloud answered %q, %d, want the flags it does not use named", output, code)
	}
}

func TestCloudRunsItsPassesAndEndsWhenStopped(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	stop := make(chan struct{})
	machine.Stop = stop
	machine.PID = 77
	machine.After = func(time.Duration) <-chan time.Time {
		if doubles.passes == 3 {
			close(stop)
			return nil
		}
		ready := make(chan time.Time, 1)
		ready <- time.Time{}
		return ready
	}

	output, code := Main([]string{"cloud"}, machine)

	if code != 0 || output != "aeolus-trierarch cloud stopped." {
		t.Errorf("cloud answered %q, %d", output, code)
	}
	if doubles.passes != 3 {
		t.Errorf("%d passes ran, want 3", doubles.passes)
	}
	if doubles.kept.ShipID != cloudShipID || doubles.configuration != cloud.InitialConfiguration() {
		t.Errorf("the passes run for %+v with %+v, want the cloud trierarch's own crew file and configuration", doubles.kept, doubles.configuration)
	}
	if running, isRead := readRunning(at.Cloud.Running); !isRead || running.PID != 77 || running.Version != Version {
		t.Errorf("cloud/running.json says %+v, want pid 77 and this version", running)
	}
}

func TestCloudEndsWhenTheProcessThatKeepsItIsGone(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	gone := make(chan struct{})
	close(gone)
	machine.ParentGone = gone
	machine.After = func(time.Duration) <-chan time.Time { return nil }

	output, code := Main([]string{"cloud"}, machine)

	if code != 0 || output != "aeolus-trierarch cloud stopped." {
		t.Errorf("cloud answered %q, %d", output, code)
	}
}

func TestCloudGoesOnAfterAPassThatFailed(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	passes := 0
	machine.NewCloudPass = func(paths.Paths, crew.File, cloud.Configuration, string) (func(ctx context.Context) error, error) {
		return func(context.Context) error { passes++; return errors.New("the fleet did not answer") }, nil
	}
	logged := []string{}
	machine.Log = func(line string) { logged = append(logged, line) }
	machine.After = func(time.Duration) <-chan time.Time {
		if passes == 2 {
			close(stop)
			return nil
		}
		ready := make(chan time.Time, 1)
		ready <- time.Time{}
		return ready
	}

	Main([]string{"cloud"}, machine)

	if passes != 2 || !slices.Contains(logged, "the cloud pass failed: the fleet did not answer") {
		t.Errorf("%d passes ran and %v was logged, want 2 passes and each failure logged", passes, logged)
	}
}

func TestCloudWithoutItsFolderSaysToRunInitCloud(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")

	output, code := Main([]string{"cloud"}, machine)

	if want := "no crew token at " + at.Cloud.CrewToken + ": run aeolus-trierarch init --cloud first"; code != 1 || output != want {
		t.Errorf("cloud answered %q, %d, want %q, 1", output, code, want)
	}
}

func TestCloudDoesNotRunAgainstACoreItsVersionDoesNotTake(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	machine.CoreVersionRefusal = func(string) string { return "the fleet's core is older than this trierarch runs against" }

	output, code := Main([]string{"cloud"}, machine)

	if code != 1 || output != "the fleet's core is older than this trierarch runs against" || doubles.passes != 0 {
		t.Errorf("cloud answered %q, %d after %d passes, want the refusal and no pass", output, code, doubles.passes)
	}
}

// Scenario 5: two processes on one state would each start a session for the same request, so the folder has one process.
func TestASecondCloudProcessBesideARunningOneRunsNoPassAndLeavesWhatTheFirstSaysOfItself(t *testing.T) {
	first, _, _, _ := aCloudMain(t)
	Main(cloudSetupWords(), first)
	at := paths.Of(first.HomeDirectory, "")
	stop := make(chan struct{})
	first.Stop = stop
	first.PID = 77
	isRunning := make(chan struct{})
	first.NewCloudPass = func(paths.Paths, crew.File, cloud.Configuration, string) (func(ctx context.Context) error, error) {
		return func(context.Context) error { close(isRunning); return nil }, nil
	}
	first.After = func(time.Duration) <-chan time.Time { return nil }
	ended := make(chan int)
	go func() {
		_, code := Main([]string{"cloud"}, first)
		ended <- code
	}()
	<-isRunning

	second := first
	second.PID = 78
	second.Stop = nil
	passes := 0
	second.NewCloudPass = func(paths.Paths, crew.File, cloud.Configuration, string) (func(ctx context.Context) error, error) {
		return func(context.Context) error { passes++; return nil }, nil
	}
	second.After = func(time.Duration) <-chan time.Time { return nil }
	gone := make(chan struct{})
	close(gone)
	second.ParentGone = gone

	output, code := Main([]string{"cloud"}, second)

	if want := "the cloud trierarch runs already, as pid 77: one process crews its ships"; code != 1 || output != want {
		t.Errorf("a second cloud process answered %q, %d, want %q, 1", output, code, want)
	}
	if passes != 0 {
		t.Errorf("the second cloud process ran %d passes beside the first, want none", passes)
	}
	if running, isRead := readRunning(at.Cloud.Running); !isRead || running.PID != 77 {
		t.Errorf("cloud/running.json says %+v, want the first process, pid 77", running)
	}

	close(stop)
	if code := <-ended; code != 0 {
		t.Errorf("the first cloud process ended with %d, want 0", code)
	}
	if _, code := Main([]string{"cloud"}, second); code != 0 || passes != 1 {
		t.Errorf("a cloud process started once the first ended answered %d after %d passes, want 0 after its one pass", code, passes)
	}
}

// stoppingAfter is a wait between passes that runs what each wait brings, then stops the run at the last one.
func stoppingAfter(machine *Machine, waits ...func()) {
	stop := make(chan struct{})
	machine.Stop = stop
	asked := 0
	machine.After = func(time.Duration) <-chan time.Time {
		if asked == len(waits) {
			close(stop)
			return nil
		}
		waits[asked]()
		asked++
		ready := make(chan time.Time, 1)
		ready <- time.Time{}
		return ready
	}
}

func TestRunStartsTheCloudProcessAndStartsItAgainWhenItEnded(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(setupWords(), machine)
	Main(cloudSetupWords(), machine)
	stoppingAfter(&machine, func() {}, func() { doubles.started[0].end() }, func() {})

	Main([]string{"run"}, machine)

	if len(doubles.started) != 2 {
		t.Fatalf("the cloud process was started %d times, want once and once more after it ended", len(doubles.started))
	}
	if doubles.started[0].isStopped || !doubles.started[1].isStopped {
		t.Errorf("stopped: first %v, second %v; want the one that runs stopped as run stops", doubles.started[0].isStopped, doubles.started[1].isStopped)
	}
}

func TestRunStartsNoCloudProcessWithoutACloudCrewToken(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(setupWords(), machine)
	stoppingAfter(&machine, func() {}, func() {})

	Main([]string{"run"}, machine)

	if len(doubles.started) != 0 {
		t.Errorf("the cloud process was started %d times on a computer without a cloud trierarch", len(doubles.started))
	}
}

func TestRunStartsTheCloudProcessOnceItsCrewTokenIsThere(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(setupWords(), machine)
	stoppingAfter(&machine, func() {}, func() { Main(cloudSetupWords(), machine) }, func() {})

	Main([]string{"run"}, machine)

	if len(doubles.started) != 1 {
		t.Errorf("the cloud process was started %d times, want once after init --cloud wrote its crew token", len(doubles.started))
	}
}

func TestRunOnAComputerWithoutATrierarchKeepsTheCloudProcessAlone(t *testing.T) {
	machine, _, _, doubles := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	passes := 0
	machine.NewPass = nil
	stoppingAfter(&machine, func() { passes++ }, func() {})

	output, code := Main([]string{"run"}, machine)

	if code != 0 || output != "aeolus-trierarch stopped." {
		t.Errorf("run answered %q, %d", output, code)
	}
	if len(doubles.started) != 1 || !doubles.started[0].isStopped {
		t.Errorf("the cloud process: %+v, want one started and stopped as run stops", doubles.started)
	}
	if running, isRead := readRunning(at.Running); !isRead || running.PID != machine.PID || running.Version != Version {
		t.Errorf("running.json says %+v, want this process and version", running)
	}
}

func TestRunWithoutAnyCrewTokenSaysToRunInit(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")

	output, code := Main([]string{"run"}, machine)

	if want := "no crew token at " + at.CrewToken + ": run aeolus-trierarch init first"; code != 1 || output != want {
		t.Errorf("run answered %q, %d, want %q, 1", output, code, want)
	}
}

func TestConfigCheckChecksTheCloudConfigurationToo(t *testing.T) {
	machine, at := aCheckedMachine(t)
	machine.CloudSignedIn = func() (bool, error) { return true, nil }
	Main(cloudSetupWords(), machine)

	output, code := Main([]string{"config", "check"}, machine)

	if want := "The cloud configuration at " + at.Cloud.Config + " fits: enabled, 10 ships, the default cloud environment of its claude.ai login."; code != 0 || !strings.Contains(output, want) {
		t.Errorf("config check answered %q, %d, want it to say %q", output, code, want)
	}

	if err := os.WriteFile(at.Cloud.Config, []byte(`{"enabled":true,"caps":{"ships":0}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	output, code = Main([]string{"config", "check"}, machine)
	if want := "the configuration at " + at.Cloud.Config + " does not fit: caps.ships is a whole number of at least 1"; code != 1 || output != want {
		t.Errorf("config check answered %q, %d, want %q, 1", output, code, want)
	}
}

func TestConfigCheckRefusesBypassPermissionsForClaudeCodeCloud(t *testing.T) {
	machine, at := aCheckedMachine(t)
	machine.CloudSignedIn = func() (bool, error) { return true, nil }
	Main(cloudSetupWords(), machine)
	if err := os.WriteFile(at.Cloud.Config, []byte(`{"enabled":true,"caps":{"ships":2},"permissionMode":"bypassPermissions"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	output, code := Main([]string{"config", "check"}, machine)

	if want := "permissionMode must be auto or acceptEdits"; code != 1 || !strings.Contains(output, want) {
		t.Errorf("config check answered %q, %d, want it to refuse with %q", output, code, want)
	}
}

func TestConfigCheckOnAComputerWithoutATrierarchChecksTheCloudConfigurationAlone(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	at := paths.Of(machine.HomeDirectory, "")
	Main(cloudSetupWords(), machine)
	if err := cloud.WriteConfiguration(at.Cloud.Config, cloud.Configuration{Enabled: false, Caps: cloud.Caps{Ships: 2}, Environment: "fleet ships"}); err != nil {
		t.Fatal(err)
	}

	output, code := Main([]string{"config", "check"}, machine)

	if want := "The cloud configuration at " + at.Cloud.Config + " fits: switched off, 2 ships, cloud environment fleet ships."; code != 0 || output != want {
		t.Errorf("config check answered %q, %d, want %q, 0", output, code, want)
	}
}

// aCloudShip is a ship the cloud trierarch keeps in its state.
func aCloudShip(t *testing.T, at paths.Paths, entry cloud.Entry) {
	t.Helper()
	file := cloud.StateFile{Path: at.Cloud.State}
	state, err := file.Load()
	if err != nil {
		t.Fatal(err)
	}
	state.Entries[entry.ShipID] = entry
	if err := file.Save(state); err != nil {
		t.Fatal(err)
	}
}

func TestStatusShowsTheCloudProcessAndEachCloudShipWithItsSessionsLink(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(setupWords(), machine)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	if err := writeRunning(at.Cloud.Running, Running{PID: 77, Version: Version}); err != nil {
		t.Fatal(err)
	}
	aCloudShip(t, at, cloud.Entry{ShipID: otherShipID, ShipName: "scout", SettingsVersion: 1, Repository: "website", Status: cloud.StatusRunning, Since: "2026-10-06T06:00:00.000Z", SessionID: "cse_1", SessionLink: "https://claude.ai/code/session_1"})

	output, code := Main([]string{"status"}, machine)

	if code != 0 {
		t.Fatalf("status answered %q, %d", output, code)
	}
	for _, want := range []string{
		"Claude Code cloud: runs as pid 77, 1 of 10 ships",
		"Cloud fleet: " + fleetURL + ", the lease of " + cloudShipID + " is valid",
		"Cloud ship: scout (" + otherShipID + "): running, https://claude.ai/code/session_1",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("status said %q, want a line %q", output, want)
		}
	}

	output, _ = Main([]string{"status", "--json"}, machine)
	said, _ := decoded(t, output)["cloud"].(map[string]any)
	ships, _ := said["ships"].([]any)
	if len(ships) != 1 || !reflect.DeepEqual(ships[0], map[string]any{"shipId": otherShipID, "name": "scout", "status": "running", "since": "2026-10-06T06:00:00.000Z", "sessionLink": "https://claude.ai/code/session_1"}) {
		t.Errorf("status --json says of the cloud ships %v", said["ships"])
	}
}

func TestStatusSaysWhenTheCloudProcessDoesNotRunOrIsSwitchedOff(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(setupWords(), machine)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	if err := cloud.WriteConfiguration(at.Cloud.Config, cloud.Configuration{Enabled: false, Caps: cloud.Caps{Ships: 4}}); err != nil {
		t.Fatal(err)
	}

	output, _ := Main([]string{"status"}, machine)

	if want := "Claude Code cloud: does not run, switched off in its configuration, 0 of 4 ships"; !strings.Contains(output, want) {
		t.Errorf("status said %q, want a line %q", output, want)
	}
}

func TestStatusOnAComputerWithoutACloudTrierarchSaysNothingOfOne(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(setupWords(), machine)

	output, _ := Main([]string{"status"}, machine)
	if strings.Contains(output, "cloud") {
		t.Errorf("status said %q, want no word of a cloud trierarch", output)
	}
	output, _ = Main([]string{"status", "--json"}, machine)
	if _, isSaid := decoded(t, output)["cloud"]; isSaid {
		t.Errorf("status --json names a cloud trierarch: %s", output)
	}
}

func TestStatusOnAComputerWithoutATrierarchShowsTheCloudTrierarchAlone(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	aCloudShip(t, at, cloud.Entry{ShipID: otherShipID, SettingsVersion: 1, Repository: "website", Status: cloud.StatusCrewing, Since: "2026-10-06T06:00:00.000Z"})

	output, code := Main([]string{"status"}, machine)

	if code != 0 {
		t.Fatalf("status answered %q, %d", output, code)
	}
	for _, want := range []string{"Version: " + Version, "Service: ", "Claude Code cloud: ", "Cloud ship: " + otherShipID + ": crewing, its session is not known yet"} {
		if !strings.Contains(output, want) {
			t.Errorf("status said %q, want %q in it", output, want)
		}
	}
	if strings.Contains(output, "Caps:") {
		t.Errorf("status said %q, want nothing of a trierarch of the computer itself", output)
	}
}

func TestListShowsTheCloudShipsWithTheirSessions(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)
	Main(cloudSetupWords(), machine)
	at := paths.Of(machine.HomeDirectory, "")
	aCloudShip(t, at, cloud.Entry{ShipID: otherShipID, ShipName: "scout", SettingsVersion: 1, Repository: "website", Ref: "feature/login", Status: cloud.StatusRestarting, Since: "2026-10-06T06:00:00.000Z", SessionLink: "https://claude.ai/code/session_1", NewCrews: []string{"2026-10-06T06:00:00.000Z"}})

	output, code := Main([]string{"list"}, machine)

	want := "SHIP                            STATE       HARNESS            WORKSPACE                              SINCE                     RESTARTS  SESSION\n" +
		otherShipID + "  restarting  claude-code-cloud  repositories website at feature/login  2026-10-06T06:00:00.000Z  1         https://claude.ai/code/session_1"
	if code != 0 || output != want {
		t.Errorf("list answered\n%s\n%d, want\n%s", output, code, want)
	}

	output, _ = Main([]string{"list", "--json"}, machine)
	if !strings.Contains(output, `"session": "https://claude.ai/code/session_1"`) || !strings.Contains(output, `"harness": "claude-code-cloud"`) {
		t.Errorf("list --json says %s, want the cloud ship with its harness and session", output)
	}
}

func TestTheUsageNamesInitCloudAndTheCloudCommand(t *testing.T) {
	machine, _, _, _ := aCloudMain(t)

	output, _ := Main([]string{"--help"}, machine)

	for _, want := range []string{"init --cloud --fleet-url <url> --ship-id <id> --secret-stdin", "  cloud          what run keeps beside itself on a computer with a cloud trierarch"} {
		if !strings.Contains(output, want) {
			t.Errorf("the usage lacks %q", want)
		}
	}
}
