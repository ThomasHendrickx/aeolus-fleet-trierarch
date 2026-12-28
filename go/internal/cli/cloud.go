package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloud"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/receiving"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/style"
)

// CloudProcess is the cloud trierarch's process, as run keeps it.
type CloudProcess interface {
	// Exited is closed once the process ended.
	Exited() <-chan struct{}
	// Stop tells the process to stop and waits until it ended.
	Stop()
}

// cloudKeeper starts the cloud trierarch's process once its folder holds a crew token, and starts it again when it ended
// (docs/trierarch.md, "Claude Code cloud"). The two trierarchs share the service and nothing else, so a fault in one does not
// stop the other.
type cloudKeeper struct {
	at      paths.Paths
	machine Machine
	process CloudProcess
}

// keep is called before each pass of run.
func (k *cloudKeeper) keep() {
	if k.machine.StartCloud == nil {
		return
	}
	if k.process != nil {
		select {
		case <-k.process.Exited():
			k.machine.Log("The cloud trierarch's process ended; it is started again")
			k.process = nil
		default:
			return
		}
	}
	if _, err := os.Stat(k.at.Cloud.CrewToken); err != nil {
		return
	}
	process, err := k.machine.StartCloud()
	if err != nil {
		k.machine.Log("The cloud trierarch's process could not be started: " + err.Error())
		return
	}
	k.machine.Log("The cloud trierarch's process is started")
	k.process = process
}

func (k *cloudKeeper) stop() {
	if k.process != nil {
		k.process.Stop()
		k.process = nil
	}
}

// runCloudAlone is what the service runs on a computer without a trierarch of its own: it says its pid and version in
// running.json, and keeps the cloud trierarch's process until it is stopped.
func runCloudAlone(at paths.Paths, machine Machine) (answer, error) {
	if err := os.MkdirAll(at.Home, 0o700); err != nil {
		return answer{}, err
	}
	// It reports nothing itself, so nothing of its own is pending.
	if err := writeRunning(at.Running, Running{PID: machine.PID, Version: Version, FirstReportAccepted: true}); err != nil {
		return answer{}, err
	}
	machine.Log(fmt.Sprintf("aeolus-trierarch %s runs as pid %d, for the cloud trierarch alone", Version, machine.PID))
	after := machine.After
	if after == nil {
		after = time.After
	}
	cloudProcess := cloudKeeper{at: at, machine: machine}
	for {
		cloudProcess.keep()
		select {
		case <-machine.Stop:
			cloudProcess.stop()
			return answer{data: map[string]bool{"stopped": true}, text: "aeolus-trierarch stopped."}, nil
		case <-after(machine.PassEvery):
		}
	}
}

// readCloudCrew reads the cloud trierarch's crew file, and says to run init --cloud when there is none.
func readCloudCrew(at paths.Paths) (crew.File, error) {
	if _, err := os.Stat(at.Cloud.CrewToken); err != nil {
		return crew.File{}, fmt.Errorf("no crew token at %s: run aeolus-trierarch init --cloud first", at.Cloud.CrewToken)
	}
	return crew.Read(at.Cloud.CrewToken)
}

// holdCloud takes the cloud trierarch's folder for this process alone, for as long as it runs: two processes on one state would
// each start a session for the same request. The lock goes with the process however it ends. It answers how to let go.
func holdCloud(at paths.Paths) (func(), error) {
	lock, err := os.OpenFile(at.Cloud.RunningLock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", at.Cloud.RunningLock, err)
	}
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return func() { lock.Close() }, nil
	}
	lock.Close()
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, fmt.Errorf("lock %s: %w", at.Cloud.RunningLock, err)
	}
	if running, isRead := readRunning(at.Cloud.Running); isRead {
		return nil, fmt.Errorf("the cloud trierarch runs already, as pid %d: one process crews its ships", running.PID)
	}
	return nil, errors.New("the cloud trierarch runs already: one process crews its ships")
}

