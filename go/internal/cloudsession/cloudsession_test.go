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

const startMessage = "aeolus: this session is started to crew scout-1. Its crew line comes in the next message. End your turn and wait for it."

// terminalStandIn writes a claude program that refuses unless it runs in a terminal, as the start of a cloud session does. In
// one it records its run (its words, its folder, its environment and the size of its terminal) and runs the script given. It
// reads no standard input: nothing is typed into its terminal.
func terminalStandIn(t *testing.T, script string) (program string, record string) {
	t.Helper()
	folder := t.TempDir()
	record = filepath.Join(folder, "record")
	if err := os.Mkdir(record, 0o700); err != nil {
		t.Fatal(err)
	}
	program = filepath.Join(folder, "claude")
	text := "#!/bin/sh\n" +
		"if ! [ -t 0 ] || ! [ -t 1 ]; then echo 'Error: a cloud session is started from a terminal.' >&2; exit 1; fi\n" +
		"printf '%s\\n' \"$@\" > '" + record + "/words'\n" +
		"pwd > '" + record + "/folder'\n" +
		"env > '" + record + "/environment'\n" +
		"stty size > '" + record + "/terminal'\n" +
		script + "\n"
	if err := os.WriteFile(program, []byte(text), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, record
}

func TestStartRunsInATerminalOfItsOwnWithTheFirstMessageAsItsLastWord(t *testing.T) {
	program, record := terminalStandIn(t, `echo 'Created cloud session.'; echo 'View: https://claude.ai/code/session_01HJKLMNOPQRSTUVWXYZ?from=cli&m=0'`)
	folder := t.TempDir()
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: folder, Message: startMessage})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if words := wordsOf(t, record); len(words) != 2 || words[0] != "--cloud" || words[1] != startMessage {
		t.Errorf("Start() ran claude %q, want --cloud and the first message", words)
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

func TestStartReadsTheSessionFromLinesATerminalColours(t *testing.T) {
	program, _ := terminalStandIn(t, `printf '\033[1mCreated cloud session\033[0m \033[36msession_01HJKLMNOPQRSTUVWXYZ\033[0m\r\n'`)
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if session.ID != "session_01HJKLMNOPQRSTUVWXYZ" {
		t.Errorf("Start() = session %q, want session_01HJKLMNOPQRSTUVWXYZ", session.ID)
	}
}

func TestStartGivesATerminalWideEnoughThatNoLineIsWrapped(t *testing.T) {
	program, record := terminalStandIn(t, `echo started`)
	if _, err := (Program{Name: program}).Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage}); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if got := strings.TrimSpace(recorded(t, record, "terminal")); got != "50 250" {
		t.Errorf("Start() gave a terminal of %q rows and columns, want 50 250", got)
	}
}

func TestStartNamesATerminalTypeWhereTheEnvironmentHasNone(t *testing.T) {
	cases := []struct {
		name    string
		environ []string
		want    string
	}{
		{"a service's environment, which names none", []string{"PATH=" + os.Getenv("PATH")}, "TERM=xterm-256color"},
		{"an environment that names one", []string{"PATH=" + os.Getenv("PATH"), "TERM=screen"}, "TERM=screen"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			program, record := terminalStandIn(t, `echo started`)
			if _, err := (Program{Name: program, Environ: each.environ}).Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage}); err != nil {
				t.Fatalf("Start() failed: %v", err)
			}
			var terms []string
			for _, line := range strings.Split(recorded(t, record, "environment"), "\n") {
				if strings.HasPrefix(line, "TERM=") {
					terms = append(terms, line)
				}
			}
			if len(terms) != 1 || terms[0] != each.want {
				t.Errorf("Start() ran the program with %v, want %s", terms, each.want)
			}
		})
	}
}

func TestStartNamesTheCloudEnvironmentInItsSettings(t *testing.T) {
	program, record := terminalStandIn(t, `echo started`)
	if _, err := (Program{Name: program}).Start(context.Background(), Start{Folder: t.TempDir(), Environment: "env_01ABCDEFGHJKMNPQRSTVWXYZ", Message: startMessage}); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	want := []string{"--settings", `{"remote":{"defaultEnvironmentId":"env_01ABCDEFGHJKMNPQRSTVWXYZ"}}`, "--cloud", startMessage}
	if words := wordsOf(t, record); strings.Join(words, "\n") != strings.Join(want, "\n") {
		t.Errorf("Start() ran claude %q, want %q", words, want)
	}
}

