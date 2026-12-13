// Package sessions is the host session runtime (headless H4, H8, H9): one
// hold per ship, the trierarch program run as `aeolus-trierarch hold`, which
// runs the harness as its child and holds its input and output. A hold is
// started detached, so it is nobody's child and outlives the trierarch's
// service; under a systemd unit it starts in a scope of its own, so a restart
// of the service ends no session (#479, #537).
//
// A hold that answers runs; one that started since the machine did and no
// longer answers has exited, kept so the exit is seen; one from before the
// machine started is gone.
package sessions

import (
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/hold"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpconfiguration"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/processproof"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/proxytoken"
)

const (
	// callTimeout is how long a hold has to answer a call.
	callTimeout = 2 * time.Second
	// startWait is how long a hold has to answer its first call after its start.
	startWait = 10 * time.Second
	startPoll = 50 * time.Millisecond
	// stopWait is how long a stopped hold has to end with its harness before it is killed.
	stopWait = 5 * time.Second
)

// detached runs the command in the background and returns at once: its process is then nobody's child.
const detached = `"$@" < /dev/null > /dev/null 2>&1 &`

var shipIDPattern = regexp.MustCompile(`^shp_[0-7][0-9a-hjkmnp-tv-z]{25}$`)

// Observed is a ship's session as its hold says it: running, or exited; of another version when another version of the trierarch started its hold (H19).
type Observed struct {
	ShipID         string
	Status         string
	IsOtherVersion bool
	// ExitReason names the process status or signal, or explicitly says the hold left no record.
	ExitReason string
}

// Start is what a session's start is given.
type Start struct {
	ShipID string
	Folder string
	// ShipFolder is the ship's own folder, which holds its home and its sockets; none for a ship crewed before the ship folders.
	ShipFolder string
	// MeasureWorkingTime starts measuring a new crew from its first launch.
	MeasureWorkingTime bool
	Harness            string
	Command            []string
	// Env is given to the harness on top of the hold's own few variables.
	Env map[string]string
	// ProxyToken is the session's model proxy token, none for a session on its subscription (headless H16).
	ProxyToken *ProxyToken
	// Mcp is the session's way to its crew-time MCP servers at the MCP proxy, none for a session that names none.
	Mcp *Mcp
	// SecretEnv is given to the harness as Env is, its values secrets: kept in the session's folder for its user only, never on a command line.
	SecretEnv map[string]string
}

// Mcp is a session's access at the MCP proxy, and the MCP configuration its harness reads from the session's folder (hold.Files.McpConfig), which holds its token: a command line is anyone's to see. A harness that names its servers on the command line has no configuration, and its token in a secret variable instead.
type Mcp struct {
	Access mcpproxy.Access
	Config []byte
}

// ProxyToken is a session's model proxy token, for the harness whose vendor it reaches, handed to it in Variable.
type ProxyToken struct {
	Harness  string
	Variable string
	Token    string
}

type Runtime struct {
	// Sessions is the sessions folder: a folder per ship, with its hold's files.
	Sessions string
	// Program is the trierarch program, which `hold` and its words follow.
	Program []string
	Version string
	// Launch is what a hold's start goes through (see Launch).
	Launch   []string
	BootedAt func() time.Time
	// McpIdentity is the fleet and plugin ship of the MCP configuration applied now, which a session started with MCP servers is bound to at the proxy; false, or nil, while none is known.
	McpIdentity func() (mcpconfiguration.Identity, bool)
	// HeldAs is what the hold runs for a session, once the ship's last session is stopped and its folder is new: the session as it is when nil. A container runtime's hold runs the runtime's run of it (H18).
	HeldAs func(session Start, files hold.Files) (Start, error)
	// ScratchLinks is the folder of the short links to the ships' scratch folders, which a session's TMPDIR names when it is set: a
	// socket made under TMPDIR then fits macOS's 104 bytes (#731). Empty sets TMPDIR to the scratch folder itself.
	ScratchLinks string
	// LinkName is a new name for a session's link in ScratchLinks: six random characters when nil.
	LinkName func() string
}

