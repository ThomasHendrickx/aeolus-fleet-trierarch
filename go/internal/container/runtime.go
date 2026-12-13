package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/hold"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/proxytoken"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trash"
)

const (
	prefix     = "trierarch-"
	ownerLabel = "aeolus.trierarch"
	// owner tells this trierarch's containers apart from any other on the machine.
	owner = "aeolus-trierarch"
	// ModelTokenVariable is the variable Claude Code reads its long-lived model token from (`claude setup-token`).
	ModelTokenVariable = "CLAUDE_CODE_OAUTH_TOKEN"
	// SessionHome is the session user's home in the image, where each container gets its ship's own home.
	SessionHome = "/home/ubuntu"
	// sessionUser is the image's session user (ubuntu), whose subordinate ids the nested Podman maps.
	sessionUser = "uid=1000,gid=1000"
	// pidsLimit is the most processes and threads a container may hold, a hard cap beside memory and cpus (decision 0039): room for Claude Code, a test run with its workers, a browser and a nested Postgres, and none for a runaway fork.
	pidsLimit = 4096
	// proxyHost is the container's loopback, where pasta forwards only the proxy port.
	proxyHost = "127.0.0.1"

	// envFile is the env file in the session's own folder, beside its hold's files.
	envFile = "session.env"
)

var shipIDPattern = regexp.MustCompile(`^shp_[0-7][0-9a-hjkmnp-tv-z]{25}$`)

// ProxyURL is where a session in a container reaches the model proxy the trierarch reaches at the url, on the host's loopback.
func ProxyURL(address string) string {
	at, err := url.Parse(address)
	if err != nil {
		return address
	}
	if port := at.Port(); port != "" {
		at.Host = proxyHost + ":" + port
	} else {
		at.Host = proxyHost
	}
	return at.Scheme + "://" + at.Host
}

// Runtime is the container session runtime (decision 0039, headless H18): one
// container per ship, named after its ship id, run by the ship's hold on the
// host as `run --rm -i`, attached, so a line sent, an interrupt and the events
// are the hold's, as on the host, and the container lives as long as the
// hold. Rootless only, with hard memory and cpu caps and no restart policy:
// the trierarch starts a dead session again itself. The container sees its
// folder, its ship's own home as its home and its ship's socket folder, and
// nothing else of the host, never the runtime's socket.
//
// The model token and the session's environment reach the container through
// an env file in the session's own folder, for its owner alone, never a
// command line. A session on an API key gets no model token: its proxy token,
// which its hold holds in the environment it runs the container with, is
// passed on by its variable's name alone. Only the proxy's TCP port is
// forwarded from container loopback to host loopback (headless H16, api keys K7).
type Runtime struct {
	// Holds are the holds that run the containers.
	Holds sessions.Runtime
	// Binary is the docker-style binary of a rootless runtime: podman on Linux, docker in a Colima context on macOS.
	Binary string
	Image  string
	// ModelToken is the file holding the machine's long-lived model token, read at every start.
	ModelToken string
	// ProxyURL is the host proxy listener, read when a session starts.
	ProxyURL func() (string, bool)
	// Homes is where the homes of the ships crewed before the ship folders are kept on the host, one folder per ship, each mounted as its
	// container's home; a ship crewed fresh has its home in its ship's folder.
	Homes string
	// Sockets is where the sockets of the ships crewed before the ship folders are kept on the host, one folder per ship, each mounted at
	// its own path (decision 0026); a ship crewed fresh has its sockets folder in its ship's folder.
	Sockets string
	// ShipsRoot holds ship folders, including the temp of ships crewed before ship folders.
	ShipsRoot string
	// Memory is the memory cap of each container, as the runtime takes it (`4g`).
	Memory string
	Cpus   float64
	// Run runs the binary with the words and answers its stdout; the binary itself when nil.
	Run func(args ...string) (string, error)
}

func containerName(shipID string) string { return prefix + shipID }

func (r Runtime) run(args ...string) (string, error) {
	return r.runWithin(context.Background(), args...)
}

// runWithin runs the binary with the words, ended at ctx's deadline.
func (r Runtime) runWithin(ctx context.Context, args ...string) (string, error) {
	if r.Run != nil {
		return r.Run(args...)
	}
	command := exec.CommandContext(ctx, r.Binary, args...)
	if ctx.Done() != nil {
		// A child it forked may hold its output open after it was ended.
		command.WaitDelay = time.Second
	}
	said, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return "", fmt.Errorf("%s %s failed: %w: %s", r.Binary, args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("%s %s failed: %w", r.Binary, args[0], err)
	}
	return string(said), nil
}

