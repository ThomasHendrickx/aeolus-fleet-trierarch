package cloudsession

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"
	"golang.org/x/sys/unix"
)

// The size of the terminal a start runs in: wide, so the program wraps no line that names the session.
const (
	terminalRows    = 50
	terminalColumns = 250
)

// terminalType is the terminal type the program is told where its environment names none, as a service's does.
const terminalType = "xterm-256color"

// outputGrace is how long what the program wrote is still read after it ended, for a descendant that holds its terminal open.
const outputGrace = time.Second

// written is what the program wrote to its terminal, read while it runs.
type written struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (w *written) Write(part []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.Write(part)
}

func (w *written) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.text.String()
}

// withDescriptor runs do with the file's descriptor, leaving the file as the runtime reads it.
func withDescriptor(file *os.File, do func(descriptor int) error) error {
	connection, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var failure error
	if err := connection.Control(func(descriptor uintptr) { failure = do(int(descriptor)) }); err != nil {
		return err
	}
	return failure
}

// withTerminalType is the environment with a terminal type, the one it names or else terminalType.
func withTerminalType(environ []string) []string {
	for _, each := range environ {
		if strings.HasPrefix(each, "TERM=") {
			return environ
		}
	}
	return append(append([]string{}, environ...), "TERM="+terminalType)
}

// openTerminal opens a terminal of terminalRows by terminalColumns: its controlling side, which reads what a program writes to
// it, and the terminal itself.
func openTerminal() (controller *os.File, terminal *os.File, err error) {
	controller, name, err := openPseudoTerminal()
	if err != nil {
		return nil, nil, err
	}
	terminal, err = os.OpenFile(name, os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		controller.Close()
		return nil, nil, err
	}
	// Set once the terminal is open: macOS refuses a size before.
	size := &unix.Winsize{Row: terminalRows, Col: terminalColumns}
	if err := withDescriptor(controller, func(descriptor int) error { return unix.IoctlSetWinsize(descriptor, unix.TIOCSWINSZ, size) }); err != nil {
		terminal.Close()
		controller.Close()
		return nil, nil, err
	}
	return controller, terminal, nil
}

// runInTerminal runs the program with the words, in the folder, in a terminal of its own: the claude program starts a cloud
// session only from one. Nothing is typed into it. What the program wrote comes back as plain text, without the colours and
// movements a terminal takes.
func (p Program) runInTerminal(ctx context.Context, folder string, words ...string) (ran, error) {
	timeout := p.Timeout
	if timeout == 0 {
		timeout = DefaultTimeout
	}
	ctx, done := context.WithTimeout(ctx, timeout)
	defer done()
	controller, terminal, err := openTerminal()
	if err != nil {
		return ran{}, fmt.Errorf("open a terminal for %s: %w", p.name(), err)
	}
	// Closing the controlling side ends the read below, also when a descendant of the program still holds the terminal.
	defer controller.Close()
	command := exec.CommandContext(ctx, p.name(), words...)
	command.Dir = folder
	command.Env = p.Environ
	if command.Env == nil {
		command.Env = os.Environ()
	}
	command.Env = withTerminalType(command.Env)
	command.Stdin, command.Stdout, command.Stderr = terminal, terminal, terminal
	// The terminal is the program's own: it leads a session, and the terminal on its standard input controls it.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	command.Cancel = func() error { return syscall.Kill(-command.Process.Pid, syscall.SIGKILL) }
	err = command.Start()
	terminal.Close()
	if err != nil {
		return ran{}, fmt.Errorf("run %s: %w", p.name(), err)
	}
	wrote := &written{}
	isRead := make(chan struct{})
	go func() {
		defer close(isRead)
		// The read ends with an error once the terminal is closed, which is how a terminal ends.
		_, _ = io.Copy(wrote, controller)
	}()
	err = command.Wait()
	select {
	case <-isRead:
	case <-time.After(outputGrace):
	}
	said := ran{stdout: ansi.Strip(wrote.String())}
	var exited *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return said, fmt.Errorf("%s did not answer within %s", p.name(), timeout)
	case errors.As(err, &exited):
		// A program a signal ended did not refuse: it was cut short, and how far it came is not known.
		if status, ok := exited.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return said, fmt.Errorf("%s was ended by a signal: %s", p.name(), status.Signal())
		}
		said.isFailed = true
		return said, nil
	case err != nil:
		return said, fmt.Errorf("run %s: %w", p.name(), err)
	}
	return said, nil
}
