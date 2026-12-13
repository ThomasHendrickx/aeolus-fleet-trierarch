package container

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/proxytoken"
)

// One-off containers have no hold. Keep their credentials in memory for the
// duration of the command, independently of the session credential on disk.
type oneOffSocketKey struct {
	sessionsRoot string
	shipID       string
}

var oneOffSocketTokens sync.Map

func (r Runtime) runWithSocketToken(run *exec.Cmd, shipID string) error {
	key := oneOffSocketKey{r.Holds.Sessions, shipID}
	token := proxytoken.New()
	if _, active := oneOffSocketTokens.LoadOrStore(key, token); active {
		return errors.New("a one-off container already holds the ship's socket token")
	}
	defer oneOffSocketTokens.Delete(key)
	run.Env = append(run.Environ(), SocketTokenVariable+"="+token)
	return run.Run()
}

// RunHook runs a hook command as the ship's session in its container runs it, with the image's shell and the call on its stdin, and
// answers its stderr and exit code; -1 when it, or the removal of its container before and after it, did not end by ctx's deadline
// (guard design 7.3's check before the first turn, #631).
// The container sees only the ship's sockets folder, at its own path, and has no network. It is named as the session's container, a
// container left of that name removed first, so the ship's socket answers it as a process of the ship's own session.
func (r Runtime) RunHook(ctx context.Context, shipID string, folder string, shipFolder string, command string, call []byte) (string, int) {
	_ = r.stopContainerWithin(ctx, shipID)
	if ctx.Err() != nil {
		return "", -1
	}
	defer func() { _ = r.stopContainerWithin(ctx, shipID) }()
	sockets := paths.ShipSockets(r.Sockets, shipID, shipFolder)
	run := exec.CommandContext(ctx, r.Binary, "run", "--rm", "-i", "--read-only", "--name", containerName(shipID), "--userns=keep-id:"+sessionUser,
		"--network", "none", "--env", SocketTokenVariable, "--volume", sockets+":"+sockets, "--entrypoint", "/bin/sh", r.Image, "-c", command)
	run.Stdin = bytes.NewReader(call)
	var stderr bytes.Buffer
	run.Stderr = &stderr
	run.WaitDelay = time.Second
	err := r.runWithSocketToken(run, shipID)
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

// RunOnce runs the command as the ship's session in a one-off container that sees the host as its session's does (Mounts), each
// folder it mounts made, with the environment given and only the port on its loopback forwarded to the host's, and answers its exit
// code; an error when it could not run or did not end by ctx's deadline. It is named as the session's container, a container left of
// that name removed first and after, so the ship's socket answers it as a process of the ship's own session. The guard proof runs its
// session so (guard design 7.3, #631).
func (r Runtime) RunOnce(ctx context.Context, shipID string, folder string, shipFolder string, port int, env map[string]string, command []string) (int, error) {
	mounts := r.Mounts(shipID, folder, shipFolder)
	for _, mount := range mounts {
		if err := os.MkdirAll(mount.Host, 0o700); err != nil {
			return 0, err
		}
	}
	_ = r.stopContainerWithin(ctx, shipID)
	if ctx.Err() != nil {
		return 0, fmt.Errorf("the container of %s was not removed in time: %w", shipID, ctx.Err())
	}
	defer func() { _ = r.stopContainerWithin(ctx, shipID) }()
	args := []string{
		"run", "--rm", "--read-only", "--name", containerName(shipID),
		"--memory-swap", r.Memory, "--memory", r.Memory, "--cpus", strconv.FormatFloat(r.Cpus, 'f', -1, 64), "--pids-limit", strconv.Itoa(pidsLimit),
		"--userns=keep-id:" + sessionUser,
	}
	for _, mount := range mounts {
		args = append(args, "--volume", mount.Host+":"+mount.Container)
	}
	args = append(args, "--network", "pasta:--no-map-gw,-t,none,-u,none,-T,"+strconv.Itoa(port)+",-U,none")
	for _, name := range slices.Sorted(maps.Keys(env)) {
		args = append(args, "--env", name+"="+env[name])
	}
	args = append(append(args, "--env", SocketTokenVariable, "--workdir", folder, r.Image), command...)
	run := exec.CommandContext(ctx, r.Binary, args...)
	run.WaitDelay = time.Second
	err := r.runWithSocketToken(run, shipID)
	var exited *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return 0, fmt.Errorf("the container of %s did not end in time: %w", shipID, ctx.Err())
	case err == nil:
		return 0, nil
	case errors.As(err, &exited):
		return exited.ExitCode(), nil
	default:
		return 0, fmt.Errorf("run the container of %s: %w", shipID, err)
	}
}
