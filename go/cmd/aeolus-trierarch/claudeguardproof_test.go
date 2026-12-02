package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/claudecode"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cli"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/detection"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/modelproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
)

// claudeGuardProofOf is the Claude Code guard proof detection runs with the configuration.
func claudeGuardProofOf(t *testing.T, configuration config.Configuration) (claudecode.GuardProof, paths.Paths) {
	t.Helper()
	folder := t.TempDir()
	at := paths.Of(folder, "")
	detector, ok := detectionOf(at, nil, folder, filepath.Join(folder, "aeolus-trierarch"), func(string) {}, configuration).Detectors["claude-code"].(claudecode.Detector)
	if !ok {
		t.Fatal("claude-code is detected by no claudecode.Detector")
	}
	return detector.GuardProof, at
}

func TestInContainersClaudeCodeProvesItsGuardInTheSessionImageOfItsVersionKeptForThatImage(t *testing.T) {
	configuration := config.Configuration{ShipsRoot: "/srv/ships", Runtime: &config.Runtime{Kind: "container", Binary: "podman", Memory: "2g", Cpus: 2}}

	proof, _ := claudeGuardProofOf(t, configuration)

	if want := "ghcr.io/thomashendrickx/aeolus-session:" + cli.Version; proof.Version != want || proof.InContainer == nil || proof.Ships != "/srv/ships" {
		t.Fatalf("proof kept for %q in the place of ships %q, in a container %t, want %q in /srv/ships, in a container", proof.Version, proof.Ships, proof.InContainer != nil, want)
	}
}

func TestOnTheHostClaudeCodeProvesItsGuardWithTheInstalledProgramKeptForTheTrierarchsVersion(t *testing.T) {
	proof, _ := claudeGuardProofOf(t, config.Configuration{})

	if proof.Version != cli.Version || proof.InContainer != nil {
		t.Fatalf("proof kept for %q, in a container %t, want %q on the host", proof.Version, proof.InContainer != nil, cli.Version)
	}
}

func TestInContainersClaudeCodeIsReportedGuardedOnlyOnAProofKeptForTheSessionImage(t *testing.T) {
	for _, example := range []struct {
		name, proof string
		want        bool
	}{
		{name: "proven in the session image", proof: "ghcr.io/thomashendrickx/aeolus-session:" + cli.Version, want: true},
		{name: "proven on the host only", proof: cli.Version},
		{name: "not proven"},
	} {
		t.Run(example.name, func(t *testing.T) {
			folder := t.TempDir()
			at := paths.Of(folder, "")
			withClaudeGuardProof(t, at, example.proof)
			configuration := config.Configuration{
				Runtime:   &config.Runtime{Kind: "container", Binary: "podman", Memory: "2g", Cpus: 2},
				Harnesses: map[string]config.Harness{"claude-code": {Options: map[string]config.Option{}}},
			}
			wired, _, err := harnessesOf(configuration, at, map[string]string{}, folder, "/usr/local/bin/aeolus-trierarch", hookingSessions{&startedSessions{}}, modelproxy.Runtime{Folder: at.Proxy}, &offers{configured: configuration})
			if err != nil {
				t.Fatal(err)
			}
			harness, ok := wired["claude-code"].(claudecode.Harness)
			if !ok {
				t.Fatalf("claude-code is wired as %T", wired["claude-code"])
			}

			if got := harness.HasGuardProof(); got != example.want {
				t.Fatalf("HasGuardProof = %t, want %t", got, example.want)
			}
		})
	}
}

// withClaudeGuardProof is detection's proof of the installed Claude Code, kept for what it names, the installed Claude Code a program
// on PATH that says its version.
func withClaudeGuardProof(t *testing.T, at paths.Paths, proof string) {
	t.Helper()
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "claude"), []byte("#!/bin/sh\necho '2.1.293 (Claude Code)'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", folder+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := (detection.File{Path: at.Detected}).Save(detection.Detected{"claude-code": {Version: "2.1.293", GuardProof: proof, DetectedAt: detection.Timestamp(time.Now()), Options: map[string]config.Option{}}}); err != nil {
		t.Fatal(err)
	}
}

// containerProof is what a Claude Code guard proof in containers is kept for.
var containerProof = claudeGuardProofFor(&config.Runtime{Kind: "container"})
