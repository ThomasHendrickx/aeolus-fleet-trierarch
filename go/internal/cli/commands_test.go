package cli

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/receiving"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
)

const scout = "shp_01m6jyczpnpp5c0vxh54c966cy"

func trierarchHome(machine Machine) paths.Paths {
	return paths.Of(machine.HomeDirectory, "")
}

func TestRunRefusesACoreOlderThanItNeedsBeforeItSaysItsVersion(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	_ = os.Remove(trierarchHome(machine).Running)
	machine.CoreVersionRefusal = func(string) string { return "trierarch 1.0.0 needs core 0.35.0 or later" }

	output, code := Main([]string{"run"}, machine)

	if code != 1 || output != "trierarch 1.0.0 needs core 0.35.0 or later" {
		t.Fatalf("answered %q, %d", output, code)
	}
	if _, err := os.Stat(trierarchHome(machine).Running); err == nil {
		t.Fatalf("running.json was written")
	}
}

func TestRunRunsAPassEveryIntervalUntilItIsStopped(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	passes := 0
	machine.NewPass = func(paths.Paths, crew.File, config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
		return func(context.Context, bool) error {
			passes++
			if passes == 3 {
				close(stop)
			}
			return nil
		}, nil
	}

	_, code := Main([]string{"run"}, machine)

	if code != 0 || passes != 3 {
		t.Fatalf("code %d after %d passes", code, passes)
	}
}

func TestRunWaitsTheWholePassIntervalAfterEachPassHoweverLongItTook(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	machine.PassEvery = 5 * time.Second
	waits := []time.Duration{}
	machine.After = func(wait time.Duration) <-chan time.Time {
		waits = append(waits, wait)
		elapsed := make(chan time.Time, 1)
		if len(waits) == 3 {
			// The third wait never ends: the stop ends it.
			close(stop)
			return elapsed
		}
		elapsed <- time.Time{}
		return elapsed
	}
	machine.NewPass = func(paths.Paths, crew.File, config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
		return func(context.Context, bool) error { return nil }, nil
	}

	_, code := Main([]string{"run"}, machine)

	want := []time.Duration{5 * time.Second, 5 * time.Second, 5 * time.Second}
	if code != 0 || !slices.Equal(waits, want) {
		t.Fatalf("code %d, waits %v, want %v: the wait starts when a pass ends, so a pass's own work adds to the gap between two passes", code, waits, want)
	}
}

func TestAFailedPassIsLoggedAndTheLoopGoesOn(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	logged := []string{}
	machine.Log = func(line string) { logged = append(logged, line) }
	passes := 0
	machine.NewPass = func(paths.Paths, crew.File, config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
		return func(context.Context, bool) error {
			passes++
			if passes == 2 {
				close(stop)
			}
			return os.ErrDeadlineExceeded
		}, nil
	}

	Main([]string{"run"}, machine)

	if passes != 2 || !slices.ContainsFunc(logged, func(line string) bool { return strings.Contains(line, "the pass failed") }) {
		t.Fatalf("%d passes, logged %q", passes, logged)
	}
}

func TestListSaysEachShipItCrewsFromItsState(t *testing.T) {
	machine, _, _ := aMain(t)
	saved := reconciler.Empty()
	saved.Entries[scout] = reconciler.Entry{ShipID: scout, State: "running", Harness: "claude-code", Workspace: reconciler.Workspace{Kind: "repositories", Main: reconciler.RepositoryAt{Repository: "aeolus-fleet"}}, Folder: "/w/aeolus-fleet/scout", Since: "2026-11-04T10:00:00Z", Exits: []string{"2026-11-04T09:59:00Z"}, Options: map[string]string{}}
	if err := (state.File{Path: trierarchHome(machine).State}).Save(saved); err != nil {
		t.Fatal(err)
	}

	output, code := Main([]string{"list", "--json"}, machine)

	if code != 0 || strings.ReplaceAll(strings.ReplaceAll(output, " ", ""), "\n", "") != `[{"shipId":"`+scout+`","state":"running","harness":"claude-code","workspace":"repositoriesaeolus-fleet","folder":"/w/aeolus-fleet/scout","since":"2026-11-04T10:00:00Z","restarts":1}]` {
		t.Fatalf("answered %s, %d", output, code)
	}
}

func TestListSaysNoShipIsCrewedBeforeAny(t *testing.T) {
	machine, _, _ := aMain(t)

	output, code := Main([]string{"list"}, machine)

	if code != 0 || output != "No ship is crewed here." {
		t.Fatalf("answered %q, %d", output, code)
	}
}

func aCheckout(t *testing.T) string {
	t.Helper()
	repository := filepath.Join(t.TempDir(), "aeolus-fleet")
	if out, err := exec.Command("git", "init", "-q", repository).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	return repository
}

func TestAddRepositoryWritesItTrustsItAndRestartsTheService(t *testing.T) {
	machine, installed, _ := aMain(t)
	claudeCode := &aClaudeCode{}
	machine.ClaudeCode = func(string, string) ClaudeCode { return claudeCode }
	Main(setupWords(), machine)
	repository := aCheckout(t)
	installed.calls = nil

	output, code := Main([]string{"add", "repository", "aeolus-fleet", repository}, machine)

	if code != 0 || !strings.Contains(output, "Added the repository aeolus-fleet") {
		t.Fatalf("answered %q, %d", output, code)
	}
	configuration, err := config.Load(trierarchHome(machine).Config)
	if err != nil || configuration.Repositories["aeolus-fleet"].Path != repository {
		t.Fatalf("configuration %+v, %v", configuration.Repositories, err)
	}
	if !slices.Contains(claudeCode.trusted, repository) || !slices.Equal(installed.calls, []string{"restart"}) {
		t.Fatalf("trusted %q, service %q", claudeCode.trusted, installed.calls)
	}
}

