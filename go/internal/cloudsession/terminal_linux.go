package cloudsession

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// openPseudoTerminal opens a pseudo-terminal: its controlling side, and the path of the terminal a program runs in.
func openPseudoTerminal() (*os.File, string, error) {
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	var number int
	err = withDescriptor(controller, func(descriptor int) error {
		if err := unix.IoctlSetPointerInt(descriptor, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		number, err = unix.IoctlGetInt(descriptor, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		controller.Close()
		return nil, "", err
	}
	return controller, fmt.Sprintf("/dev/pts/%d", number), nil
}
