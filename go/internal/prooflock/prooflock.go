// Package prooflock is the lock a guard proof holds on its scratch ship's folder in the place of ships while it runs (#631). A pass
// lists no folder whose lock is held, so it never takes a running proof's folder for a stray; a folder a proof left when its process
// ended without its cleanup is a stray again, since the lock goes with the process.
package prooflock

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// suffix names the lock file beside the folder: a file, never listed as a folder a workspace could be.
const suffix = ".guard-proof"

func fileOf(folder string) string { return folder + suffix }

// Hold takes the lock of the folder, before the folder is made, so no pass sees the folder unheld; release removes the lock file and
// lets it go. It waits out a pass that tries the lock at that moment.
func Hold(folder string) (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(folder), 0o700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(fileOf(folder), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the guard proof lock of %s: %w", folder, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("take the guard proof lock of %s: %w", folder, err)
	}
	return func() {
		_ = os.Remove(fileOf(folder))
		_ = lock.Close()
	}, nil
}

// IsHeld is whether a running guard proof holds the lock of the folder.
func IsHeld(folder string) bool {
	lock, err := os.Open(fileOf(folder))
	if err != nil {
		return false
	}
	defer lock.Close()
	err = syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	return errors.Is(err, syscall.EWOULDBLOCK)
}
