package cloudsession

import (
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// openPseudoTerminal opens a pseudo-terminal: its controlling side, and the path of the terminal a program runs in.
func openPseudoTerminal() (*os.File, string, error) {
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, "", err
	}
	name := make([]byte, 128)
	err = withDescriptor(controller, func(descriptor int) error {
		for _, request := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
			if err := unix.IoctlSetInt(descriptor, request, 0); err != nil {
				return err
			}
		}
		//lint:ignore SA1019 x/sys has no wrapper for TIOCPTYGNAME, which writes the terminal's name into a buffer.
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(descriptor), uintptr(unix.TIOCPTYGNAME), uintptr(unsafe.Pointer(&name[0]))); errno != 0 {
			return errno
		}
		return nil
	})
	if err != nil {
		controller.Close()
		return nil, "", err
	}
	return controller, unix.ByteSliceToString(name), nil
}