// cloudRun is the cloud trierarch's process, the only one on its folder: once the fleet's core is one it runs against, it says
// its pid and version in cloud/running.json, receives for its own ship (the trusted repositories, a ping), and runs a pass
// every interval until it is stopped or the process that keeps it is gone. A failed pass is logged once per reason and the
// loop goes on.
func cloudRun(at paths.Paths, machine Machine) (answer, error) {
	kept, err := readCloudCrew(at)
	if err != nil {
		return answer{}, err
	}
	configuration, err := cloud.LoadConfiguration(at.Cloud.Config)
	if err != nil {
		return answer{}, err
	}
	configurationFile, err := os.ReadFile(at.Cloud.Config)
	if err != nil {
		return answer{}, err
	}
	if refusal := machine.CoreVersionRefusal(kept.FleetURL); refusal != "" {
		return answer{}, errors.New(refusal)
	}
	letGo, err := holdCloud(at)
	if err != nil {
		return answer{}, err
	}
	defer letGo()
	if err := writeRunning(at.Cloud.Running, Running{PID: machine.PID, Version: Version}); err != nil {
		return answer{}, err
	}
	machine.Log(fmt.Sprintf("aeolus-trierarch cloud %s runs as pid %d", Version, machine.PID))
	pass, err := machine.NewCloudPass(at, kept, configuration, string(configurationFile))
	if err != nil {
		return answer{}, err
	}
	stopped, done := context.WithCancel(context.Background())
	defer done()
	received := make(chan struct{})
	go func() {
		defer close(received)
		if machine.OwnShip == nil {
			return
		}
		loop := receiving.Loop{Ship: machine.OwnShip(kept), Log: machine.Log, Interval: machine.PassEvery, KeyWaitMax: KeyWaitMax, Pause: pause, PluginShipID: kept.PluginShipID}
		if machine.CloudTrusted != nil {
			loop.Trusted = machine.CloudTrusted(at)
		}
		loop.Run(stopped)
	}()
	after := machine.After
	if after == nil {
		after = time.After
	}
	failure := ""
	for {
		switch err := pass(stopped); {
		case err != nil && err.Error() != failure:
			failure = err.Error()
			machine.Log("the cloud pass failed: " + failure)
		case err == nil && failure != "":
			failure = ""
			machine.Log("the cloud pass succeeds again")
		}
		select {
		case <-machine.Stop:
		case <-machine.ParentGone:
		case <-after(machine.PassEvery):
			continue
		}
		// The stop ends a receive the fleet still holds at once.
		done()
		<-received
		return answer{data: map[string]bool{"stopped": true}, text: "aeolus-trierarch cloud stopped."}, nil
	}
}

// flagsACloudTrierarchDoesNotUse are the flags of the setup line that set a computer's own trierarch up only.
var flagsACloudTrierarchDoesNotUse = []string{"--harnesses", "--unattended", "--max-running", "--repositories", "--repositories-in", "--no-repositories", "--clone-into", "--no-folders"}

