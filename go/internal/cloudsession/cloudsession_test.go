package cloudsession

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// standIn writes a claude program that records each run (its words, its folder, its environment and its standard input) under
// the folder it answers, then runs the script given.
func standIn(t *testing.T, script string) (program string, record string) {
	t.Helper()
	folder := t.TempDir()
	record = filepath.Join(folder, "record")
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(folder, "claude")
	text := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > '" + record + "/words'\n" +
		"pwd > '" + record + "/folder'\n" +
		"env > '" + record + "/environment'\n" +
		"cat > '" + record + "/input'\n" +
		script + "\n"
	if err := os.WriteFile(program, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, record
}

func recorded(t *testing.T, record string, name string) string {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(record, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

func wordsOf(t *testing.T, record string) []string {
	t.Helper()
	return strings.Split(strings.TrimRight(recorded(t, record, "words"), "\n"), "\n")
}

func TestSignedIn(t *testing.T) {
	cases := []struct {
		name   string
		script string
		want   bool
	}{
		{"is signed in with a claude.ai login", `echo '{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}'`, true},
		{"is not signed in to claude.ai on a long-lived token", `echo '{"loggedIn":true,"authMethod":"oauth_token"}'`, false},
		{"is not signed in to claude.ai on an API key", `echo '{"loggedIn":true,"authMethod":"api_key"}'`, false},
		{"is not signed in when the program says logged out", `echo '{"loggedIn":false,"authMethod":"none"}'; exit 1`, false},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			program, record := standIn(t, each.script)
			got, err := Program{Name: program}.SignedIn(context.Background())
			if err != nil {
				t.Fatalf("SignedIn() failed: %v", err)
			}
			if got != each.want {
				t.Errorf("SignedIn() = %v, want %v", got, each.want)
			}
			if words := wordsOf(t, record); strings.Join(words, " ") != "auth status --json" {
				t.Errorf("SignedIn() ran claude %v, want auth status --json", words)
			}
		})
	}
}

func TestSignedInFailsWhenTheProgramAnswersNoStatus(t *testing.T) {
	program, _ := standIn(t, `echo 'command not understood' >&2; exit 2`)
	if _, err := (Program{Name: program}).SignedIn(context.Background()); err == nil {
		t.Error("SignedIn() answered without a status, want an error")
	}
}

func TestSignedInFailsWithoutTheProgram(t *testing.T) {
	if _, err := (Program{Name: filepath.Join(t.TempDir(), "no-claude")}).SignedIn(context.Background()); err == nil {
		t.Error("SignedIn() answered without a claude program, want an error")
	}
}

func TestVersionIsTheClaudeProgramsOwn(t *testing.T) {
	program, record := standIn(t, `echo '2.1.358 (Claude Code)'`)
	got, err := Program{Name: program}.Version(context.Background())
	if err != nil {
		t.Fatalf("Version() failed: %v", err)
	}
	if got != "2.1.358" {
		t.Errorf("Version() = %q, want 2.1.358", got)
	}
	if words := wordsOf(t, record); strings.Join(words, " ") != "--version" {
		t.Errorf("Version() ran claude %v, want --version", words)
	}
}

const firstMessage = "/aeolus-fleet:crew https://fleet.example shp_01m473j7hp3x6gha0gzs1mnf88 secret-not-real-7f3a --wake-by trierarch\n\nReview the open pull requests."

func TestStartGivesTheFirstMessageOnStandardInputInTheRepositorysFolder(t *testing.T) {
	program, record := standIn(t, `echo 'Created cloud session.'; echo 'Session ID: session_01HJKLMNOPQRSTUVWXYZ'; echo 'View: https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ?from=cli&m=0'`)
	folder := t.TempDir()
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: folder, Message: firstMessage})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if got := recorded(t, record, "input"); got != firstMessage {
		t.Errorf("Start() gave standard input %q, want the first message %q", got, firstMessage)
	}
	if words := wordsOf(t, record); strings.Join(words, " ") != "--cloud" {
		t.Errorf("Start() ran claude %v, want --cloud", words)
	}
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(recorded(t, record, "folder")); got != resolved {
		t.Errorf("Start() ran in %s, want the repository's folder %s", got, resolved)
	}
	want := Session{ID: "session_01HJKLMNOPQRSTUVWXYZ", Link: "https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ"}
	if session != want {
		t.Errorf("Start() = %+v, want %+v", session, want)
	}
}

// Scenario 2: the secret is on no command line, in no file and in no log line.
func TestStartKeepsTheSecretOffTheCommandLineAndOutOfTheEnvironment(t *testing.T) {
	program, record := standIn(t, `echo started`)
	if _, err := (Program{Name: program}).Start(context.Background(), Start{Folder: t.TempDir(), Environment: "aeolus", Message: firstMessage, Secret: "secret-not-real-7f3a"}); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	for _, name := range []string{"words", "environment"} {
		if strings.Contains(recorded(t, record, name), "secret-not-real-7f3a") {
			t.Errorf("Start() put the secret in the program's %s", name)
		}
	}
}