// Launch is what a session's start goes through on Linux under a systemd unit, which sets INVOCATION_ID: a systemd scope of its own, expanding no variable in the command where systemd-run can be told so (from systemd 254).
func Launch(platform string, invocationID string, systemdVersion int) []string {
	if platform != "linux" || invocationID == "" {
		return nil
	}
	launch := []string{"systemd-run", "--user", "--scope", "--quiet", "--collect"}
	if systemdVersion >= 254 {
		launch = append(launch, "--expand-environment=no")
	}
	return append(launch, "--")
}

// SystemdVersion is the version `systemd-run --version` states, 0 when it states none or cannot run.
func SystemdVersion() int {
	stated, err := exec.Command("systemd-run", "--version").Output()
	if err != nil {
		return 0
	}
	match := regexp.MustCompile(`^systemd (\d+)`).FindSubmatch(stated)
	if match == nil {
		return 0
	}
	version, _ := strconv.Atoi(string(match[1]))
	return version
}

// runningPID is the hold's pid while its process runs, 0 otherwise: a pid file's pid that is not this ship's hold by its command line is nobody to signal.
func (r Runtime) runningPID(shipID string) int {
	text, err := os.ReadFile(hold.FilesOf(r.Sessions, shipID).PID)
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(text)))
	if err != nil || pid <= 1 || syscall.Kill(pid, 0) != nil || !processproof.Runs(pid, "hold", shipID, "--sessions", r.Sessions) {
		return 0
	}
	return pid
}

func (r Runtime) observed(shipID string) (Observed, bool) {
	files := hold.FilesOf(r.Sessions, shipID)
	started, err := os.Stat(files.PID)
	if err != nil || started.ModTime().Before(r.BootedAt()) {
		return Observed{}, false
	}
	answer, err := hold.Call(files.Socket, hold.Request{Call: "state"}, callTimeout)
	if err != nil || !answer.IsOK || answer.State == nil {
		reason, _ := os.ReadFile(files.ExitReason)
		if len(reason) == 0 {
			reason = []byte("session hold ended without an exit record")
		}
		return Observed{ShipID: shipID, Status: "exited", ExitReason: string(reason)}, true
	}
	return Observed{ShipID: shipID, Status: "running", IsOtherVersion: answer.State.Version != r.Version}, true
}

// Root is the process the ship's session runs under, its hold, while it runs; 0 otherwise.
func (r Runtime) Root(shipID string) int {
	return r.runningPID(shipID)
}

// List is every ship's session the holds say.
func (r Runtime) List() ([]Observed, error) {
	folders, err := os.ReadDir(r.Sessions)
	if errors.Is(err, os.ErrNotExist) {
		return []Observed{}, nil
	}
	if err != nil {
		return nil, err
	}
	sessions := []Observed{}
	for _, folder := range folders {
		if !shipIDPattern.MatchString(folder.Name()) {
			continue
		}
		if session, ok := r.observed(folder.Name()); ok {
			sessions = append(sessions, session)
		}
	}
	return sessions, nil
}