// cloudInit is `init --cloud`, the setup of a cloud trierarch from the setup line of a machine of its own (docs/trierarch.md,
// "Claude Code cloud"): it registers that ship and keeps its crew token, never the secret, in cloud/, writes its
// configuration, trusts the folder of its clones for the claude program, and installs the service on a computer that has none. Run again with the same line, it registers nothing and
// keeps the configuration. It changes nothing of the computer's own trierarch.
func cloudInit(at paths.Paths, machine Machine, command parsed, secret string) (answer, error) {
	fleetURL, shipID, err := askedCrew(Flags{FleetURL: command.values["--fleet-url"], ShipID: command.values["--ship-id"], Secret: secret})
	if err != nil {
		return answer{}, err
	}
	ships := 0
	if text, isGiven := command.values["--max-ships"]; isGiven {
		if ships, err = strconv.Atoi(strings.TrimSpace(text)); err != nil || ships < 1 {
			return answer{}, errors.New("--max-ships is a whole number of at least 1")
		}
	}
	if own, err := crew.Read(at.CrewToken); err == nil && own.ShipID == shipID {
		return answer{}, fmt.Errorf("%s is the trierarch of this computer itself: a cloud trierarch is a ship of its own, so ask the trierarch plugin for a new machine and run its setup line with --cloud", shipID)
	}
	pluginShipID := strings.TrimSpace(command.values["--plugin-ship-id"])
	said := []string{}
	isRegistered := false
	if kept, err := crew.Read(at.Cloud.CrewToken); err == nil {
		isHeld, err := machine.IsLeaseHeld(kept.FleetURL, kept.CrewToken)
		if err != nil {
			return answer{}, fmt.Errorf("the fleet at %s did not say whether the cloud trierarch set up here still holds its lease: %w", kept.FleetURL, err)
		}
		if isHeld && (kept.ShipID != shipID || kept.FleetURL != fleetURL) {
			return answer{}, fmt.Errorf("a cloud trierarch is set up here already, %s of %s, and it holds its lease: release it in the console before another one is set up here", kept.ShipID, kept.FleetURL)
		}
		if isHeld {
			isRegistered = true
			if pluginShipID != "" && pluginShipID != kept.PluginShipID {
				kept.PluginShipID = pluginShipID
				if err := crew.Write(at.Cloud.CrewToken, kept); err != nil {
					return answer{}, err
				}
			}
			said = append(said, fmt.Sprintf("%s is the cloud trierarch here already and holds its lease: nothing is registered again.", shipID))
		}
	}
	if !isRegistered {
		crewToken, err := machine.Register(fleetURL, shipID, secret)
		if err != nil {
			return answer{}, err
		}
		if err := crew.Write(at.Cloud.CrewToken, crew.File{FleetURL: fleetURL, ShipID: shipID, PluginShipID: pluginShipID, CrewToken: crewToken}); err != nil {
			return answer{}, crewTokenNotSaved(err)
		}
		said = append(said, fmt.Sprintf("Registered %s as the cloud trierarch of %s. Its crew token is in %s.", shipID, fleetURL, at.Cloud.CrewToken))
	}
	configuration := cloud.InitialConfiguration()
	if _, err := os.Stat(at.Cloud.Config); err == nil {
		if configuration, err = cloud.LoadConfiguration(at.Cloud.Config); err != nil {
			return answer{}, err
		}
		if ships == 0 || ships == configuration.Caps.Ships {
			said = append(said, fmt.Sprintf("Kept the configuration at %s: %s.", at.Cloud.Config, describeCloudConfiguration(configuration)))
			ships = 0
		}
	} else if ships == 0 {
		ships = configuration.Caps.Ships
	}
	if ships > 0 {
		configuration.Caps.Ships = ships
		if err := cloud.WriteConfiguration(at.Cloud.Config, configuration); err != nil {
			return answer{}, err
		}
		said = append(said, fmt.Sprintf("Wrote the configuration at %s: %s.", at.Cloud.Config, describeCloudConfiguration(configuration)))
	}
	// The claude program starts a cloud session from a clone in this folder, and stops to ask in a folder it does not trust.
	if err := machine.ClaudeCode(machine.HomeDirectory, variable(machine.Environ, "CLAUDE_CONFIG_DIR")).Trust(at.Cloud.Repositories); err != nil {
		return answer{}, fmt.Errorf("trust %s for the claude program: %w", at.Cloud.Repositories, err)
	}
	said = append(said, fmt.Sprintf("The claude program trusts %s, where the cloud trierarch keeps its clones: a start there asks no trust question.", at.Cloud.Repositories))
	if machine.CloudSignedIn != nil {
		if isSignedIn, err := machine.CloudSignedIn(); err == nil && isSignedIn {
			said = append(said, "The claude program is signed in to claude.ai.")
		} else {
			said = append(said, "The claude program is not signed in to claude.ai: until it is, the cloud trierarch offers nothing. Sign in with claude, then /login.")
		}
	}
	manager := machine.Service(at)
	status, err := manager.Status()
	if err != nil {
		return answer{}, err
	}
	switch {
	case status.IsInstalled && status.IsRunning:
		said = append(said, "The service runs already: it starts the cloud trierarch within a few seconds.")
	case command.values["--service"] == "no":
		said = append(said, "The service is not started, as --service no says: aeolus-trierarch install starts it, and it then runs the cloud trierarch.")
	default:
		if err := manager.Install(); err != nil {
			return answer{}, err
		}
		line := fmt.Sprintf("Installed the service (%s): it runs the cloud trierarch.", status.File)
		if !hasSaidItsVersion(manager, at.Running, machine.Sleep) {
			line += " " + notSaidYet
		}
		said = append(said, line)
	}
	said = append(said, "A cloud session starts in a cloud environment a person makes once on claude.ai: the aeolus-fleet plugin's README says what it needs, under \"Cloud sessions\".")
	unused := slices.DeleteFunc(slices.Clone(flagsACloudTrierarchDoesNotUse), func(flag string) bool {
		_, hasValue := command.values[flag]
		return !hasValue && !command.switches[flag]
	})
	if len(command.folders) > 0 {
		unused = append(unused, "--folder")
	}
	if len(unused) > 0 {
		said = append(said, fmt.Sprintf("Not used by a cloud trierarch: %s.", strings.Join(unused, ", ")))
	}
	return answer{data: map[string]any{"fleetUrl": fleetURL, "shipId": shipID, "config": at.Cloud.Config, "said": said}, text: strings.Join(said, "\n")}, nil
}

