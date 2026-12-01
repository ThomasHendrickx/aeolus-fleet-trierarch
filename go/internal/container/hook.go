package container

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
)

// RunHook runs a hook command as the ship's session in its container runs it, with the image's shell and the call on its stdin, and
// answers its stderr and exit code; -1 when it did not end by ctx's deadline (guard design 7.3's check before the first turn, #631).
// The container sees only the ship's sockets folder, at its own path, and has no network. It is named as the session's container, a
// container left of that name removed first, so the ship's socket answers it as a process of the ship's own session.
func (r Runtime) RunHook(ctx context.Context, shipID string, folder string, shipFolder string, command string, call []byte) (string, int) {
	_ = r.stopContainer(shipID)
	defer func() { _ = r.stopContainer(shipID) }()
	sockets := paths.ShipSockets(r.Sockets, shipID, shipFolder)
	run := exec.CommandContext(ctx, r.Binary, "run", "--rm", "-i", "--read-only", "--name", containerName(shipID), "--userns=keep-id:"+sessionUser,
		"--network", "none", "--volume", sockets+":"+sockets, "--entrypoint", "/bin/sh", r.Image, "-c", command)
	run.Stdin = bytes.NewReader(call)
	var stderr bytes.Buffer
	run.Stderr = &stderr
	run.WaitDelay = time.Second
	err := run.Run()
	var exited *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return stderr.String(), -1
	case err == nil:
		return stderr.String(), 0
	case errors.As(err, &exited):
		return stderr.String(), exited.ExitCode()
	default:
		return stderr.String(), -1
	}
}