// unshareTimeLimit is how long a call within the runtime's user namespace may run: a runtime that hangs holds up no pass. A removal it
// ends is taken up again by the next pass.
const unshareTimeLimit = time.Minute

// withinUserNamespace runs the words within the runtime's user namespace, ended at the limit.
func (r Runtime) withinUserNamespace(limit time.Duration, args ...string) error {
	args = append([]string{"unshare"}, args...)
	if r.Run != nil {
		_, err := r.Run(args...)
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	command := exec.CommandContext(ctx, r.Binary, args...)
	// A child it forked may hold its output open after it was ended.
	command.WaitDelay = time.Second
	if said, err := command.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s unshare %s did not end within %v", r.Binary, args[1], limit)
		}
		return fmt.Errorf("%s unshare %s failed: %w: %s", r.Binary, args[1], err, strings.TrimSpace(string(said)))
	}
	return nil
}

// RemoveWithinUserNamespace removes the path within the runtime's user namespace, where the host user is root and the ids a session
// mapped are its own: what a session left that the host user cannot remove.
func (r Runtime) RemoveWithinUserNamespace(path string) error {
	return r.withinUserNamespace(unshareTimeLimit, "rm", "-rf", "--", path)
}

// MoveWithinUserNamespace gives the folder its owner's read, write and search and moves it to the path, within the runtime's user
// namespace: a folder whose own top the host user cannot give its write, as one owned by an id a session mapped.
func (r Runtime) MoveWithinUserNamespace(from string, to string) error {
	if err := r.withinUserNamespace(unshareTimeLimit, "chmod", "u+rwx", "--", from); err != nil {
		return err
	}
	return r.withinUserNamespace(unshareTimeLimit, "mv", "-T", "--", from, to)
}

func (r Runtime) holds() sessions.Runtime {
	holds := r.Holds
	holds.HeldAs = r.heldAs
	return holds
}

// stopContainer kills, then removes the ship's container: a remove alone waits out the stop timeout on podman. It is gone only once
// no longer listed, whatever the kill and the remove said: until then the session may still write its folder, which the host then
// does not read.
func (r Runtime) stopContainer(shipID string) error {
	return r.stopContainerWithin(context.Background(), shipID)
}

// stopContainerWithin stops the ship's container as stopContainer does, each of its calls ended at ctx's deadline.
func (r Runtime) stopContainerWithin(ctx context.Context, shipID string) error {
	_, _ = r.runWithin(ctx, "kill", containerName(shipID))
	_, removeErr := r.runWithin(ctx, "rm", "--force", containerName(shipID))
	listed, err := r.runWithin(ctx, "ps", "--all", "--filter", "label="+ownerLabel+"="+owner, "--format", "{{.Names}} {{.State}}")
	if err != nil {
		return fmt.Errorf("list the containers after stopping %s: %w", shipID, err)
	}
	removed := "its remove answered no error"
	if removeErr != nil {
		removed = removeErr.Error()
		if strings.Contains(removed, "rootless netns: kill network process: permission denied") {
			removed += "; check the trierarch ship for the pasta AppArmor finding"
		}
	}
	for _, line := range strings.Split(listed, "\n") {
		if name, _, _ := strings.Cut(strings.TrimSpace(line), " "); name == containerName(shipID) {
			return fmt.Errorf("the container of %s is still there after its stop: %s", shipID, removed)
		}
	}
	return nil
}

// Start starts the ship's session in a container its hold runs, its last container and hold stopped first.
func (r Runtime) Start(session sessions.Start) error {
	if err := r.stopContainer(session.ShipID); err != nil {
		return err
	}
	return r.holds().Start(session)
}

// Stop stops the ship's container, then its hold, which ends with it.
func (r Runtime) Stop(shipID string) error {
	if err := r.stopContainer(shipID); err != nil {
		return err
	}
	return r.Holds.Stop(shipID)
}

func (r Runtime) Send(shipID string, line string) error { return r.Holds.Send(shipID, line) }

func (r Runtime) Interrupt(shipID string) error { return r.Holds.Interrupt(shipID) }

