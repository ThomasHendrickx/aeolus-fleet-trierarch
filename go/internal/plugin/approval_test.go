package plugin

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// aRecordingScript is a plugin whose script records its arguments, one per line, and its stdin, then prints the output and exits with the code.
func aRecordingScript(t *testing.T, script string, output string, code int) (Plugin, func() ([]string, string)) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(t.TempDir(), "record")
	text := "#!/bin/sh\nprintf '%s\\n' \"$@\" > '" + record + ".args'\ncat > '" + record + ".stdin'\nprintf '%s' '" + output + "'\nexit " + string(rune('0'+code)) + "\n"
	if err := os.WriteFile(filepath.Join(root, "scripts", script), []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return Plugin{Root: root, Data: t.TempDir(), Crews: t.TempDir()}, func() ([]string, string) {
		args, _ := os.ReadFile(record + ".args")
		stdin, _ := os.ReadFile(record + ".stdin")
		return strings.Split(strings.TrimSuffix(string(args), "\n"), "\n"), string(stdin)
	}
}

func TestAnApprovalRequestIsAskedOfTheOwnerUnderItsOwnUUIDWithItsApprovalAndTheFixedOptions(t *testing.T) {
	p, recorded := aRecordingScript(t, "aeolus-ask.sh", "aeolus: question 3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47\n{\"messageId\":\"msg_01m6jyczpnpp5c0vxh54c966cx\"}\naeolus: asked question 3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47 (message msg_01m6jyczpnpp5c0vxh54c966cx)\n", 0)
	message, err := p.AskApproval(context.Background(), t.TempDir(), ApprovalQuestion{
		ID: "3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47", Title: "Approve: Run `ls` (ship scout)", Context: "Ship: scout\n", OwnerID: "shp_01m6jyczpnpp5c0vxh54c966cz", Approval: `{"requestId":"3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47"}`, Model: "claude-opus-5-5",
	})
	if err != nil || message != "msg_01m6jyczpnpp5c0vxh54c966cx" {
		t.Fatalf("AskApproval = %q, %v", message, err)
	}
	args, stdin := recorded()
	want := []string{
		"ask", "--id", "3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47",
		"--selector", `{"kind":"ship","shipId":"shp_01m6jyczpnpp5c0vxh54c966cz"}`,
		"--approval", `{"requestId":"3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47"}`,
		"--title", "Approve: Run `ls` (ship scout)", "--context-stdin",
		"--option", "Allow once", "This exact action, one time.",
		"--option", "Allow for this session", "This exact action, as often as the ship needs it, until it is released.",
		"--option", "Deny", "Nothing runs.",
		"--pick", "3", "Nothing runs without your yes.",
		"--model", "claude-opus-5-5",
	}
	if !slices.Equal(args, want) || stdin != "Ship: scout\n" {
		t.Fatalf("args = %q, stdin %q; want %q", args, stdin, want)
	}
}

func TestAnApprovalRequestTheFleetRefusedFails(t *testing.T) {
	p, _ := aRecordingScript(t, "aeolus-ask.sh", "aeolus: question 3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47\n", 1)
	if _, err := p.AskApproval(context.Background(), t.TempDir(), ApprovalQuestion{ID: "3f1c2a9e-7b4d-4e8a-9c1f-2d6b8e0a5c47"}); err == nil {
		t.Fatal("a refused ask did not fail")
	}
}

func TestApprovalAnswersAreReadAndFinishedThroughThePushScript(t *testing.T) {
	p, recorded := aRecordingScript(t, "aeolus-push.sh", "{}", 0)
	if _, err := p.ApprovalReply(context.Background(), t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if args, _ := recorded(); !slices.Equal(args, []string{"approval-receive"}) {
		t.Fatalf("receive args = %q", args)
	}
	if err := p.FinishApprovalReply(context.Background(), t.TempDir(), "dlv_01m6jyczpnpp5c0vxh54c966cw", true); err != nil {
		t.Fatal(err)
	}
	if args, _ := recorded(); !slices.Equal(args, []string{"approval-finish", "dlv_01m6jyczpnpp5c0vxh54c966cw", "take"}) {
		t.Fatalf("finish args = %q", args)
	}
}

func TestALineIsToldThroughThePushScriptWhileTheTurnIsIdle(t *testing.T) {
	line := "Your owner allowed once: Run `ls`. Retry this exact action."
	p, recorded := aRecordingScript(t, "aeolus-push.sh", line+"\n", 0)
	told, ok := p.TellLine(t.TempDir(), line)
	if !ok || told != line {
		t.Fatalf("TellLine = %q, %v", told, ok)
	}
	if args, stdin := recorded(); !slices.Equal(args, []string{"tell"}) || stdin != line {
		t.Fatalf("args = %q, stdin %q", args, stdin)
	}
}

func TestNoLineIsToldWhileTheTurnIsBusy(t *testing.T) {
	p, _ := aRecordingScript(t, "aeolus-push.sh", "", 1)
	if _, ok := p.TellLine(t.TempDir(), "Your owner denied: Run `ls`."); ok {
		t.Fatal("told a busy turn")
	}
}
