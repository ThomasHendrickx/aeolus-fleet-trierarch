// Package cloudsession is Claude Code cloud as the claude program on this
// computer reaches it (docs/trierarch.md, "Claude Code cloud"): whether the
// program is signed in to claude.ai, the start of a cloud session on the
// GitHub repository and branch of a folder, and a message into a session that
// exists. A start runs in a terminal of its own, its first message a word of
// the command line. A message into a session goes in on standard input, never
// on a command line, so the starting secret a crew line carries is in no
// process list and no file. The program's command lines sit here alone.
package cloudsession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// DefaultTimeout is how long one run of the claude program may take.
const DefaultTimeout = 2 * time.Minute

// claudeAi is the login a cloud session needs, as `claude auth status` names it.
const claudeAi = "claude.ai"

// Program is the claude program.
type Program struct {
	// Name is the program; `claude` on the PATH when empty.
	Name string
	// Environ is the environment it runs in; the process's when nil.
	Environ []string
	// Timeout is how long one run may take; DefaultTimeout when zero.
	Timeout time.Duration
}

// Session is a cloud session as the claude program names it: its id and its page on claude.ai, each empty when the program said none.
type Session struct {
	ID   string
	Link string
}

// Start is the start of a cloud session.
type Start struct {
	// Folder is a clone of the GitHub repository, at the branch the session starts on. The claude program has to trust it, or
	// it stops to ask.
	Folder string
	// Environment is the id of the cloud environment the session starts in; the login's default one when empty.
	Environment string
	// PermissionMode is the configured mode to pass to Claude Code; empty emits no flag.
	PermissionMode string
	// Model is the model the session runs on; the login's default one when empty.
	Model string
	// Message is the session's first message. It is a word of the command line, so it holds no secret.
	Message string
}

// Refusal is the claude program refusing: it ran and ended with a failure. Reason is its last line.
type Refusal struct {
	Reason string
}

func (r *Refusal) Error() string {
	return "claude refused: " + r.Reason
}

func (p Program) name() string {
	if p.Name == "" {
		return "claude"
	}
	return p.Name
}

// ran is one run of the program: what it wrote, and whether it ended with a failure.
type ran struct {
	stdout   string
	stderr   string
	isFailed bool
}

// run runs the program with the words, in the folder, with the input on its standard input.
func (p Program) run(ctx context.Context, folder string, input string, words ...string) (ran, error) {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, done := context.WithTimeout(ctx, timeout)
	defer done()
	command := exec.CommandContext(ctx, p.name(), words...)
	command.Dir = folder
	command.Env = p.Environ
	if command.Env == nil {
		command.Env = os.Environ()
	}
	command.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	// A run past its time ends with whatever it started, which would hold its output open.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	command.WaitDelay = time.Second
	err := command.Run()
	said := ran{stdout: stdout.String(), stderr: stderr.String()}
	var exited *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return said, fmt.Errorf("%s did not answer within %s", p.name(), timeout)
	case errors.As(err, &exited):
		said.isFailed = true
		return said, nil
	case err != nil:
		return said, fmt.Errorf("run %s: %w", p.name(), err)
	}
	return said, nil
}

// lastLine is the last line that says something, of what the program wrote on stderr or else on stdout.
func lastLine(said ran) string {
	for _, text := range []string{said.stderr, said.stdout} {
		lines := strings.Split(strings.TrimSpace(text), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
			return last
		}
	}
	return "it ended with a failure and said nothing"
}

// SignedIn is whether the claude program is signed in to claude.ai: logged in, with a claude.ai login. A long-lived token or an API key starts no cloud session.
func (p Program) SignedIn(ctx context.Context) (bool, error) {
	said, err := p.run(ctx, "", "", "auth", "status", "--json")
	if err != nil {
		return false, err
	}
	var status struct {
		IsLoggedIn *bool  `json:"loggedIn"`
		AuthMethod string `json:"authMethod"`
	}
	if json.Unmarshal([]byte(said.stdout), &status) != nil || status.IsLoggedIn == nil {
		return false, fmt.Errorf("%s auth status answered no status: %s", p.name(), lastLine(said))
	}
	return *status.IsLoggedIn && status.AuthMethod == claudeAi, nil
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+`)

// Version is the claude program's version.
func (p Program) Version(ctx context.Context) (string, error) {
	said, err := p.run(ctx, "", "", "--version")
	if err != nil {
		return "", err
	}
	version := versionPattern.FindString(said.stdout)
	if said.isFailed || version == "" {
		return "", fmt.Errorf("%s --version answered no version: %s", p.name(), lastLine(said))
	}
	return version, nil
}

// Start starts a cloud session on the GitHub repository and branch of the folder, in a terminal of its own, with the first
// message as its last word: the claude program starts none without a terminal, and takes the cloud environment from its
// settings. A session the program named exists, however its run ended. A refusal of the program, which ended with a failure
// by itself and named none, made no session; any other failure leaves it unknown whether one started.
func (p Program) Start(ctx context.Context, start Start) (Session, error) {
	var words []string
	if start.Environment != "" {
		settings, err := json.Marshal(map[string]any{"remote": map[string]string{"defaultEnvironmentId": start.Environment}})
		if err != nil {
			return Session{}, fmt.Errorf("name the cloud environment: %w", err)
		}
		words = append(words, "--settings", string(settings))
	}
	if start.Model != "" {
		words = append(words, "--model", start.Model)
	}
	if start.PermissionMode != "" {
		words = append(words, "--permission-mode", start.PermissionMode)
	}
	said, err := p.runInTerminal(ctx, start.Folder, append(words, "--cloud", start.Message)...)
	session := sessionOf(said.stdout)
	if session.ID != "" {
		return session, nil
	}
	if err != nil {
		return Session{}, err
	}
	if said.isFailed {
		return Session{}, &Refusal{Reason: lastLine(said)}
	}
	return session, nil
}

// Send puts one message into the session from standard input, which restores a paused session.
func (p Program) Send(ctx context.Context, sessionID string, text string) (Session, error) {
	said, err := p.run(ctx, "", text, "-p", "--cloud", sessionID, "--output-format", "json")
	if err != nil {
		return Session{}, err
	}
	if said.isFailed {
		return Session{}, &Refusal{Reason: lastLine(said)}
	}
	return sessionOf(said.stdout), nil
}

var (
	sessionIDPattern = regexp.MustCompile(`\b(?:session|cse)_[0-9A-Za-z]+\b`)
	linkPattern      = regexp.MustCompile(`https://claude\.ai/code/(?:session|cse)_[0-9A-Za-z]+`)
)

// sessionOf reads the session the program named: as JSON with its `session_id` and `url`, or in its lines.
func sessionOf(text string) Session {
	var answered struct {
		SessionID string `json:"session_id"`
		URL       string `json:"url"`
	}
	if json.Unmarshal([]byte(text), &answered) == nil && answered.SessionID != "" {
		return Session{ID: answered.SessionID, Link: linkPattern.FindString(answered.URL)}
	}
	link := linkPattern.FindString(text)
	return Session{ID: sessionIDPattern.FindString(text), Link: link}
}

// LinkOf is the session's page on claude.ai, which names it as `session_`, also for the `cse_` id a session's own VM states.
func LinkOf(sessionID string) string {
	if sessionID == "" {
		return ""
	}
	return "https://claude.ai/code/" + strings.Replace(sessionID, "cse_", "session_", 1)
}
