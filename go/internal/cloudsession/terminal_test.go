package cloudsession

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestATerminalOpensWithItsSize(t *testing.T) {
	controller, terminal, err := openTerminal()
	if err != nil {
		t.Fatalf("openTerminal() failed: %v", err)
	}
	defer controller.Close()
	defer terminal.Close()
	var size *unix.Winsize
	err = withDescriptor(terminal, func(descriptor int) error {
		var err error
		size, err = unix.IoctlGetWinsize(descriptor, unix.TIOCGWINSZ)
		return err
	})
	if err != nil {
		t.Fatalf("read the size of the terminal: %v", err)
	}
	if size.Row != 50 || size.Col != 250 {
		t.Errorf("openTerminal() = %d rows and %d columns, want 50 and 250", size.Row, size.Col)
	}
}