func TestAddRepositoryRefusesAFolderThatIsNoGitCheckout(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	folder := t.TempDir()

	output, code := Main([]string{"add", "repository", "aeolus-fleet", folder}, machine)

	if code != 1 || output != folder+" is no git checkout" {
		t.Fatalf("answered %q, %d", output, code)
	}
}

func TestAddRefusesANameThatIsNoName(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)

	output, code := Main([]string{"add", "folder", "Notes", t.TempDir()}, machine)

	if code != 1 || !strings.Contains(output, "Notes is no name") {
		t.Fatalf("answered %q, %d", output, code)
	}
}

func TestRestartRestartsTheServiceAndSaysOnceItRunsAgain(t *testing.T) {
	machine, installed, _ := aMain(t)
	Main(setupWords(), machine)
	installed.calls = nil

	output, code := Main([]string{"restart"}, machine)

	if code != 0 || !slices.Equal(installed.calls, []string{"restart"}) || !strings.Contains(output, "restarted") {
		t.Fatalf("answered %q, %d, service %q", output, code, installed.calls)
	}
}

func TestStopAndStartDriveTheService(t *testing.T) {
	machine, installed, _ := aMain(t)
	Main(setupWords(), machine)
	installed.calls = nil

	Main([]string{"stop"}, machine)
	Main([]string{"start"}, machine)

	if !slices.Equal(installed.calls, []string{"stop", "start"}) {
		t.Fatalf("service %q", installed.calls)
	}
}

func TestUninstallStopsEverySessionItRan(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	running := &aSessionRuntime{running: []string{scout}}
	machine.Sessions = func(paths.Paths) Sessions { return running }

	_, code := Main([]string{"uninstall"}, machine)

	if code != 0 || !slices.Equal(running.stopped, []string{scout}) {
		t.Fatalf("code %d, stopped %q", code, running.stopped)
	}
}

// anOwnShip is the trierarch's own ship: it is sent a ping and a message, receives until the run is stopped and keeps what the run answered.
type anOwnShip struct {
	mu     sync.Mutex
	sent   bool
	acked  []string
	ponged []string
}

func (s *anOwnShip) Receive(ctx context.Context) ([]receiving.Delivery, error) {
	s.mu.Lock()
	if !s.sent {
		s.sent = true
		s.mu.Unlock()
		return []receiving.Delivery{{DeliveryID: "d1", ContentType: "application/vnd.aeolus.ping"}, {DeliveryID: "d2", ContentType: "text/markdown"}}, nil
	}
	s.mu.Unlock()
	<-ctx.Done()
	return nil, ctx.Err()
}

func (s *anOwnShip) Ack(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acked = append(s.acked, id)
	return nil
}

func (s *anOwnShip) Pong(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ponged = append(s.ponged, id)
	return nil
}

func TestRunReceivesBesideThePassesAnswersAPingAndAcknowledgesTheRest(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	ship := &anOwnShip{}
	machine.OwnShip = func(crew.File) receiving.Ship { return ship }
	passes := 0
	machine.NewPass = func(paths.Paths, crew.File, config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
		return func(context.Context, bool) error {
			passes++
			ship.mu.Lock()
			isAnswered := len(ship.acked) == 1 && len(ship.ponged) == 1
			ship.mu.Unlock()
			if isAnswered {
				close(stop)
			}
			return nil
		}, nil
	}

	_, code := Main([]string{"run"}, machine)

	if code != 0 || !slices.Equal(ship.ponged, []string{"d1"}) || !slices.Equal(ship.acked, []string{"d2"}) {
		t.Fatalf("code %d, ponged %v, acked %v", code, ship.ponged, ship.acked)
	}
}

// aCutOffOwnShip is a trierarch's own ship whose fleet refuses to receive for lack of its key, until the run is stopped.
type aCutOffOwnShip struct{}

func (aCutOffOwnShip) Receive(context.Context) ([]receiving.Delivery, error) {
	return nil, &receiving.Refusal{Code: "KEY_UNAVAILABLE", Message: "the key cannot be had"}
}

func (aCutOffOwnShip) Ack(string) error  { return nil }
func (aCutOffOwnShip) Pong(string) error { return nil }

func TestRunTellsEachPassWhetherTheFleetsKeyIsCutOff(t *testing.T) {
	machine, _, _ := aMain(t)
	Main(setupWords(), machine)
	stop := make(chan struct{})
	machine.Stop = stop
	machine.OwnShip = func(crew.File) receiving.Ship { return aCutOffOwnShip{} }
	var told []bool
	machine.NewPass = func(paths.Paths, crew.File, config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
		return func(_ context.Context, isKeyCutOff bool) error {
			told = append(told, isKeyCutOff)
			if isKeyCutOff {
				close(stop)
			}
			return nil
		}, nil
	}

	_, code := Main([]string{"run"}, machine)

	if code != 0 || len(told) == 0 || !told[len(told)-1] {
		t.Fatalf("code %d, passes told %v; want the last pass told the key is cut off", code, told)
	}
}