// Stop ends the ship's hold, and its harness with it, then removes its files.
func (r Runtime) Stop(shipID string) error {
	if pid := r.runningPID(shipID); pid != 0 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
		until := time.Now().Add(stopWait)
		for r.runningPID(shipID) != 0 && time.Now().Before(until) {
			time.Sleep(startPoll)
		}
		if r.runningPID(shipID) != 0 {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	folder := hold.FilesOf(r.Sessions, shipID).Folder
	unlinkScratch(folder)
	return os.RemoveAll(folder)
}

// writeMcpConfig writes the MCP configuration, which holds the session's token, mode 600 whatever mode a file there had: a write keeps the mode of a file that exists.
func writeMcpConfig(path string, config []byte) error {
	if err := os.WriteFile(path, config, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// ScratchName is the scratch folder in a ship's folder: inside the guard's boundary, where a session's TMPDIR points. /tmp stays outside it.
// Releasing the ship removes it with the ship's folder.
const ScratchName = ".scratch"

// MakeScratch makes the ship's scratch folder, for its user only, and answers its path.
func MakeScratch(shipFolder string) (string, error) {
	scratch := filepath.Join(shipFolder, ScratchName)
	if err := os.MkdirAll(scratch, 0o700); err != nil {
		return "", fmt.Errorf("make the scratch folder: %w", err)
	}
	return scratch, nil
}

// scratchLinkRecord is the file in a session's hold folder that names its link and the scratch folder it points at, so its stop
// removes that link and no other.
const scratchLinkRecord = "scratch-link"

// linkNameTries is how many names a start tries before it gives up: a taken name is never reused.
const linkNameTries = 8

// randomLinkName is six random characters of base32: 30 bits, so names short enough for a socket's path rarely meet.
func randomLinkName() string {
	return strings.ToLower(rand.Text()[:6])
}

// pointsAt is whether link is a link to scratch itself.
func pointsAt(link string, scratch string) bool {
	target, err := os.Readlink(link)
	return err == nil && target == scratch
}

// linkScratch makes a new link in links to the ship's scratch folder for the session whose hold folder is folder, and answers its
// path. Its writes land in the scratch folder, inside the guard's boundary, which judges a path as its links resolve. A name taken
// already is never replaced, whoever's it is; a link that does not point at the scratch folder once made is refused. The links of
// ships whose scratch folder is gone are removed.
func (r Runtime) linkScratch(folder string, scratch string) (string, error) {
	if err := os.MkdirAll(r.ScratchLinks, 0o700); err != nil {
		return "", fmt.Errorf("make the scratch links folder: %w", err)
	}
	removeDanglingLinks(r.ScratchLinks)
	name := r.LinkName
	if name == nil {
		name = randomLinkName
	}
	for range linkNameTries {
		link := filepath.Join(r.ScratchLinks, name())
		err := os.Symlink(scratch, link)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("link the scratch folder: %w", err)
		}
		if !pointsAt(link, scratch) {
			return "", fmt.Errorf("link the scratch folder: %s does not point at %s", link, scratch)
		}
		if err := os.WriteFile(filepath.Join(folder, scratchLinkRecord), []byte(link+"\n"+scratch), 0o600); err != nil {
			_ = os.Remove(link)
			return "", fmt.Errorf("record the scratch link: %w", err)
		}
		return link, nil
	}
	return "", fmt.Errorf("link the scratch folder: %d names in %s taken", linkNameTries, r.ScratchLinks)
}

// unlinkScratch removes the link the session whose hold folder is folder made, while it still points at its ship's scratch folder.
func unlinkScratch(folder string) {
	record, err := os.ReadFile(filepath.Join(folder, scratchLinkRecord))
	if err != nil {
		return
	}
	link, scratch, ok := strings.Cut(string(record), "\n")
	if ok && pointsAt(link, scratch) {
		_ = os.Remove(link)
	}
}

// removeDanglingLinks removes each link in links whose target is gone; it removes nothing else.
func removeDanglingLinks(links string) {
	entries, err := os.ReadDir(links)
	if err != nil {
		return
	}
	for _, entry := range entries {
		path := filepath.Join(links, entry.Name())
		if entry.Type()&os.ModeSymlink == 0 {
			continue
		}
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(path)
		}
	}
}

// Start starts the ship's session under a hold of its own, its last one stopped first, and returns once the hold answers.
func (r Runtime) Start(session Start) error {
	if err := r.Stop(session.ShipID); err != nil {
		return err
	}
	files := hold.FilesOf(r.Sessions, session.ShipID)
	if err := os.MkdirAll(files.Folder, 0o700); err != nil {
		return err
	}
	if err := os.Remove(files.GuardProblem); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if r.HeldAs == nil && session.ShipFolder != "" {
		scratch, err := MakeScratch(session.ShipFolder)
		if err != nil {
			return err
		}
		if r.ScratchLinks != "" {
			if scratch, err = r.linkScratch(files.Folder, scratch); err != nil {
				return err
			}
		}
		session.Env = maps.Clone(session.Env)
		if session.Env == nil {
			session.Env = map[string]string{}
		}
		session.Env["TMPDIR"] = scratch
	}
	if r.HeldAs != nil {
		held, err := r.HeldAs(session, files)
		if err != nil {
			return err
		}
		session = held
	}
	words := append(append([]string{}, r.Program...), "hold", session.ShipID, "--sessions", r.Sessions, "--folder", session.Folder, "--harness", session.Harness)
	if path := hold.WorkingTimePath(session.ShipFolder); path != "" {
		if _, err := os.Stat(path); err == nil || session.MeasureWorkingTime {
			words = append(words, "--working-time", path)
		}
	}
	// The token goes in the session's folder, which only its user reads, and the hold reads it there: a command line is anyone's to see.
	if token := session.ProxyToken; token != nil {
		if err := proxytoken.Write(files.Folder, proxytoken.Token{Harness: token.Harness, Token: token.Token}); err != nil {
			return err
		}
		words = append(words, "--proxy-token-variable", token.Variable)
	}
	if mcp := session.Mcp; mcp != nil {
		access := mcp.Access
		if r.McpIdentity != nil {
			if identity, ok := r.McpIdentity(); ok {
				access.FleetID, access.PluginShipID = identity.FleetID, identity.PluginShipID
			}
		}
		if err := mcpproxy.WriteAccess(files.Folder, access); err != nil {
			return err
		}
		if mcp.Config != nil {
			if err := writeMcpConfig(files.McpConfig, mcp.Config); err != nil {
				return err
			}
		}
	}
	for name, value := range session.Env {
		words = append(words, "--env", name+"="+value)
	}
	if len(session.SecretEnv) > 0 {
		if err := hold.WriteSecretEnv(files.SecretEnv, session.SecretEnv); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(session.SecretEnv)) {
			words = append(words, "--secret-env", name)
		}
	}
	words = append(append(words, "--"), session.Command...)
	line := append(append(append([]string{}, r.Launch...), "sh", "-c", detached, "sh"), words...)
	starter := exec.Command(line[0], line[1:]...)
	starter.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if wrote, err := starter.CombinedOutput(); err != nil {
		return fmt.Errorf("the hold of %s did not start: %s ended with %v: %s", session.ShipID, line[0], err, strings.TrimSpace(string(wrote)))
	}
	until := time.Now().Add(startWait)
	for time.Now().Before(until) {
		if answer, err := hold.Call(files.Socket, hold.Request{Call: "state"}, callTimeout); err == nil && answer.IsOK {
			return nil
		}
		// A hold whose harness ended at once has ended too: its exit is seen in the next list.
		if _, err := os.Stat(files.PID); err == nil && r.runningPID(session.ShipID) == 0 {
			if reason, err := os.ReadFile(files.GuardProblem); err == nil && len(reason) > 0 {
				return &guard.DisabledError{Reason: string(reason)}
			}
			return nil
		}
		time.Sleep(startPoll)
	}
	return fmt.Errorf("the hold of %s did not answer within %s of its start", session.ShipID, startWait)
}

// Interrupt stops the session's busy turn, which the hold may wait for as long as an interrupted turn takes.
func (r Runtime) Interrupt(shipID string) error {
	return r.must(shipID, hold.Request{Call: "interrupt"}, hold.InterruptWait+callTimeout)
}

func (r Runtime) must(shipID string, request hold.Request, timeout time.Duration) error {
	answer, err := hold.Call(hold.FilesOf(r.Sessions, shipID).Socket, request, timeout)
	if err != nil {
		return err
	}
	if !answer.IsOK {
		if answer.GuardProblem != "" {
			return &guard.DisabledError{Reason: answer.GuardProblem}
		}
		return fmt.Errorf("the hold of %s refused %s: %s", shipID, request.Call, answer.Error)
	}
	return nil
}

// Send sends the line to the ship's session. A hold of a harness with a process per turn starts the line's turn once the last turn's process has ended, which it waits for as long as for an interrupted turn.
func (r Runtime) Send(shipID string, line string) error {
	return r.must(shipID, hold.Request{Call: "send", Line: line}, hold.InterruptWait+callTimeout+guard.Deadline)
}