// describeCloudConfiguration says the cloud trierarch's configuration in a few words.
func describeCloudConfiguration(configuration cloud.Configuration) string {
	enabled := "enabled"
	if !configuration.Enabled {
		enabled = "switched off"
	}
	environment := "the default cloud environment of its claude.ai login"
	if configuration.Environment != "" {
		environment = "cloud environment " + configuration.Environment
	}
	ships := "ships"
	if configuration.Caps.Ships == 1 {
		ships = "ship"
	}
	return fmt.Sprintf("%s, %d %s, %s", enabled, configuration.Caps.Ships, ships, environment)
}

// CloudStatus is how the cloud trierarch of this computer's user stands, from what is on the computer.
type CloudStatus struct {
	Process   CloudProcessStatus `json:"process"`
	Fleet     StatusFleet        `json:"fleet"`
	IsEnabled bool               `json:"isEnabled"`
	// Ships is how many cloud ships it holds, of how many it may.
	Caps  StatusCap         `json:"caps"`
	Ships []CloudShipStatus `json:"ships"`
}

// CloudProcessStatus is the cloud trierarch's process: whether it runs, and as what its cloud/running.json says.
type CloudProcessStatus struct {
	IsRunning bool   `json:"isRunning"`
	PID       int    `json:"pid,omitempty"`
	Version   string `json:"version,omitempty"`
}

// CloudShipStatus is a cloud ship: its status, and its session on claude.ai once known.
type CloudShipStatus struct {
	ShipID      string `json:"shipId"`
	Name        string `json:"name,omitempty"`
	Status      string `json:"status"`
	Since       string `json:"since"`
	SessionLink string `json:"sessionLink,omitempty"`
}

// cloudStatus reads how the cloud trierarch stands; none on a computer without one.
func cloudStatus(at paths.Paths, machine Machine) (*CloudStatus, error) {
	if _, err := os.Stat(at.Cloud.CrewToken); err != nil {
		return nil, nil
	}
	kept, err := crew.Read(at.Cloud.CrewToken)
	if err != nil {
		return nil, err
	}
	configuration, err := cloud.LoadConfiguration(at.Cloud.Config)
	if err != nil {
		return nil, err
	}
	saved, err := cloud.StateFile{Path: at.Cloud.State}.Load()
	if err != nil {
		return nil, err
	}
	lease := "valid"
	if isHeld, err := machine.IsLeaseHeld(kept.FleetURL, kept.CrewToken); err != nil {
		lease = "unreachable"
	} else if !isHeld {
		lease = "ended"
	}
	status := &CloudStatus{
		Fleet:     StatusFleet{URL: kept.FleetURL, ShipID: kept.ShipID, Lease: lease},
		IsEnabled: configuration.Enabled,
		Caps:      StatusCap{Used: len(saved.Entries), Cap: configuration.Caps.Ships},
		Ships:     []CloudShipStatus{},
	}
	if running, isRead := readRunning(at.Cloud.Running); isRead && machine.StartedAt != nil && machine.StartedAt(running.PID) != "" {
		status.Process = CloudProcessStatus{IsRunning: true, PID: running.PID, Version: running.Version}
	}
	for _, entry := range saved.Entries {
		status.Ships = append(status.Ships, CloudShipStatus{ShipID: entry.ShipID, Name: entry.ShipName, Status: entry.Status, Since: entry.Since, SessionLink: entry.SessionLink})
	}
	slices.SortFunc(status.Ships, func(a, b CloudShipStatus) int { return strings.Compare(a.ShipID, b.ShipID) })
	return status, nil
}

