package claudecode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/detection"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
)

const proofTrierarch = "0.47.0"

// aProofClaude is a Claude Code whose program, when the guard proof runs it, leaves a mark and does nothing: no call reaches the guard.
func aProofClaude(t *testing.T) (*aProbedClaude, string, string) {
	t.Helper()
	folder := t.TempDir()
	program, mark := filepath.Join(folder, "claude"), filepath.Join(folder, "ran")
	if err := os.WriteFile(program, []byte("#!/bin/sh\ntouch '"+mark+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return aClaudeCode(), program, mark
}

func (c *aProbedClaude) provingDetector(program string, warnings *[]string) Detector {
	detector := c.detector()
	detector.Program = program
	detector.GuardProof = GuardProof{Program: "/opt/aeolus/aeolus-trierarch", Version: proofTrierarch}
	detector.Warn = func(message string) { *warnings = append(*warnings, message) }
	return detector
}

func TestAClaudeCodeWhoseGuardProofFailsIsDetectedWithoutProofAndTheCauseIsWarned(t *testing.T) {
	claude, program, _ := aProofClaude(t)
	var warnings []string

	found, ok := claude.provingDetector(program, &warnings).Detect(t.Context(), "2.1.293", nil, detectedNow)

	if !ok || found.GuardProof != "" {
		t.Fatalf("guard proof = %q, detected = %t, want no proof", found.GuardProof, ok)
	}
	if want := []string{"Claude Code 2.1.293 did not prove its guard: claude code did not make the proof's calls"}; !slices.Equal(warnings, want) {
		t.Fatalf("warnings = %q, want %q", warnings, want)
	}
	if !slices.Equal(modelIDs(found), allIDs) {
		t.Fatalf("models = %v, want %v whatever the proof", modelIDs(found), allIDs)
	}
}

func TestAProofOfTheSameClaudeCodeVersionByThisTrierarchIsKeptWithoutRunningItAgain(t *testing.T) {
	claude, program, mark := aProofClaude(t)
	var warnings []string
	previous := &detection.Harness{Version: "2.1.293", GuardProof: proofTrierarch}

	found, _ := claude.provingDetector(program, &warnings).Detect(t.Context(), "2.1.293", previous, detectedNow)

	if found.GuardProof != proofTrierarch {
		t.Fatalf("guard proof = %q, want %q kept", found.GuardProof, proofTrierarch)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("the proof ran again, want the kept proof")
	}
}

func TestAProofOfAnotherClaudeCodeVersionOrTrierarchIsRunAgain(t *testing.T) {
	for name, previous := range map[string]detection.Harness{
		"another Claude Code": {Version: "2.1.292", GuardProof: proofTrierarch},
		"another trierarch":   {Version: "2.1.293", GuardProof: "0.46.0"},
	} {
		t.Run(name, func(t *testing.T) {
			claude, program, mark := aProofClaude(t)
			var warnings []string

			found, _ := claude.provingDetector(program, &warnings).Detect(t.Context(), "2.1.293", &previous, detectedNow)

			if _, err := os.Stat(mark); err != nil || found.GuardProof != "" {
				t.Fatalf("guard proof = %q, ran %v, want the proof run again and failed", found.GuardProof, err)
			}
		})
	}
}

func TestClaudeCodeWithoutAGuardProofConfiguredIsDetectedWithoutOne(t *testing.T) {
	claude, program, mark := aProofClaude(t)
	detector := claude.detector()
	detector.Program = program

	found, _ := detector.Detect(t.Context(), "2.1.293", nil, detectedNow)

	if _, err := os.Stat(mark); err == nil || found.GuardProof != "" {
		t.Fatalf("guard proof = %q, ran %t, want no proof run", found.GuardProof, err == nil)
	}
}

func TestAStartDetectsClaudeCodeAgainOnlyWhenItsGuardProofIsOfAnotherTrierarch(t *testing.T) {
	for _, example := range []struct {
		name, program, proof string
		want                 bool
	}{
		{name: "no guard proof configured"},
		{name: "no proof, as when it failed", program: "/trierarch"},
		{name: "another trierarch's proof", program: "/trierarch", proof: "0.46.0", want: true},
		{name: "this trierarch's proof", program: "/trierarch", proof: proofTrierarch},
	} {
		t.Run(example.name, func(t *testing.T) {
			detector := Detector{GuardProof: GuardProof{Program: example.program, Version: proofTrierarch}}
			if got := detector.NeedsDetection(detection.Harness{GuardProof: example.proof}); got != example.want {
				t.Fatalf("NeedsDetection(proof %q) = %t, want %t", example.proof, got, example.want)
			}
		})
	}
}

func TestTheGuardVersionIsTheInstalledClaudeCodeOnlyWhileDetectionProvedItWithThisTrierarch(t *testing.T) {
	for _, example := range []struct {
		name, detected, proof, want string
	}{
		{name: "proven", detected: "2.1.293", proof: proofTrierarch, want: "2.1.293"},
		{name: "never proven", detected: "2.1.293"},
		{name: "proven by another trierarch", detected: "2.1.293", proof: "0.46.0"},
		{name: "another version installed since", detected: "2.1.292", proof: proofTrierarch},
	} {
		t.Run(example.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "detected.json")
			if err := (detection.File{Path: file}).Save(detection.Detected{"claude-code": {Version: example.detected, DetectedAt: detection.Timestamp(detectedNow), Options: map[string]config.Option{}, GuardProof: example.proof}}); err != nil {
				t.Fatal(err)
			}
			detector := aClaudeCode().detector()

			if got := detector.GuardVersion(context.Background(), file, proofTrierarch); got != example.want {
				t.Fatalf("GuardVersion = %q, want %q", got, example.want)
			}
		})
	}
}