func TestStartNamesTheModelBesideTheCloudEnvironment(t *testing.T) {
	program, record := terminalStandIn(t, `echo started`)
	if _, err := (Program{Name: program}).Start(context.Background(), Start{Folder: t.TempDir(), Environment: "env_1", Model: "claude-opus-5-6", Message: startMessage}); err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	want := []string{"--settings", `{"remote":{"defaultEnvironmentId":"env_1"}}`, "--model", "claude-opus-5-6", "--cloud", startMessage}
	if words := wordsOf(t, record); strings.Join(words, "\n") != strings.Join(want, "\n") {
		t.Errorf("Start() ran claude %q, want %q", words, want)
	}
}

func TestStartPassesTheConfiguredPermissionMode(t *testing.T) {
	for _, mode := range []string{"auto", "acceptEdits"} {
		t.Run(mode, func(t *testing.T) {
			program, record := terminalStandIn(t, `echo started`)
			start := Start{Folder: t.TempDir(), PermissionMode: mode, Message: startMessage}
			if _, err := (Program{Name: program}).Start(context.Background(), start); err != nil {
				t.Fatalf("Start() failed: %v", err)
			}
			want := []string{"--permission-mode", mode, "--cloud", startMessage}
			if words := wordsOf(t, record); strings.Join(words, "\n") != strings.Join(want, "\n") {
				t.Errorf("Start() ran claude %q, want %q", words, want)
			}
		})
	}
}

func TestStartAnswersNoSessionIDWhenTheProgramSaysNone(t *testing.T) {
	program, _ := terminalStandIn(t, `echo 'The task runs in the cloud.'`)
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if session != (Session{}) {
		t.Errorf("Start() = %+v, want no session id and no link", session)
	}
}

func TestStartRefusedAnswersTheProgramsLastLineAsPlainText(t *testing.T) {
	program, _ := terminalStandIn(t, `echo 'Checking the repository...'; printf '\033[31mError: You have reached your cloud session limit.\033[0m\r\n'; exit 1`)
	_, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
	var refusal *Refusal
	if !errors.As(err, &refusal) {
		t.Fatalf("Start() = %v, want a refusal", err)
	}
	if refusal.Reason != "Error: You have reached your cloud session limit." {
		t.Errorf("Start() refused with %q, want the program's last line", refusal.Reason)
	}
}

// Scenario 5: a session the program made is never started a second time.
func TestStartThatEndedWithAFailureAfterItNamedItsSessionAnswersThatSession(t *testing.T) {
	program, _ := terminalStandIn(t, `echo 'Created cloud session session_01HJKLMNOPQRSTUVWXYZ'; echo 'Error: could not open the session in the browser.' >&2; exit 1`)
	session, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
	if err != nil {
		t.Fatalf("Start() = %v for a program that named its session and then failed, want that session: it exists", err)
	}
	if session.ID != "session_01HJKLMNOPQRSTUVWXYZ" {
		t.Errorf("Start() = session %q, want session_01HJKLMNOPQRSTUVWXYZ", session.ID)
	}
}

// Scenario 5: a start that was cut short is no refusal, so it is not asked again.
func TestStartEndedByASignalBeforeItNamedASessionIsNoRefusal(t *testing.T) {
	program, _ := terminalStandIn(t, `echo 'Starting the cloud session...'; kill -KILL $$`)
	_, err := Program{Name: program}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
	if err == nil {
		t.Fatal("Start() answered for a program a signal ended, want an error")
	}
	var refusal *Refusal
	if errors.As(err, &refusal) {
		t.Errorf("Start() = a refusal %q for a program a signal ended, want a failure: no one knows whether a session started", refusal.Reason)
	}
}

func TestStartEndsAProgramThatDoesNotAnswerInTime(t *testing.T) {
	program, _ := terminalStandIn(t, `sleep 30`)
	started := time.Now()
	_, err := Program{Name: program, Timeout: 200 * time.Millisecond}.Start(context.Background(), Start{Folder: t.TempDir(), Message: startMessage})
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

// Scenario 2: the secret is on no command line, in no file and in no log line.
func TestSendKeepsTheSecretOfACrewLineOffTheCommandLineAndOutOfTheEnvironment(t *testing.T) {
	program, record := standIn(t, `echo '{"ok":true}'`)
	message := "/aeolus-fleet:crew https://fleet.example shp_01m473j7hp3x6gha0gzs1mnf88 secret-not-real-7f3a --wake-by trierarch\n\nReview the open pull requests."
	if _, err := (Program{Name: program}).Send(context.Background(), "session_01HJKLMNOPQRSTUVWXYZ", message); err != nil {
		t.Fatalf("Send() failed: %v", err)
	}
	if got := recorded(t, record, "input"); got != message {
		t.Errorf("Send() gave standard input %q, want the message %q", got, message)
	}
	for _, name := range []string{"words", "environment"} {
		if strings.Contains(recorded(t, record, name), "secret-not-real-7f3a") {
			t.Errorf("Send() put the secret in the program's %s", name)
		}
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