// List is every ship's session its hold says, and a container no hold holds as of another version: an older trierarch started it (H19).
func (r Runtime) List() ([]sessions.Observed, error) {
	held, err := r.Holds.List()
	if err != nil {
		return nil, err
	}
	listed, err := r.run("ps", "--all", "--filter", "label="+ownerLabel+"="+owner, "--format", "{{.Names}} {{.State}}")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(listed, "\n") {
		name, state, _ := strings.Cut(strings.TrimSpace(line), " ")
		shipID, isOurs := strings.CutPrefix(name, prefix)
		if !isOurs || !shipIDPattern.MatchString(shipID) || slices.ContainsFunc(held, func(session sessions.Observed) bool { return session.ShipID == shipID }) {
			continue
		}
		status := "exited"
		if state == "running" {
			status = "running"
		}
		held = append(held, sessions.Observed{ShipID: shipID, Status: status, IsOtherVersion: true})
	}
	return held, nil
}

// SocketTokenVariable is where a session in a container finds its socket token, which the aeolus-fleet plugin states on every call over
// its ship's socket (#729).
const SocketTokenVariable = "AEOLUS_SOCKET_TOKEN"

// socketTokenFile is the socket token's file in the session's folder, which only the trierarch's user reads.
const socketTokenFile = "socket-token"