func TestOnlyAClaudeCodeWhoseInstalledVersionIsProvenHasAGuardProof(t *testing.T) {
	for _, example := range []struct {
		name        string
		version     string
		isContainer bool
		want        bool
	}{
		{name: "proven on the host", version: "2.1.293", want: true},
		{name: "not proven on the host"},
		{name: "proven, in containers", version: "2.1.293", isContainer: true, want: true},
		{name: "not proven, in containers", isContainer: true},
	} {
		t.Run(example.name, func(t *testing.T) {
			harness, _, _ := aHarness(t)
			harness.GuardVersion = func(context.Context) string { return example.version }
			if example.isContainer {
				harness.Homes = t.TempDir()
				harness = harness.WithContainerGuard(t.TempDir())
			}

			if got := harness.HasGuardProof(); got != example.want {
				t.Fatalf("HasGuardProof = %t, want %t", got, example.want)
			}
		})
	}
}

// D10: a rule-bearing assignment already on this trierarch starts again, as after a Claude Code upgrade, only on a proof of the
// installed version; its passing self-check does not stand in for the proof.
func TestAHostSessionWhoseRulesCarryASetStartsAgainOnlyOnAProofOfTheInstalledClaudeCode(t *testing.T) {
	for _, example := range []struct {
		name, detected, proof string
		wantProblem           string
	}{
		{name: "proven", detected: "2.1.293", proof: proofTrierarch},
		{name: "no proof", detected: "2.1.293", wantProblem: "guard disabled: Claude Code version has no proof"},
		{name: "a proof of the version before the upgrade", detected: "2.1.292", proof: proofTrierarch, wantProblem: "guard disabled: Claude Code version has no proof"},
		{name: "a proof by another trierarch", detected: "2.1.293", proof: "0.46.0", wantProblem: "guard disabled: Claude Code version has no proof"},
	} {
		t.Run(example.name, func(t *testing.T) {
			harness, running := aGuardedHarness(t)
			file := filepath.Join(t.TempDir(), "detected.json")
			if err := (detection.File{Path: file}).Save(detection.Detected{"claude-code": {Version: example.detected, DetectedAt: detection.Timestamp(detectedNow), Options: map[string]config.Option{}, GuardProof: example.proof}}); err != nil {
				t.Fatal(err)
			}
			harness.GuardVersion = func(ctx context.Context) string {
				return aClaudeCode().detector().GuardVersion(ctx, file, proofTrierarch)
			}
			hookRan := false
			harness.RunHook = func(ctx context.Context, command string, call []byte) (string, int) {
				hookRan = true
				return refusingHook(ctx, command, call)
			}
			withKeptRules(t, harness, aRuleSet)
			entry := anEntry(t)
			entry.HasStarted = true

			if got := problemOf(t, harness, entry); got != example.wantProblem {
				t.Fatalf("GuardProblem = %q, want %q", got, example.wantProblem)
			}
			err := harness.Launch(entry, false, "launch-2")

			if example.wantProblem == "" {
				if err != nil || len(running.started) != 1 || !hookRan {
					t.Fatalf("Launch = %v, started %d, self-check ran %t, want it started after its self-check", err, len(running.started), hookRan)
				}
				return
			}
			var disabled *guard.DisabledError
			if !errors.As(err, &disabled) || disabled.Error() != example.wantProblem || len(running.started) != 0 {
				t.Fatalf("Launch = %v, started %d, want %q and nothing started", err, len(running.started), example.wantProblem)
			}
		})
	}
}

func TestAHostSessionWithoutARuleSetStartsWithoutAProof(t *testing.T) {
	harness, running := aGuardedHarness(t)
	harness.GuardVersion = func(context.Context) string { return "" }
	withKeptRules(t, harness, `{"shipId":"`+scout+`","settingsVersion":0,"sets":[]}`)
	entry := anEntry(t)

	if got := problemOf(t, harness, entry); got != "" {
		t.Fatalf("GuardProblem = %q, want none", got)
	}
	if err := harness.Launch(entry, true, "launch-1"); err != nil || len(running.started) != 1 {
		t.Fatalf("Launch = %v, started %d, want it started", err, len(running.started))
	}
}
