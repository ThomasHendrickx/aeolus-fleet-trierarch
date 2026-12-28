//go:build !linux && !darwin

package cloudsession

import (
	"errors"
	"os"
)

// openPseudoTerminal opens none where the trierarch knows no way to: a cloud session starts from Linux and macOS.
func openPseudoTerminal() (*os.File, string, error) {
	return nil, "", errors.New("no terminal can be opened on this system")
}
