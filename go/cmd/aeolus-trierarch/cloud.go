package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/claudecode"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cli"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloud"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/timings"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trusted"
)

// cloudKeptVariable is set for the cloud process run keeps: run holds that process's standard input open, so the process learns
// that run is gone, however it went, when its standard input closes.
const cloudKeptVariable = "AEOLUS_TRIERARCH_CLOUD_KEPT"

// cloudStopWait is how long run waits for the cloud process to end by itself before it ends it.
const cloudStopWait = 10 * time.Second

// cloudProcess is the cloud trierarch's process as run keeps it.
type cloudProcess struct {
	command *exec.Cmd
	stdin   io.Closer
	exited  chan struct{}
}

func (p *cloudProcess) Exited() <-chan struct{} { return p.exited }

// Stop closes the process's standard input, which tells it to stop, and ends it when it has not ended in time.
func (p *cloudProcess) Stop() {
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(cloudStopWait):
		_ = p.command.Process.Kill()
		<-p.exited
	}
}

// startCloud starts `aeolus-trierarch cloud` as a process of its own, writing where run writes.
func startCloud(program string, environ []string) (cli.CloudProcess, error) {
	command := exec.Command(program, "cloud")
	command.Env = append(slices.Clone(environ), cloudKeptVariable+"=1")
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, err
	}
	process := &cloudProcess{command: command, stdin: stdin, exited: make(chan struct{})}
	go func() {
		_ = command.Wait()
		close(process.exited)
	}()
	return process, nil
}

// parentGoneOf is closed when run, which keeps this cloud process, is gone: its end closes the standard input it held open. None
// for any other command, and for the cloud command a person runs by hand.
func parentGoneOf(environ []string, words []string, stdin io.Reader) <-chan struct{} {
	if !slices.Equal(words, []string{"cloud"}) || !slices.Contains(environ, cloudKeptVariable+"=1") {
		return nil
	}
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, stdin)
		close(gone)
	}()
	return gone
}

// claudeProgram is the claude program of this computer's user, which reaches Claude Code cloud with their claude.ai login.
func claudeProgram(environ []string) cloudsession.Program {
	return cloudsession.Program{Name: "claude", Environ: environ}
}

// heldCloudTrusted is the trusted repositories the cloud process holds, made once and shared by the receiving loop that accepts
// a list and the passes that read it.
var (
	heldCloudTrusted     *trusted.File
	holdCloudTrustedOnce sync.Once
)

// cloudTrustedRepositories is the cloud trierarch's own list of trusted repositories and where it clones them: each clone is
// trusted when it is checked out for a start, not as the list arrives.
func cloudTrustedRepositories(at paths.Paths) *trusted.File {
	holdCloudTrustedOnce.Do(func() {
		heldCloudTrusted = &trusted.File{Path: at.Cloud.TrustedRepositories, ClonesRoot: at.Cloud.Repositories, TrustClones: func([]string) error { return nil }}
		heldCloudTrusted.Load()
	})
	return heldCloudTrusted
}

// trustedClone accepts the claude program's trust question for a clone, once: its file is written only when it does not hold it yet.
func trustedClone(home string) func(folder string) error {
	setup := claudecode.Of(home, environment()["CLAUDE_CONFIG_DIR"])
	return func(folder string) error {
		if setup.TrustedFolders()[folder] {
			return nil
		}
		return setup.Trust(folder)
	}
}

// newCloudPass is the cloud trierarch's pass on this computer: the fleet with its own crew token, Claude Code cloud through the
// claude program, and its own clones and state.
func newCloudPass(at paths.Paths, kept crew.File, configuration cloud.Configuration, configurationFile string, timed timings.Timings, environ []string) (func(ctx context.Context) error, error) {
	if kept.ShipID == "" {
		return nil, fmt.Errorf("the crew file at %s names no ship: run aeolus-trierarch init --cloud again", at.Cloud.CrewToken)
	}
	client := fleet.Client{URL: kept.FleetURL, CrewToken: kept.CrewToken}
	name, err := client.Name()
	if err != nil {
		return nil, fmt.Errorf("read the cloud trierarch's own ship: %w", err)
	}
	claude := claudeProgram(environ)
	version, err := claude.Version(context.Background())
	if err != nil {
		logLine("The claude program's version could not be read, so the report names none: " + err.Error())
	}
	ask := &trusted.Ask{Fleet: client, PluginShipID: kept.PluginShipID, Log: logLine}
	pass := &cloud.Pass{
		Fleet:             client,
		Sessions:          claude,
		Repositories:      cloud.Clones{File: cloudTrustedRepositories(at), Trust: trustedClone(at.Home), Environ: environ},
		Store:             cloud.StateFile{Path: at.Cloud.State},
		Self:              cloud.Self{ShipID: kept.ShipID, Name: name, FleetURL: kept.FleetURL},
		Configuration:     configuration,
		ConfigurationFile: configurationFile,
		Version:           cli.Version,
		ClaudeVersion:     version,
		Now:               time.Now,
		Log:               logLine,
		SignInInterval:    timed.CloudSignIn,
		RegisterWindow:    timed.CloudRegister,
		WakeWindow:        timed.CloudWake,
	}
	return func(ctx context.Context) error {
		ask.Once()
		return pass.Run(ctx)
	}, nil
}