func TestStartNamesTheCloudEnvironmentWhenOneIsConfigured(t *testing.T) {
	program, record := standIn(t, `echo started`)
	if _, err := (Program{Name: program}).Start(context.Background(), Start{Folder: t.TempDir(), Environment: "aeolus-ships", Message: firstMessage}); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if words := wordsOf(t, record); strings.Join(words, " ") != "--cloud --environment aeolus-ships" {
		t.Errorf("Start() ran claude %v, want --cloud --environment aeolus-ships", words)
	}
}

func TestStartAnswersNoSessionIDWhenTheProgramSaysNone(t *testing.T) {
	program, _ := standIn(t, `echo 'The task runs in the cloud.'`)
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: firstMessage})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if session != (Session{}) {
		t.Errorf("Start() = %+v, want no session id and no link", session)
	}
}

func TestStartRefusedAnswersTheProgramsLastLine(t *testing.T) {
	program, _ := standIn(t, `echo 'Checking the repository...' >&2; echo 'Error: You have reached your cloud session limit.' >&2; exit 1`)
	_, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: firstMessage})
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("Start() = %v, want a refusal", err)
	}
	if refusal.Reason != "Error: You have reached your cloud session limit." {
		t.Errorf("Start() refused with %q, want the program's last line", refusal.Reason)
	}
}

func TestStartRefusedMasksTheSecretInTheProgramsLastLine(t *testing.T) {
	program, record := standIn(t, "echo placeholder")
	// A program that repeats the line it was given in its refusal.
	script := "#!/bin/sh\ncat > '" + record + "/input'\necho \"Error: could not take: $(head -n 1 '" + record + "/input')\" >&2\nexit 1\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: firstMessage, Secret: "secret-not-real-7f3a"})
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("Start() = %v, want a refusal", err)
	}
	if strings.Contains(refusal.Reason, "secret-not-real-7f3a") || strings.Contains(err.Error(), "secret-not-real-7f3a") {
		t.Errorf("Start() refused with %q, which holds the secret", refusal.Reason)
	}
	if want := "Error: could not take: /aeolus-fleet:crew https://fleet.example shp_01m473j7hp3x6gha0gzs1mnf88 [masked: the starting secret] --wake-by trierarch"; refusal.Reason != want {
		t.Errorf("Start() refused with %q, want %q", refusal.Reason, want)
	}
}

func TestStartEndsAProgramThatDoesNotAnswerInTime(t *testing.T) {
	program, _ := standIn(t, `sleep 30`)
	started := time.Now()
	_, err := Program{Name: program, Timeout: 200 * time.Millisecond}.Start(context.Background(), Start{Folder: t.TempDir(), Message: firstMessage})
	if err == nil {
		t.Fatal("Start() answered for a program that never ended, want an error")
	}
	var refusal *Refusal
	if errors.As(err, &refusal) {
		t.Errorf("Start() = a refusal %q for a program that did not answer, want a failure: no one knows whether a session started", refusal.Reason)
	}
	if time.Since(started) > 10*time.Second {
		t.Errorf("Start() took %s, want it ended at its timeout", time.Since(started))
	}
}

func TestSendPutsTheLineIntoTheSessionFromStandardInput(t *testing.T) {
	program, record := standIn(t, `echo '{"ok":true,"session_id":"session_01HJKLMNOPQRSTUVWXYZ","url":"https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ?from=cli&m=0"}'`)
	line := "aeolus: a message waits for scout-1. The plugin hands it into this turn. If none came in, end your turn."
	session, err := Program{Name: program}.Send(context.Background(), "cse_01HJKLMNOPQRSTUVWXYZ", line)
	if err != nil {
		t.Fatalf("Send() failed: %v", err)
	}
	if got := recorded(t, record, "input"); got != line {
		t.Errorf("Send() gave standard input %q, want the line %q", got, line)
	}
	if words := wordsOf(t, record); strings.Join(words, " ") != "-p --cloud cse_01HJKLMNOPQRSTUVWXYZ --output-format json" {
		t.Errorf("Send() ran claude %v, want -p --cloud cse_01HJKLMNOPQRSTUVWXYZ --output-format json", words)
	}
	want := Session{ID: "session_01HJKLMNOPQRSTUVWXYZ", Link: "https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ"}
	if session != want {
		t.Errorf("Send() = %+v, want %+v", session, want)
	}
}

func TestSendRefusedAnswersTheProgramsLastLine(t *testing.T) {
	program, _ := standIn(t, `echo 'Error: session not found' >&2; exit 1`)
	_, err := Program{Name: program}.Send(context.Background(), "cse_01HJKLMNOPQRSTUVWXYZ", "aeolus: scout-1 is released and this session no longer crews it. Stop here.")
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("Send() = %v, want a refusal", err)
	}
	if refusal.Reason != "Error: session not found" {
		t.Errorf("Send() refused with %q, want the program's last line", refusal.Reason)
	}
}

func TestLinkOfASessionIDIsItsPageOnClaudeAi(t *testing.T) {
	cases := []struct{ id, want string }{
		{"cse_01HJKLMNOPQRSTUVWXYZ", "https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ"},
		{"session_01HJKLMNOPQRSTUVWXYZ", "https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ"},
		{"", ""},
	}
	for _, each := range cases {
		if got := LinkOf(each.id); got != each.want {
			t.Errorf("LinkOf(%q) = %q, want %q", each.id, got, each.want)
		}
	}
}