func writeSocketToken(folder string, token string) error {
	text, err := json.Marshal(struct {
		Token string `json:"token"`
	}{token})
	if err != nil {
		return err
	}
	path := filepath.Join(folder, socketTokenFile)
	if err := os.WriteFile(path, text, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// SocketTokenOf returns the ship's socket token while its one-off container or session hold runs.
func SocketTokenOf(sessionsRoot string, shipID string) string {
	if token, ok := oneOffSocketTokens.Load(oneOffSocketKey{sessionsRoot, shipID}); ok {
		return token.(string)
	}
	folder := hold.FilesOf(sessionsRoot, shipID).Folder
	if !proxytoken.IsHoldRunning(folder) {
		return ""
	}
	text, err := os.ReadFile(filepath.Join(folder, socketTokenFile))
	if err != nil {
		return ""
	}
	var kept struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(text, &kept) != nil {
		return ""
	}
	return kept.Token
}

// Root is the container's first process as the host sees it: every process of the session runs under it; 0 once it runs no more.
func (r Runtime) Root(shipID string) int {
	inspected, err := r.run("inspect", "--format", "{{.State.Pid}}", containerName(shipID))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(inspected))
	if err != nil || pid <= 1 {
		return 0
	}
	return pid
}

// Mount is a folder of the host the session's container sees, at its path in the container.
type Mount struct {
	Host      string
	Container string
}

// Mounts are the folders of the host the ship's container sees: its workspace and its sockets at their own paths, its home as the
// container's home and its ship's temp as /tmp. The guard reads a container session's files through them (#631).
func (r Runtime) Mounts(shipID string, folder string, shipFolder string) []Mount {
	sockets := paths.ShipSockets(r.Sockets, shipID, shipFolder)
	mounts := []Mount{
		{Host: folder, Container: folder},
		{Host: paths.ShipHome(r.Homes, shipID, shipFolder), Container: SessionHome},
		// The session calls the fleet over its ship's socket, at the path its identity names.
		{Host: sockets, Container: sockets},
	}
	if temp := r.shipTemp(shipID, shipFolder); temp != "" {
		mounts = append(mounts, Mount{Host: temp, Container: "/tmp"})
	}
	return mounts
}

// shipTemp is the ship's temp folder, its container's /tmp; none without a ship's folder.
func (r Runtime) shipTemp(shipID string, shipFolder string) string {
	if shipFolder == "" && r.ShipsRoot != "" {
		shipFolder = filepath.Join(r.ShipsRoot, shipID)
	}
	if shipFolder == "" {
		return ""
	}
	return filepath.Join(shipFolder, "tmp")
}

// heldAs is the runtime's run of the session, for its hold to run: its env file written, and the folders the runtime mounts made, since it mounts only a folder that exists.
func (r Runtime) heldAs(session sessions.Start, files hold.Files) (sessions.Start, error) {
	env := map[string]string{}
	for name, value := range session.Env {
		env[name] = value
	}
	for name, value := range session.SecretEnv {
		env[name] = value
	}
	// A fresh socket token at each start, so a session in a VM, which resolves to no process of the host, reaches its ship's socket (#729).
	socketToken := proxytoken.New()
	if err := writeSocketToken(files.Folder, socketToken); err != nil {
		return sessions.Start{}, fmt.Errorf("keep the socket token: %w", err)
	}
	env[SocketTokenVariable] = socketToken
	if session.ProxyToken == nil {
		token, err := os.ReadFile(r.ModelToken)
		if err != nil {
			return sessions.Start{}, fmt.Errorf("read the model token: %w", err)
		}
		env[ModelTokenVariable] = strings.TrimSpace(string(token))
	}
	var content strings.Builder
	for _, name := range slices.Sorted(maps.Keys(env)) {
		if strings.Contains(env[name], "\n") {
			return sessions.Start{}, fmt.Errorf("the environment value of %s spans more than one line, which an env file cannot hold", name)
		}
		content.WriteString(name + "=" + env[name] + "\n")
	}
	temp := r.shipTemp(session.ShipID, session.ShipFolder)
	if temp != "" {
		shipFolder := filepath.Dir(temp)
		if err := os.RemoveAll(temp); err != nil {
			if removeErr := r.RemoveWithinUserNamespace(temp); removeErr != nil {
				if discardErr := trash.DiscardInto(temp, filepath.Dir(shipFolder), time.Now(), r.MoveWithinUserNamespace); discardErr != nil {
					return sessions.Start{}, fmt.Errorf("empty ship temp: %w", discardErr)
				}
				fmt.Fprintf(os.Stderr, "could not empty %s; moved it to the trash: %v\n", temp, err)
			}
		}
		if err := os.MkdirAll(temp, 0o700); err != nil {
			return sessions.Start{}, fmt.Errorf("make ship temp: %w", err)
		}
	}
	home := paths.ShipHome(r.Homes, session.ShipID, session.ShipFolder)
	sockets := paths.ShipSockets(r.Sockets, session.ShipID, session.ShipFolder)
	for _, folder := range []string{sockets, home} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			return sessions.Start{}, err
		}
	}
	file := filepath.Join(files.Folder, envFile)
	if err := os.WriteFile(file, []byte(content.String()), 0o600); err != nil {
		return sessions.Start{}, err
	}
	folder := session.Folder
	command := []string{
		r.Binary, "run", "--rm", "-i", "--read-only",
		"--name", containerName(session.ShipID),
		"--label", ownerLabel + "=" + owner,
		// Without it, podman lets swap double the memory cap.
		"--memory-swap", r.Memory,
		"--memory", r.Memory,
		"--cpus", strconv.FormatFloat(r.Cpus, 'f', -1, 64),
		"--pids-limit", strconv.Itoa(pidsLimit),
		"--userns=keep-id:" + sessionUser,
		"--device", "/dev/fuse",
		"--device", "/dev/net/tun",
		"--cap-add", "SYS_ADMIN",
		"--security-opt", "unmask=ALL",
	}
	for _, mount := range r.Mounts(session.ShipID, folder, session.ShipFolder) {
		command = append(command, "--volume", mount.Host+":"+mount.Container)
	}
	// Its MCP configuration, read-only at its own path: the one file of the session's folder it sees, kept where it cannot plant a link the trierarch would write through.
	if session.Mcp != nil {
		command = append(command, "--volume", files.McpConfig+":"+files.McpConfig+":ro")
	}
	command = append(command, "--env", "HOME="+SessionHome)
	if session.ProxyToken != nil {
		command = append(command, "--env", session.ProxyToken.Variable)
	}
	// The model proxy and the MCP proxy listen on the host's loopback.
	if session.ProxyToken != nil || session.Mcp != nil {
		if r.ProxyURL == nil {
			return sessions.Start{}, fmt.Errorf("the proxy address is unavailable")
		}
		address, ok := r.ProxyURL()
		at, err := url.Parse(address)
		if !ok || err != nil || at.Port() == "" {
			return sessions.Start{}, fmt.Errorf("the proxy port is unavailable")
		}
		port, err := strconv.Atoi(at.Port())
		if err != nil || port < 1 || port > 65535 {
			return sessions.Start{}, fmt.Errorf("the proxy port is invalid")
		}
		// No gateway mapping or automatic forwarding: only this TCP port on
		// the container's loopback reaches the host's loopback listener.
		command = append(command, "--network", "pasta:--no-map-gw,-t,none,-u,none,-T,"+strconv.Itoa(port)+",-U,none")
	}
	command = append(command, "--workdir", folder, "--env-file", file, r.Image)
	session.Command = append(command, session.Command...)
	// The session's environment, its secrets too, reaches the container through the env file alone.
	session.Env = map[string]string{}
	session.SecretEnv = nil
	return session, nil
}