// describeCloud says the cloud trierarch's process, its fleet, and each cloud ship with its session's link.
func describeCloud(status *CloudStatus, look style.Style) []string {
	if status == nil {
		return nil
	}
	line := func(label string, text string) string { return look.Tone(style.Strong, label+":") + " " + text }
	process := look.Tone(style.Bad, "does not run")
	if status.Process.IsRunning {
		process = look.Tone(style.Good, fmt.Sprintf("runs as pid %d", status.Process.PID))
		if status.Process.Version != "" && status.Process.Version != Version {
			process += look.Tone(style.Busy, fmt.Sprintf(" on %s: restart the service to run the installed one (%s)", status.Process.Version, restart))
		}
	}
	if !status.IsEnabled {
		process += ", " + look.Tone(style.Busy, "switched off in its configuration")
	}
	lines := []string{
		line("Claude Code cloud", fmt.Sprintf("%s, %d of %d ships", process, status.Caps.Used, status.Caps.Cap)),
		line("Cloud fleet", describeFleet(status.Fleet, look)),
	}
	for _, ship := range status.Ships {
		name := ship.ShipID
		if ship.Name != "" {
			name = fmt.Sprintf("%s (%s)", ship.Name, ship.ShipID)
		}
		session := ship.SessionLink
		if session == "" {
			session = "its session is not known yet"
		}
		lines = append(lines, line("Cloud ship", fmt.Sprintf("%s: %s, %s", name, look.Tone(style.OfState(ship.Status), ship.Status), session)))
	}
	return lines
}

// cloudAloneStatus is status on a computer without a trierarch of its own: the version, the service and the cloud trierarch.
func cloudAloneStatus(at paths.Paths, machine Machine, look style.Style) (answer, error) {
	manager, err := machine.Service(at).Status()
	if err != nil {
		return answer{}, err
	}
	report := StatusReport{Version: Version, Service: manager}
	if running, isRead := readRunning(at.Running); manager.IsRunning && isRead && running.PID == manager.PID {
		report.RunningVersion = running.Version
	}
	if report.Cloud, err = cloudStatus(at, machine); err != nil {
		return answer{}, err
	}
	line := func(label string, text string) string { return look.Tone(style.Strong, label+":") + " " + text }
	lines := []string{
		line("Version", describeVersion(report, look)),
		line("Service", describeService(report.Service, "", "", look)),
	}
	data := map[string]any{"version": report.Version, "service": report.Service, "cloud": report.Cloud}
	if report.RunningVersion != "" {
		data["runningVersion"] = report.RunningVersion
	}
	return answer{data: data, text: strings.Join(append(lines, describeCloud(report.Cloud, look)...), "\n")}, nil
}

// cloudListed are the cloud ships as list says them: none on a computer without a cloud trierarch.
func cloudListed(at paths.Paths) ([]Listed, error) {
	if _, err := os.Stat(at.Cloud.CrewToken); err != nil {
		return nil, nil
	}
	saved, err := cloud.StateFile{Path: at.Cloud.State}.Load()
	if err != nil {
		return nil, err
	}
	listed := []Listed{}
	for _, entry := range saved.Entries {
		workspace := "repositories " + entry.Repository
		if entry.Ref != "" {
			workspace += " at " + entry.Ref
		}
		listed = append(listed, Listed{ShipID: entry.ShipID, State: entry.Status, Harness: cloud.Harness, Workspace: workspace, Since: entry.Since, Restarts: len(entry.NewCrews), Session: entry.SessionLink})
	}
	return listed, nil
}
