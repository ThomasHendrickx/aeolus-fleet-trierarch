// Command aeolus-trierarch is the Go trierarch (docs/design/trierarch-binary.md):
// one binary with no Node, built beside today's trierarch part by part
// against the contract suite. See internal/cli for its commands.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/activity"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/approval"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/attestation"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/claudecode"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cli"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloud"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/codex"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/container"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/copilot"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/crew"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/detection"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/folderprocess"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardrules"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/hold"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/keys"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/logfile"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/machineload"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mask"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpconfiguration"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mcpproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/modelproxy"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/notices"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/peer"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/permissions"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/plugin"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/receiving"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/release"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/runpass"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/secrets"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/seen"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/selfreport"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/service"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/servicelog"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/shipsocket"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/state"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/timings"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trash"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trust"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trusted"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/usage"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/workspace"

	"golang.org/x/term"
)

func main() {
	// Guard check is a session's hook: its deadline holds from its first instruction, before anything a trierarch does as it starts.
	if cli.IsGuardCheck(os.Args[1:]) {
		guardCheckMain(os.Args[1:])
	}
	if slices.Equal(os.Args[1:], []string{"guard", "watchdog"}) {
		program, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		os.Exit(codex.GuardWatchdog(context.Background(), program, os.Stdin, os.Stderr))
	}
	if slices.Equal(os.Args[1:], []string{"guard", "probe-mcp"}) {
		if err := codex.GuardProbeMCP(os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	program, err := os.Executable()
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	if resolved, err := filepath.EvalSymlinks(program); err == nil {
		program = resolved
	}
	stop := make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, syscall.SIGINT)
	go func() {
		<-signals
		close(stop)
	}()
	environ := os.Environ()
	// The timings are the production values unless the contract suite's test timing setting shortens them.
	timed := timings.Of(environ)
	at := paths.Of(home, "")
	capLog(at.Logs)
	reachability := &state.FleetReachability{Path: at.FleetLastReached}
	fleetClient := func(kept crew.File) fleet.Client {
		return fleet.Client{URL: kept.FleetURL, CrewToken: kept.CrewToken, OnAnswer: func() {
			if err := reachability.Record(time.Now()); err != nil {
				logLine("Could not keep the last fleet answer: " + err.Error())
			}
		}}
	}
	machine := cli.Machine{
		Environ:               environ,
		HomeDirectory:         home,
		Platform:              runtime.GOOS,
		ManagedSettings:       claudecode.ManagedSettings(),
		PID:                   os.Getpid(),
		IsClaudeCodeInstalled: claudecode.IsInstalled,
		IsClaudeCodeSignedIn:  claudecode.IsSignedIn,
		IsSsMissing: func() bool {
			_, err := exec.LookPath("ss")
			return runtime.GOOS == "linux" && err != nil
		},
		ClaudeCode: func(homeDirectory string, configDirectory string) cli.ClaudeCode {
			return claudecode.Of(homeDirectory, configDirectory)
		},
		IsCodexInstalled:   codex.IsInstalled,
		IsCodexSignedIn:    codex.IsSignedIn,
		IsCopilotInstalled: func() bool { _, err := exec.LookPath("copilot"); return err == nil },
		IsCursorInstalled: func() bool {
			_, err := exec.LookPath("cursor-agent")
			if err == nil {
				return true
			}
			_, err = exec.LookPath("agent")
			return err == nil
		},
		OpenTerminal: func() (io.ReadWriteCloser, error) { return os.OpenFile("/dev/tty", os.O_RDWR, 0) },
		Codex:        func() cli.Codex { return codex.AppServer{Program: "codex", Version: cli.Version} },
		Service: func(at paths.Paths) cli.ServiceManager {
			if runtime.GOOS == "darwin" {
				return service.Launchd{HomeDirectory: home, Logs: at.Logs, Program: program, Environment: service.Environment(environ), UID: os.Getuid(), Exec: service.Run, Sleep: func() { time.Sleep(time.Second) }}
			}
			return service.Systemd{HomeDirectory: home, Logs: at.Logs, Program: program, Environment: service.Environment(environ), Exec: systemctl}
		},
		Register:    fleet.Register,
		IsLeaseHeld: fleet.IsLeaseHeld,
		Sleep:       func() { time.Sleep(time.Second) },
		Stop:        stop,
		ShipName:    func(url, token string) (string, error) { return (fleet.Client{URL: url, CrewToken: token}).Name() },
		CoreVersionRefusal: func(fleetURL string) string {
			return fleet.CoreVersionRefusal(fleetURL, cli.Version, fleet.MinimumCoreVersion)
		},
		ContainerHost: func(modelToken string) container.Host { return container.Machine{ModelToken: modelToken} },
		NewPass: func(at paths.Paths, kept crew.File, configuration config.Configuration) (func(ctx context.Context, isKeyCutOff bool) error, error) {
			return newPass(at, kept, configuration, home, program, timed.FirstRestartDelay, fleetClient(kept))
		},
		PassEvery:     timed.PassInterval,
		InitStableFor: timed.InitStability,
		OwnShip: func(kept crew.File) receiving.Ship {
			return fleetClient(kept)
		},
		Trusted: func(at paths.Paths, configuration config.Configuration) receiving.Keeper {
			return trustedRepositories(at, configuration, home)
		},
		McpConfiguration: heldMcpConfigurationOf,
		GuardRules: func(at paths.Paths, identity guardrules.Identity) receiving.GuardKeeper {
			return &guardrules.Keeper{Identity: identity, Store: guardfile.Store{Guards: at.Guard}}
		},
		McpFleet: func(kept crew.File) cli.McpFleet {
			return fleetClient(kept)
		},
		Sessions: func(at paths.Paths) cli.Sessions {
			// A configuration that cannot be read runs no session in a container.
			configured, _ := config.Load(at.Config)
			return sessionRuntime(at, program, configured)
		},
		Log:        logLine,
		ReadKey:    readKey,
		ReadSecret: func() (string, error) { data, err := io.ReadAll(os.Stdin); return string(data), err },
		CheckKey: func(harness string, key string) keys.Checked {
			return keys.Check(harness, key, "")
		},
		CheckNow: checkNow,
		Program:  program,
		Releases: func() cli.Releases { return releases(environ) },
		Plugins: func() cli.Plugins {
			return plugins{home: home, env: environment()}
		},
		Trierarch: runTrierarch,
		ServiceLog: func(at paths.Paths) servicelog.Log {
			return servicelog.Of(runtime.GOOS, filepath.Join(at.Logs, "trierarch.log"), servicelog.RunProgram, servicelog.StreamProgram, 500*time.Millisecond)
		},
		Print:      func(line string) { fmt.Fprintln(stdout, line) },
		IsTerminal: isTerminal(os.Stdout),
		StartedAt:  startedAt,
		Stdin:      os.Stdin,
		Stderr:     os.Stderr,
		CloudSignedIn: func() (bool, error) {
			return claudeProgram(environ).SignedIn(context.Background())
		},
		NewCloudPass: func(at paths.Paths, kept crew.File, configuration cloud.Configuration, configurationFile string) (func(ctx context.Context) error, error) {
			return newCloudPass(at, kept, configuration, configurationFile, timed, environ, trustedClone(home))
		},
		CloudTrusted: func(at paths.Paths) receiving.Keeper { return cloudTrustedRepositories(at) },
		StartCloud:   func() (cli.CloudProcess, error) { return startCloud(program, environ) },
		ParentGone:   parentGoneOf(environ, os.Args[1:], os.Stdin),
		Detect: func(at paths.Paths, harnesses []string, by detection.By) (detection.Detected, error) {
			warn := func(line string) { fmt.Fprintln(os.Stderr, line) }
			configured, _ := config.Load(at.Config)
			return detectionOf(at, environment(), home, program, warn, configured).Detect(context.Background(), harnesses, by)
		},
	}
	output, code := cli.Main(os.Args[1:], machine)
	// While the trierarch is down a session's call gets no answer, as when the fleet is down (decision 0026).
	if opened != nil {
		opened.CloseAll()
	}
	if permissionCloser != nil {
		_ = permissionCloser.Close()
	}
	if output != "" {
		fmt.Fprintln(stdout, output)
	}
	os.Exit(code)
}

// releaseSource is the GitHub Release of this system and chip upgrade takes a version from; AEOLUS_TRIERARCH_RELEASES_URL and AEOLUS_TRIERARCH_TRUSTED_ROOT name another API and trusted root, as the contract suite's.
type releaseSource struct {
	source release.Source
	// refusal is why no release is taken: a trusted root that could not be read.
	refusal error
}

func releases(environ []string) releaseSource {
	env := map[string]string{}
	for _, entry := range environ {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	source := release.Source{API: release.GitHub, Repository: release.Repository, Trusted: attestation.PublicGood(), Client: &http.Client{Timeout: 5 * time.Minute}, Fallback: &http.Client{Timeout: 5 * time.Minute, Transport: http1Only()}}
	if api := env["AEOLUS_TRIERARCH_RELEASES_URL"]; api != "" {
		source.API = strings.TrimSuffix(api, "/")
	}
	if file := env["AEOLUS_TRIERARCH_TRUSTED_ROOT"]; file != "" {
		text, err := os.ReadFile(file)
		if err != nil {
			return releaseSource{refusal: fmt.Errorf("read the trusted root AEOLUS_TRIERARCH_TRUSTED_ROOT names: %w", err)}
		}
		trusted, err := attestation.ParseTrustedRoot(text)
		if err != nil {
			return releaseSource{refusal: err}
		}
		source.Trusted = trusted
	}
	return releaseSource{source: source}
}

// http1Only is the default transport with HTTP/2 off, for the release download's second try on a network that stalls HTTP/2.
func http1Only() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = false
	// Race both address families on each fresh retry: a family can accept a
	// connection yet stop carrying the body. Do not reuse that connection.
	transport.DialContext = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, FallbackDelay: time.Nanosecond}).DialContext
	transport.DisableKeepAlives = true
	// The clone carries the h2 the default transport offered in its TLS handshake: a server would pick it and this transport cannot speak it.
	transport.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
	transport.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	return transport
}

func (r releaseSource) Latest() (string, error) {
	if r.refusal != nil {
		return "", r.refusal
	}
	return r.source.Latest(context.Background())
}

func (r releaseSource) Fetch(version string) ([]byte, error) {
	if r.refusal != nil {
		return nil, r.refusal
	}
	return r.source.Fetch(context.Background(), version, runtime.GOOS, runtime.GOARCH)
}

// plugins is the aeolus-fleet plugin of Claude Code and of Codex, as upgrade updates it.
type plugins struct {
	home string
	env  map[string]string
}

func (p plugins) Update(harness string, tag string) error {
	switch harness {
	case "claude-code":
		return p.claudeUpdate().Update(tag)
	case "codex":
		return p.codexUpdate().Update(tag)
	case "copilot":
		return copilot.PluginInstall{Program: "copilot", Home: p.env["COPILOT_HOME"]}.Install(tag)
	}
	return fmt.Errorf("the plugin for %s is not updated by upgrade", harness)
}

func (p plugins) claudeUpdate() claudecode.PluginUpdate {
	return claudecode.PluginUpdateOf(p.home, p.env["CLAUDE_CONFIG_DIR"])
}

func (p plugins) codexUpdate() codex.PluginUpdate {
	running := paths.Of(p.home, "").Running
	return codex.PluginUpdateOf(p.home, p.env["CODEX_HOME"], func() int { return cli.RunningPID(running) })
}

func (p plugins) Version(harness string) string {
	switch harness {
	case "claude-code":
		found, err := plugin.Find(p.home, p.env)
		if err != nil {
			return ""
		}
		return claudecode.PluginVersion(found.Root)
	case "codex":
		found, err := plugin.FindCodex(p.home, p.env)
		if err != nil {
			return ""
		}
		return codex.PluginVersion(found.Root)
	case "copilot":
		return copilot.PluginVersion(plugin.FindCopilot(p.home, p.env).Root)
	}
	return ""
}

// runTrierarch runs a trierarch file with the words, as the plugin step of an upgrade when isPluginStep: its stdout and its exit status, 127 when it could not run at all.
func runTrierarch(program string, isPluginStep bool, words ...string) (string, int) {
	command := exec.Command(program, words...)
	command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool { return strings.HasPrefix(entry, cli.PluginStepVariable+"=") })
	if isPluginStep {
		command.Env = append(command.Env, cli.PluginStepVariable+"=1")
	}
	var stderr strings.Builder
	command.Stderr = &stderr
	output, err := command.Output()
	var exited *exec.ExitError
	switch {
	case err == nil:
		return string(output), 0
	case errors.As(err, &exited):
		return string(output) + stderr.String(), exited.ExitCode()
	default:
		return err.Error(), 127
	}
}

// opened are the ships' sockets run opened, closed once it ends.
var opened *shipsocket.Sockets
var permissionCloser io.Closer

// shipSockets are each ship's socket for its session's fleet calls, with its crew token from the state at each call (decision 0026). A caller is allowed only under the ship's own hold, or under the trierarch itself, as its aeolus-push.sh, or, in containers, stating its session's socket token, as a process in a VM must (#729). In containers, the socket answers its session's guard check too, on the host (#631); a host session runs guard check itself.
func shipSockets(at paths.Paths, fleetURL string, running runningSessions) *shipsocket.Sockets {
	store := state.File{Path: at.State}
	trierarch := os.Getpid()
	var guardCheck func(ctx context.Context, shipID string, input io.ReadCloser) guard.Answer
	if inContainers, ok := running.(container.Runtime); ok {
		guardCheck = cli.ContainerGuardCheck(at, inContainers)
	}
	return shipsocket.New(shipsocket.Options{
		GuardCheck: guardCheck,
		Root:       at.Sockets,
		FleetURL:   fleetURL,
		CrewTokenOf: func(shipID string) string {
			saved, err := store.Load()
			if err != nil {
				return ""
			}
			return saved.Entries[shipID].CrewToken
		},
		MayCall: func(shipID string, pid int) bool {
			roots := []int{trierarch}
			if root := running.Root(shipID); root != 0 {
				roots = append(roots, root)
			}
			return pid > 0 && peer.IsUnder(pid, roots)
		},
		SocketTokenOf: func(shipID string) string {
			if _, ok := running.(container.Runtime); !ok {
				return ""
			}
			return container.SocketTokenOf(at.Sessions, shipID)
		},
		Log: logLine,
	})
}

// held is the trusted repositories this process holds, loaded once and shared by the receiving loop that accepts a list and the passes that offer, report and crew from it.
var (
	held     *trusted.File
	holdOnce sync.Once
)

// trustedRepositories are the trusted repositories the trierarch plugin sent last (aeolus-fleet#384): each one's clone is trusted as the list arrives, as adding a place trusts it (#381).
func trustedRepositories(at paths.Paths, configuration config.Configuration, home string) *trusted.File {
	holdOnce.Do(func() {
		env := environment()
		held = &trusted.File{Path: at.TrustedRepositories, ClonesRoot: at.Repositories, TrustClones: func(clones []string) error {
			if _, ok := configuration.Harnesses["claude-code"]; ok {
				setup := claudecode.Of(home, env["CLAUDE_CONFIG_DIR"])
				for _, clone := range clones {
					if err := setup.Trust(clone); err != nil {
						return err
					}
				}
			}
			if _, ok := configuration.Harnesses["codex"]; ok && len(clones) > 0 {
				// As add does: a clone Codex does not trust is not offered until it does (#381).
				if err := (codex.AppServer{Program: "codex", Version: cli.Version}).Trust(clones); err != nil {
					logLine("Codex does not trust the trusted repositories' clones: " + err.Error())
				}
			}
			return nil
		}}
		held.Load()
	})
	return held
}

// heldMcpConfiguration is the fleet's MCP configuration this process holds, made once and shared by the receiving loop that applies it and the passes that offer, report and crew from it; run loads it for its fleet and plugin ship before its first pass.
var (
	heldMcpConfiguration     *mcpconfiguration.File
	holdMcpConfigurationOnce sync.Once
)

// heldMcpConfigurationOf is the fleet's MCP configuration the trierarch applied last.
func heldMcpConfigurationOf(at paths.Paths) *mcpconfiguration.File {
	holdMcpConfigurationOnce.Do(func() {
		heldMcpConfiguration = &mcpconfiguration.File{Path: at.McpConfiguration}
	})
	return heldMcpConfiguration
}

// harnessesThatAddMcpServers are the harnesses a session can be started with crew-time MCP servers (decision M4), on the runtime configured, and which servers each can add: Claude Code, on the host and in a container, every server; Codex, on the host only, as it is offered, every server whose name it can name; Copilot, on the host only, as it is offered, every server, its configuration being JSON. A harness that cannot offers no server, so a request naming one is given back.
func harnessesThatAddMcpServers(configured *config.Runtime) map[string]func(name string) bool {
	adds := map[string]func(name string) bool{"claude-code": func(string) bool { return true }}
	if !isInContainers(configured) {
		adds["codex"] = codex.CanAddMcpServer
		adds["copilot"] = func(string) bool { return true }
	}
	return adds
}

// modelProxy is the model proxy on this machine (headless H16), started as a hold is.
func modelProxy(at paths.Paths, program string) modelproxy.Runtime {
	return modelproxy.Runtime{Folder: at.Proxy, Sessions: at.Sessions, Keys: at.Keys, McpConfiguration: at.McpConfiguration, Program: []string{program}, Version: cli.Version, Launch: sessions.Launch(runtime.GOOS, os.Getenv("INVOCATION_ID"), sessions.SystemdVersion())}
}

// readKey is the key piped in, or typed at a terminal, asked on stderr so stdout holds the answer alone, and not shown as typed.
func readKey() (string, error) {
	info, err := os.Stdin.Stat()
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		typed, err := io.ReadAll(os.Stdin)
		return string(typed), err
	}
	fmt.Fprint(os.Stderr, "API key (not shown): ")
	echo := func(flag string) {
		stty := exec.Command("stty", flag)
		stty.Stdin = os.Stdin
		_ = stty.Run()
	}
	echo("-echo")
	defer func() {
		echo("echo")
		fmt.Fprintln(os.Stderr)
	}()
	return bufio.NewReader(os.Stdin).ReadString('\n')
}

// checkNow has the model proxy check the harness's key at once (K10): its state after; false when the proxy does not run.
func checkNow(at paths.Paths, harness string) (keys.StateAt, bool) {
	address, ok := modelproxy.Runtime{Folder: at.Proxy}.URL()
	if !ok {
		return keys.StateAt{}, false
	}
	client := http.Client{Timeout: time.Minute}
	answer, err := client.Post(address+modelproxy.CheckPath+harness, "application/json", nil)
	if err != nil {
		return keys.StateAt{}, false
	}
	defer answer.Body.Close()
	var key keys.StateAt
	if answer.StatusCode != http.StatusOK || json.NewDecoder(answer.Body).Decode(&key) != nil || key.State == "" {
		return keys.StateAt{}, false
	}
	return key, true
}

// stdout and stderr are the process's own, capped where launchd writes them to the log file; the journal caps itself.
var (
	stdout io.Writer = os.Stdout
	stderr io.Writer = os.Stderr
)

func capLog(logs string) {
	file := filepath.Join(logs, "trierarch.log")
	if logfile.IsWritingTo(os.Stdout, file) {
		stdout = logfile.Capped{File: file, Out: os.Stdout, Now: time.Now}
	}
	if logfile.IsWritingTo(os.Stderr, file) {
		stderr = logfile.Capped{File: file, Out: os.Stderr, Now: time.Now}
	}
}

func logLine(line string) {
	fmt.Fprintf(stderr, "%s %s\n", time.Now().UTC().Format(time.RFC3339), line)
}

// runningSessions are the sessions as the passes, the harnesses and the ships' sockets reach them, on either runtime.
type runningSessions interface {
	List() ([]sessions.Observed, error)
	Stop(shipID string) error
	Start(session sessions.Start) error
	Send(shipID string, line string) error
	Interrupt(shipID string) error
	// Root is the process the ship's session runs under, 0 when it runs not.
	Root(shipID string) int
}

// keptGuardRules are the guard rules kept in the state folder, as a pass asks which settings version a ship's rules are of.
type keptGuardRules struct{ store guardfile.Store }

func (k keptGuardRules) KeptVersion(ctx context.Context, shipID string) (int, bool, error) {
	return k.store.KeptVersion(ctx, shipID)
}

func (k keptGuardRules) Forget(ctx context.Context, shipID string) error {
	return k.store.Forget(ctx, shipID)
}

// sessionImage is the session image release.yml publishes with each version (decision 0011, 0039).
const sessionImage = "ghcr.io/thomashendrickx/aeolus-session"

// scratchLinksOn is the folder of the short links a host session's TMPDIR names on platform: on macOS only, where a socket's path
// has 104 bytes and one under the scratch folder passes them (#731). Elsewhere none: TMPDIR is the scratch folder itself.
func scratchLinksOn(platform string, at paths.Paths) string {
	if platform != "darwin" {
		return ""
	}
	return at.ScratchLinks
}

// sessionRuntime is what the configuration's session runtime picks (decision 0039): each session under a hold, the trierarch program run as `hold`, in a systemd scope of its own under the service; in containers, a container per ship that its hold runs, from the image of the trierarch's own version, with the configured binary and caps and the machine's model token. A session started with MCP servers is bound to the fleet and plugin ship of the MCP configuration applied.
func sessionRuntime(at paths.Paths, program string, configuration config.Configuration) runningSessions {
	configured := configuration.Runtime
	holds := sessions.Runtime{Sessions: at.Sessions, Program: []string{program}, Version: cli.Version, Launch: sessions.Launch(runtime.GOOS, os.Getenv("INVOCATION_ID"), sessions.SystemdVersion()), BootedAt: sessions.BootedAt, ScratchLinks: scratchLinksOn(runtime.GOOS, at)}
	holds.McpIdentity = heldMcpConfigurationOf(at).Identity
	if !isInContainers(configured) {
		return holds
	}
	return container.Runtime{Holds: holds, Binary: configured.Binary, Image: sessionImage + ":" + cli.Version, ModelToken: at.ModelToken, ProxyURL: modelproxy.Runtime{Folder: at.Proxy}.URL, Homes: at.Homes, Sockets: at.Sockets, ShipsRoot: shipsPlaceOf(at, configuration), Memory: configured.Memory, Cpus: configured.Cpus}
}

// folderProcessesOf are the processes running in a folder, stopped before an orphan worktree is read and removed; in containers, only once no container works in it.
func folderProcessesOf(configured *config.Runtime) runpass.FolderProcesses {
	if !isInContainers(configured) {
		return folderprocess.Stopper{}
	}
	return container.FolderProcesses{Runtime: container.Runtime{Binary: configured.Binary}, Host: folderprocess.Stopper{}}
}

// shipsPlaceOf is the place of every ship's folder: the configuration's shipsRoot, else `ships/` in the trierarch's folder.
func shipsPlaceOf(at paths.Paths, configuration config.Configuration) string {
	if configuration.ShipsRoot != "" {
		return configuration.ShipsRoot
	}
	return at.Ships
}

// trashOf is the trash beside the ships' folders under each root, beside each repository's clones under it and beside the homes of the
// ships crewed before the ship folders, emptied every pass: within the runtime's user namespace too in containers, by the host's own
// removal alone on the host.
func trashOf(roots []string, at paths.Paths, configured *config.Runtime) trash.Trash {
	beside := func() []string {
		found := []string{}
		for _, root := range roots {
			if root == "" {
				continue
			}
			found = append(found, root)
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if entry.IsDir() && entry.Name() != trash.FolderName {
					found = append(found, filepath.Join(root, entry.Name()))
				}
			}
		}
		if homes := homesOf(at, configured); homes != "" {
			found = append(found, homes)
		}
		return found
	}
	if !isInContainers(configured) {
		return trash.Trash{Beside: beside}
	}
	return trash.Trash{Beside: beside, Unshare: container.Runtime{Binary: configured.Binary}.RemoveWithinUserNamespace}
}

// moveWithinUserNamespaceOf moves a clone or a ship's home to the trash within the runtime's user namespace in containers, where the
// host user cannot give its own top its write; nil on the host.
func moveWithinUserNamespaceOf(configured *config.Runtime) func(from string, to string) error {
	if !isInContainers(configured) {
		return nil
	}
	return container.Runtime{Binary: configured.Binary}.MoveWithinUserNamespace
}

func isInContainers(configured *config.Runtime) bool {
	return configured != nil && configured.Kind == "container"
}

// homesOf is where each ship crewed before the ship folders has a home of its own, in containers (decision 0039); none on the host, where
// every session shares the user's. A ship crewed fresh has its home in its ship's folder.
func homesOf(at paths.Paths, configured *config.Runtime) string {
	if !isInContainers(configured) {
		return ""
	}
	return at.Homes
}

func environment() map[string]string {
	env := map[string]string{}
	for _, entry := range os.Environ() {
		if name, value, ok := strings.Cut(entry, "="); ok {
			env[name] = value
		}
	}
	return env
}

// newPass is one pass of the run loop with this machine's adapters: the fleet over /api/v1 with the trierarch's crew token, the harnesses the configuration offers, worktrees of the configured repositories, and the state file.
func newPass(at paths.Paths, kept crew.File, configuration config.Configuration, home string, program string, firstRestartDelay time.Duration, client fleet.Client) (func(ctx context.Context, isKeyCutOff bool) error, error) {
	env := environment()
	pastaMissing, pastaErr := checkPastaAppArmor(container.Machine{}, runtime.GOOS, "/")
	if pastaErr != nil {
		logLine("Could not check the pasta AppArmor profile: " + pastaErr.Error())
	}
	pastaNotice := &pastaOwnerNotice{Fleet: client, ShipID: kept.ShipID, Key: "trierarch:pasta-apparmor:" + newLaunchID()}
	// Detected again only for a harness whose version changed since (#365); the operator's own options win.
	detect := detectionOf(at, env, home, program, logLine, configuration)
	detected, err := detect.Detect(context.Background(), slices.Sorted(maps.Keys(configuration.Harnesses)), detection.ByStart)
	if err != nil {
		return nil, err
	}
	tellDetectionProblems(client, detected)
	for _, harness := range detection.ModelOptionsIgnored(configuration) {
		logLine(harness + ": the configuration's model option is ignored: model ids come from detection only (#382); remove it")
	}
	offers := &offers{configured: configuration, detected: detected}
	// What detection keeps from here on reaches the offers in the order it is kept, so an older snapshot never replaces a newer one (#333).
	detect.Given = offers.set
	configured := configuration
	configuration = detection.Offered(configuration, detected)
	// The trusted repositories the trierarch plugin sent last change while the trierarch runs: each pass and report reads them afresh (aeolus-fleet#384).
	held := trustedRepositories(at, configured, home)
	withTrusted := func(base config.Configuration) config.Configuration {
		return trusted.WithRepositories(base, held.Current(), held.CloneOf)
	}
	clones := trusted.Clones{Root: at.Repositories, URLOf: func(name string) string {
		if _, isConfigured := configured.Repositories[name]; isConfigured {
			return ""
		}
		for _, repository := range held.Current() {
			if repository.Name == name {
				return repository.URL
			}
		}
		return ""
	}}
	ask := &trusted.Ask{Fleet: client, PluginShipID: kept.PluginShipID, Log: logLine}
	applied := heldMcpConfigurationOf(at)
	askConfiguration := &mcpconfiguration.Ask{Fleet: client, File: applied, Log: logLine}
	// run made the key before the first pass: a machine set up before there was one has one now.
	sealingKey, err := secrets.LoadOrMake(at.SealingKey)
	if err != nil {
		return nil, err
	}
	running := sessionRuntime(at, program, configuration)
	proxy := modelProxy(at, program)
	harnesses, offeredHarnesses, err := harnessesOf(configuration, at, env, home, program, running, proxy, offers)
	if err != nil {
		return nil, err
	}

	// The MCP servers each harness offers, read afresh: the configuration changes while the trierarch runs. A server whose credential is not held is offered by none.
	offeredServers := func() (map[string][]string, map[string]bool) {
		current, _ := applied.Current()
		return mcpServersOffered(context.Background(), current, offeredHarnesses, configuration.Runtime)
	}
	// Every ship's folder is under the place of ships/; the worktrees of the ships crewed before the ship folders stay under the worktree
	// root they were made in: under a configured place of ships/, else the old default beside ships/.
	root, before := shipsPlaceOf(at, configuration), ""
	if configuration.ShipsRoot == "" {
		before = at.Worktrees
	}
	// Made before the first crew, so the disk it is on is read from the first pass (machine load).
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	// The places a pass makes workspaces in and offers: the configured ones and the trusted repositories beside them.
	placesOf := func() (workspace.Places, []string, []string) {
		offered := withTrusted(configuration)
		places := workspace.Places{Root: root, Before: before, Repositories: map[string]string{}, Folders: map[string]string{}, Clone: clones.WhenMissing, ClonedPath: clones.ClonedPath, IsByRealPath: isInContainers(configuration.Runtime), IsClone: isInContainers(configuration.Runtime), MoveWithinUserNamespace: moveWithinUserNamespaceOf(configuration.Runtime)}
		repositories, folders := []string{}, []string{}
		for name, repository := range offered.Repositories {
			places.Repositories[name] = repository.Path
			repositories = append(repositories, name)
		}
		for name, folder := range offered.Folders {
			places.Folders[name] = folder.Path
			folders = append(folders, name)
		}
		return places, repositories, folders
	}
	places, repositories, folders := placesOf()
	logins := keys.Logins{Configured: configuration.Logins, States: keys.States{Keys: at.Keys, File: modelproxy.FilesOf(at.Proxy).KeyStates}, Subscriptions: map[string]keys.Subscription{
		// What each harness reads itself, checked before a session starts on its subscription (api keys K6).
		"claude-code": claudecode.Subscription{Settings: configuration.Harnesses["claude-code"], Managed: claudecode.ManagedSettings(), User: claudecode.UserSettings(home, env["CLAUDE_CONFIG_DIR"])},
		"codex":       codex.Subscription{},
	}}
	opened = shipSockets(at, kept.FleetURL, running)
	load := &machineload.Reader{Source: machineload.System{WorktreeRoot: root}, Now: time.Now, Log: logLine}
	saved := state.File{Path: at.State}
	approvals := &approval.Approvals{
		Store: approval.Files{Guards: at.Guard},
		Owners: approval.Whoami{URL: kept.FleetURL, TokenOf: func(ship string) string {
			state, err := saved.Load()
			if err != nil {
				return ""
			}
			return state.Entries[ship].CrewToken
		}},
		Asker: approval.PluginAsker{Session: func(ship string) (approval.Session, error) {
			current, err := saved.Load()
			if err != nil {
				return approval.Session{}, err
			}
			entry, ok := current.Entries[ship]
			if !ok {
				return approval.Session{}, errors.New("the ship is no longer crewed")
			}
			harness, ok := harnesses[entry.Harness].(interface {
				ApprovalSession(reconciler.Entry) approval.Session
			})
			if !ok {
				return approval.Session{}, fmt.Errorf("%s asks no approvals", entry.Harness)
			}
			return harness.ApprovalSession(entry), nil
		}},
		Now:   time.Now,
		NewID: approval.NewUUID,
		// Read at each request: what leaves the computer is masked with the credentials held now; a masker that cannot read them shows nothing.
		Mask: func(text string) string {
			masker, err := mask.Load(context.Background(), at)
			if err != nil {
				logLine(fmt.Sprintf("Approval text not masked, so not shown: %v", err))
			}
			return masker.Line(text)
		},
		Background: func(read func()) { go read() },
		Activity: func(ship, kind, tool string, when time.Time) {
			// The interval the run pass states with the activity it writes.
			const intervalSeconds = 30
			if err := client.ReportActivity(intervalSeconds, []fleet.ShipActivity{{ShipID: ship, Activity: activity.Activity{Kind: kind, Tool: tool, At: when}}}); err != nil {
				logLine(fmt.Sprintf("The %s activity of %s was not reported: %v", kind, ship, err))
			}
		},
		Log: logLine,
	}
	permissionChannel, err := permissions.Listen(filepath.Join(at.Proxy, permissions.Socket), func(ship, token string) bool { return mcpproxy.AuthorizesPermission(at.Sessions, ship, token) }, approvals)
	if err != nil {
		return nil, fmt.Errorf("open permission channel: %w", err)
	}
	permissionCloser = permissionChannel
	// The configuration as its file gives it, as the failed starts keep it: another one than the machine stopped offering itself with offers it again (#853).
	configurationText, err := json.Marshal(configured)
	if err != nil {
		return nil, err
	}
	// Every running crew status states the ship's approvals, as core reads one without them as unknown.
	client.Approvals = func(shipID string) (approval.Status, bool) {
		status, err := approvals.Status(shipID)
		return status, err == nil
	}
	guardStore := guardfile.Store{Guards: at.Guard}
	pass := runpass.Pass{
		Approvals:         approvals,
		Paths:             at,
		Seen:              seen.File{Path: filepath.Join(at.Home, "seen.json")},
		Fleet:             client,
		Sessions:          running,
		Harnesses:         harnesses,
		GuardRules:        keptGuardRules{store: guardStore},
		GuardStatuses:     guardStore,
		GuardReports:      client,
		ToolCalls:         guardStore,
		Workspace:         places,
		FolderProcesses:   folderProcessesOf(configuration.Runtime),
		Store:             saved,
		Log:               logLine,
		Now:               time.Now,
		FirstRestartDelay: firstRestartDelay,
		NewLaunchID:       newLaunchID,
		FleetURL:          kept.FleetURL,
		Sockets:           opened,
		Offered:           offeredHarnesses,
		Repositories:      repositories,
		Folders:           folders,
		RunningCap:        configuration.Caps.Running,
		ConfigurationFile: string(configurationText),
		Logins:            logins,
		// The model proxy runs while any harness holds an API key (headless H16); a pass starts it again when it is gone.
		Proxy: proxy,
		Keys:  keys.Files{Folder: at.Keys},
		// A harness's version as detection found it, for the notice of a refused model.
		VersionOf: offers.version,
		// What the machine offers changes while it runs, as sessions refuse models (#382): each pass reads it afresh.
		Offers: offers.options,
		// A harness's models are confirmed again once a day and before a request for a model it does not list is given back (#333): the vendor adds models to a harness without a new version.
		ConfirmModels:   confirmModelsOf(detect),
		ModelsConfirmed: map[string]int{},
		ConfirmDue:      confirmDue(detect, slices.Sorted(maps.Keys(configuration.Harnesses))),
		RefuseModel: func(harness string, model string) error {
			return detect.Refuse(context.Background(), harness, model, time.Now())
		},
		// The machine's memory and disk, read each minute; argo is told once when one is low (#400).
		Load:  load,
		Trash: trashOf([]string{root, before}, at, configuration.Runtime),
	}
	// What each harness trusts is read from its own files at each report (#381).
	trustReaders := map[string]func() map[string]bool{
		"claude-code": claudecode.Of(home, env["CLAUDE_CONFIG_DIR"]).TrustedFolders,
		"codex":       func() map[string]bool { return codex.TrustedFolders(codex.HomeOf(home, env["CODEX_HOME"])) },
		"copilot":     func() map[string]bool { return trust.Everything(withTrusted(configuration))() },
	}
	// The harnesses as offered now, and what each trusts and still asks to accept, are read at each pass (#381, #403).
	pass.Configuration = func() map[string]config.Harness {
		offered, _ := offers.current()
		return offered.Harnesses
	}
	pass.McpServers = func() map[string][]string {
		servers, _ := offeredServers()
		return servers
	}
	pass.Trusted = func() map[string]reconciler.Trust {
		offered, _ := offers.current()
		trusted := map[string]reconciler.Trust{}
		for harness, places := range trust.Of(withTrusted(offered), trustReaders) {
			trusted[harness] = reconciler.Trust{Repositories: places.Repositories, Folders: places.Folders}
		}
		// The skip-permissions flag is the operator's consent: bypass permissions mode is accepted before the pass launches (#393).
		if claudeCode, ok := trusted["claude-code"]; ok && !claudecode.KeepSkipPermissionsAccepted(claudecode.UserSettings(home, env["CLAUDE_CONFIG_DIR"]), offered.Harnesses["claude-code"]) {
			claudeCode.UnacceptedFlags = []string{"--dangerously-skip-permissions"}
			trusted["claude-code"] = claudeCode
		}
		return trusted
	}

	read := usageOf(configured, env, home, at, pass.Store)
	read.WorkingTime = func(entry reconciler.Entry, now time.Time) (time.Duration, bool) {
		return (sessions.Runtime{Sessions: at.Sessions}).WorkingTime(entry.ShipID, entry.ShipFolder, now)
	}
	// The usage goes to the trierarch plugin's ship once an hour, and a released ship's last usage before its folder goes.
	sender := &usage.Sender{Harnesses: read.Harnesses, Reader: read, MadeAt: usage.FolderMadeAt, Store: saved, Fleet: client, Prices: read.Prices, Now: time.Now, Log: logLine, TrierarchShipID: kept.ShipID, PluginShipID: kept.PluginShipID}
	pass.SendReleasedUsage = sender.SendReleased
	pass.ReadUsage = read.Read
	reporter := &selfreport.Reporter{
		Fleet:    client,
		Store:    pass.Store,
		Sessions: running,
		// The pass reads the load first; the report takes the one it read.
		Load: load,
		// The harnesses' usage, each part read on its own interval (#353).
		Usage: read,
		Input: func() selfreport.Input {
			offered, detected := offers.current()
			offered = withTrusted(offered)
			var guarded []string
			if harness, ok := harnesses["claude-code"].(claudecode.Harness); ok && harness.HasGuardProof() {
				guarded = append(guarded, "claude-code")
			}
			if harness, ok := harnesses["codex"].(codex.Harness); ok && harness.IsGuarded() {
				guarded = append(guarded, "codex")
			}
			servers, notSignedIn := offeredServers()
			return selfreport.Input{Configuration: offered, Detected: detected, Harnesses: offeredHarnesses, GuardedHarnesses: guarded, Trusted: trust.Of(offered, trustReaders), McpServers: servers, McpServersNotSignedIn: notSignedIn, SealingKey: sealingKey.Public(), Logins: logins, Version: cli.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Now: time.Now(), PastaAppArmorMissing: pastaMissing}
		},
	}
	updaters := plugins{home: home, env: env}
	cleanClaude, cleanCodex := updaters.claudeUpdate(), updaters.codexUpdate()
	// Each pass ends with the trierarch's own report: the first at start, then only when it changed.
	return func(ctx context.Context, isKeyCutOff bool) error {
		ask.Once()
		askConfiguration.Once()
		if err := errors.Join(cleanClaude.RemoveUnusedVersions(), cleanCodex.RemoveUnusedVersions()); err != nil {
			logLine(fmt.Sprintf("Could not remove retired aeolus-fleet plugin folders: %v", err))
		}
		current := pass
		current.ReportBeforeRelease = func() error { return reporter.Report(isKeyCutOff) }
		current.Workspace, current.Repositories, current.Folders = placesOf()
		if err := current.Run(ctx); err != nil {
			return err
		}
		if err := reporter.Report(isKeyCutOff); err != nil {
			var refusal *fleet.Refusal
			if errors.As(err, &refusal) {
				if writeErr := cli.ReportRefused(at.Running, os.Getpid(), refusal.Error()); writeErr != nil {
					logLine(fmt.Sprintf("record refused report: %v", writeErr))
				}
			}
			return err
		}
		if err := cli.ReportAccepted(at.Running, os.Getpid()); err != nil {
			logLine(fmt.Sprintf("record accepted report: %v", err))
		}
		if pastaMissing {
			if err := pastaNotice.Tell(); err != nil {
				logLine("Could not tell the owner about the pasta AppArmor profile: " + err.Error())
			}
		}
		return sender.Send()
	}, nil
}

// usageOf reads the usage of the configured harnesses: Claude Code's from its projects folder and a short turn, Codex's from its session logs in CODEX_HOME, or in ~/.codex.
func usageOf(configured config.Configuration, env map[string]string, home string, at paths.Paths, store usage.Store) *usage.Reader {
	// In containers sessions on the subscription run on the model token, so Claude Code's turn does too (#761).
	modelToken := ""
	if isInContainers(configured.Runtime) {
		modelToken = at.ModelToken
	}
	return &usage.Reader{
		Harnesses: map[string]usage.Harness{
			// In containers each ship's conversations are in its own home (decision 0039).
			"claude-code": &claudecode.Usage{Projects: claudecode.Projects(home, env["CLAUDE_CONFIG_DIR"]), Homes: homesOf(at, configured.Runtime), ModelToken: modelToken, MadeAt: usage.FolderMadeAt, Run: detection.Run, NeutralFolder: detection.NeutralFolder},
			"codex":       &codex.Usage{Sessions: filepath.Join(codex.HomeOf(home, env["CODEX_HOME"]), "sessions"), MadeAt: usage.FolderMadeAt},
		},
		// Each configured harness's subscription, in the adapters' order, the order init writes them in.
		Configured: slices.DeleteFunc(slices.Clone(adapters), func(name string) bool {
			_, ok := configured.Harnesses[name]
			return !ok
		}),
		Store:  store,
		Prices: usage.PricesOf(configured.Prices),
		Now:    time.Now,
		Log:    logLine,
	}
}

// detectionOf is detection of this machine's harnesses, kept in detected.json, telling the operator what it kept as before with warn.
func detectionOf(at paths.Paths, env map[string]string, home, program string, warn func(line string), configuration config.Configuration) detection.Detection {
	// Codex's and Copilot's own files, in CODEX_HOME and COPILOT_HOME when set (#521).
	codexHome, copilotHome := env["CODEX_HOME"], env["COPILOT_HOME"]
	if codexHome == "" {
		codexHome = filepath.Join(home, ".codex")
	}
	if copilotHome == "" {
		copilotHome = filepath.Join(home, ".copilot")
	}
	return detection.Detection{
		Detectors: map[string]detection.Detector{
			"claude-code": claudecode.Detector{
				Run: detection.Run, NeutralFolder: detection.NeutralFolder,
				GuardProof: claudeGuardProof(at, configuration, program), Warn: warn,
			},
			"codex": codex.Detector{
				Run: detection.Run, ReadConfig: textOf(filepath.Join(codexHome, "config.toml")), NeutralFolder: detection.NeutralFolder,
				GuardProof: codex.GuardProof{Program: program, Version: cli.Version, CodexHome: codexHome}, Warn: warn,
			},
			"copilot": copilot.Detector{Run: detection.Run, ReadSettings: textOf(filepath.Join(copilotHome, "settings.json"))},
		},
		Store: detection.File{Path: at.Detected},
		Now:   time.Now,
		Warn:  warn,
	}
}

// claudeGuardProofFor is what a Claude Code guard proof is kept for: the trierarch's version on the host, and in containers the session
// image of that version, whose Claude Code its sessions run (#631).
func claudeGuardProofFor(configured *config.Runtime) string {
	if isInContainers(configured) {
		return sessionImage + ":" + cli.Version
	}
	return cli.Version
}

// claudeGuardProof is the Claude Code guard proof detection runs (guard design 7.3): with the installed Claude Code on the host, in a
// container of the session image in containers, its ship's folder in the place of ships (#631).
func claudeGuardProof(at paths.Paths, configuration config.Configuration, program string) claudecode.GuardProof {
	proof := claudecode.GuardProof{Program: program, Version: claudeGuardProofFor(configuration.Runtime)}
	if isInContainers(configuration.Runtime) {
		proof.Ships = shipsPlaceOf(at, configuration)
		proof.InContainer = proofContainer(configuration.Runtime, proof.Version)
	}
	return proof
}

// proofContainer runs the guard proof's session as a ship's session in a container of the image: the scratch ship's socket opened as
// the trierarch opens a ship's, each call checked on the host by the container guard check against the scratch home.
func proofContainer(configured *config.Runtime, image string) claudecode.ProofContainer {
	return func(ctx context.Context, scratch paths.Paths, entry reconciler.Entry, port int, env map[string]string, command []string) (int, error) {
		running := container.Runtime{Holds: sessions.Runtime{Sessions: scratch.Sessions}, Binary: configured.Binary, Image: image, Homes: scratch.Homes, Sockets: scratch.Sockets, Memory: configured.Memory, Cpus: configured.Cpus}
		sockets := shipSockets(scratch, "", running)
		defer sockets.CloseAll()
		if _, err := sockets.Open(entry.ShipID, entry.ShipFolder); err != nil {
			return 0, fmt.Errorf("open the proof ship's socket: %w", err)
		}
		return running.RunOnce(ctx, entry.ShipID, entry.Folder, entry.ShipFolder, port, env, command)
	}
}

// textOf reads the file each time it is asked; empty when there is none.
func textOf(path string) func() string {
	return func() string {
		text, _ := os.ReadFile(path)
		return string(text)
	}
}

// tellDetectionProblems tells argo what detection could not find, once per harness version: the idempotency key names both, so the fleet keeps it once however often the trierarch starts.
func tellDetectionProblems(client fleet.Client, detected detection.Detected) {
	for _, harness := range slices.Sorted(maps.Keys(detected)) {
		found := detected[harness]
		if found.Problem == "" {
			continue
		}
		if err := client.ReportToArgo(notices.DetectionProblem(harness, found.Version, found.Problem), fmt.Sprintf("trierarch:detection:%s:%s", harness, found.Version)); err != nil {
			logLine("Could not tell argo what detection found: " + err.Error())
		}
	}
}

// confirmDue starts, when no confirming runs, the detection of each harness never detected or last detected a day ago or more, and not tried within a day; detection gives what it finds to the offers, and the pass never waits on a probe (#333).
func confirmDue(detect detection.Detection, harnesses []string) func() {
	var running atomic.Bool
	tried := map[string]time.Time{}
	var checkedCodexAt time.Time
	var observedCodexVersion string
	return func() {
		if !running.CompareAndSwap(false, true) {
			return
		}
		go func() {
			defer running.Store(false)
			ctx := context.Background()
			due := detect.Due(harnesses, tried)
			if cli, found := detect.Detectors["codex"]; found && slices.Contains(harnesses, "codex") && time.Since(checkedCodexAt) >= time.Minute {
				checkedCodexAt = time.Now()
				installed, ok := cli.Version(ctx)
				if ok && installed != observedCodexVersion && installed != detect.Store.Load()["codex"].Version {
					due = slices.DeleteFunc(due, func(name string) bool { return name == "codex" })
					if _, err := detect.Detect(ctx, []string{"codex"}, detection.ByStart); err != nil {
						logLine(fmt.Sprintf("codex could not be detected after its version changed: %v", err))
					}
				}
				observedCodexVersion = installed
			}
			if len(due) > 0 {
				if _, err := detect.Detect(ctx, due, detection.ByAge); err != nil {
					logLine(fmt.Sprintf("%s could not be detected again after a day: %v", strings.Join(due, ", "), err))
				}
			}
		}()
	}
}

// confirmModelsOf confirms a harness's models again for a request, as detection gives them to the offers each launch reads its settings from (#333, #335).
func confirmModelsOf(detect detection.Detection) func(harness string) {
	return func(harness string) {
		if _, err := detect.Detect(context.Background(), []string{harness}, detection.ByRequest); err != nil {
			logLine(fmt.Sprintf("%s could not be detected again for a request: %v", harness, err))
		}
	}
}

// settingsOf is the harness's settings as the machine offers them when asked, with what detection last gave: a launch takes its model's flag from them, so a model confirmed after the trierarch started launches with it (#335).
func settingsOf(offers *offers, harness string) func() config.Harness {
	return func() config.Harness {
		offered, _ := offers.current()
		return offered.Harnesses[harness]
	}
}

// offers are what the configured harnesses offer as detected, changed while the trierarch runs as sessions refuse models (#382), and read by each pass.
type offers struct {
	configured config.Configuration
	mu         sync.Mutex
	detected   detection.Detected
}

func (o *offers) set(detected detection.Detected) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.detected = detected
}

// current is the configuration as offered now, with what detection found.
func (o *offers) current() (config.Configuration, detection.Detected) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return detection.Offered(o.configured, o.detected), o.detected
}

// version is the harness's version as detection found it; empty when it found none.
func (o *offers) version(harness string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.detected[harness].Version
}

// permissionModes are the permission modes the harness lists as detection found them; none when it found none.
func (o *offers) permissionModes(harness string) []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.detected[harness].PermissionModes
}

// options are, by harness, each option it offers now and its value names in order.
func (o *offers) options() map[string]map[string][]string {
	o.mu.Lock()
	offered := detection.Offered(o.configured, o.detected)
	o.mu.Unlock()
	options := map[string]map[string][]string{}
	for harness, settings := range offered.Harnesses {
		options[harness] = map[string][]string{}
		for name, option := range settings.Options {
			options[harness][name] = option.Names()
		}
	}
	return options
}

// adapters are the harnesses this trierarch has an adapter for, the default first.
var adapters = []string{"claude-code", "codex", "copilot"}

// harnessesOf are the adapters of the harnesses the configuration offers, each with the aeolus-fleet plugin its harness installed, and their names, the default first. Each plugin is looked for at use, so a missing one is reported without stopping the trierarch and an installation is found without a restart. A configured harness this trierarch has no adapter for stops it at start, so no request for it is ever crewed.
func harnessesOf(configuration config.Configuration, at paths.Paths, env map[string]string, home string, program string, running runningSessions, proxy modelproxy.Runtime, offers *offers) (map[string]runpass.Harness, []string, error) {
	for name := range configuration.Harnesses {
		if !slices.Contains(adapters, name) {
			return nil, nil, fmt.Errorf("this trierarch has no adapter for the harness %s: it offers %s", name, strings.Join(adapters, ", "))
		}
	}
	events := func(shipID string) string { return hold.FilesOf(at.Sessions, shipID).Events }
	// Where a session reaches the model proxy (headless H16): on the host's loopback, and in a container on its own loopback, where pasta forwards the proxy's port alone.
	proxyURL := proxy.URL
	if isInContainers(configuration.Runtime) {
		proxyURL = func() (string, bool) {
			address, ok := proxy.URL()
			return container.ProxyURL(address), ok
		}
	}
	harnesses := map[string]runpass.Harness{}
	offered := []string{}
	for _, name := range adapters {
		if _, ok := configuration.Harnesses[name]; !ok {
			continue
		}
		settings := settingsOf(offers, name)
		switch name {
		case "claude-code":
			found := plugin.ForClaudeCode(home, env)
			harnesses[name] = claudecode.Harness{
				Plugin:     found,
				Runtime:    running,
				Settings:   settings,
				Projects:   claudecode.Projects(home, env["CLAUDE_CONFIG_DIR"]),
				Onboarding: claudecode.Of(home, env["CLAUDE_CONFIG_DIR"]),
				Managed:    claudecode.ManagedSettings(),
				User:       claudecode.UserSettings(home, env["CLAUDE_CONFIG_DIR"]),
				// As detection last found them: none before it found any.
				PermissionModes: func() []string { return offers.permissionModes("claude-code") },
				Events:          events,
				ProxyURL:        proxyURL,
				Sessions:        at.Sessions,
				Program:         program,
				Guards:          at.Guard,
				Config:          at.Config,
				// Claude Code is reported guarded only while detection proved the guard of its installed version (guard design 7.3).
				GuardVersion: func(ctx context.Context) string {
					return (claudecode.Detector{Run: detection.Run}).GuardVersion(ctx, at.Detected, claudeGuardProofFor(configuration.Runtime))
				},
				Homes: homesOf(at, configuration.Runtime),
				// In containers, a ship's home whose own top the host cannot give its write goes to the trash as the runtime moves it.
				MoveWithinUserNamespace: moveWithinUserNamespaceOf(configuration.Runtime),
			}
			if isInContainers(configuration.Runtime) {
				// A request with a rule set starts guarded in a container, its calls checked on the host through its ship's socket (#631).
				harnesses[name] = harnesses[name].(claudecode.Harness).WithContainerGuard(at.Sockets)
			}
		case "codex":
			found := plugin.ForCodex(home, env)
			harnesses[name] = codex.Harness{
				Plugin: found, Runtime: running, Settings: settings, Hooks: codex.AppServer{Program: "codex", Version: cli.Version},
				Configuration: codex.AppServer{Program: "codex", Version: cli.Version}, Events: events, ProxyURL: proxy.URL,
				GuardRules: guardfile.Store{Guards: at.Guard}, GuardConfig: at.Config, CodexHome: env["CODEX_HOME"],
				GuardVersion: func(ctx context.Context) string {
					return (codex.Detector{Run: detection.Run}).GuardVersion(ctx, at.Detected, cli.Version)
				},
			}
		case "copilot":
			harnesses[name] = copilot.Harness{Plugin: plugin.FindCopilot(home, env), Runtime: running, Settings: settings, Events: events, ProxyURL: proxy.URL, Sessions: at.Sessions, Version: func() (string, bool) {
				// As detection last found it: a Copilot not detected yet is not offered.
				version := offers.version("copilot")
				return version, version != ""
			}, CopilotHome: env["COPILOT_HOME"], IsInContainer: isInContainers(configuration.Runtime), McpServers: copilot.McpList{Program: "copilot", CopilotHome: env["COPILOT_HOME"]}}
		}
		offered = append(offered, name)
	}
	return harnesses, offered, nil
}

// newLaunchID is a launch id of its own, a random UUID.
func newLaunchID() string {
	bytes := make([]byte, 16)
	_, _ = rand.Read(bytes)
	bytes[6], bytes[8] = bytes[6]&0x0f|0x40, bytes[8]&0x3f|0x80
	text := hex.EncodeToString(bytes)
	return text[0:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}

// systemctl runs systemctl with what it needs to reach the user's bus: XDG_RUNTIME_DIR, or /run/user/<uid> where the shell has none.
func systemctl(name string, args ...string) (string, error) {
	if os.Getenv("XDG_RUNTIME_DIR") == "" {
		if err := os.Setenv("XDG_RUNTIME_DIR", "/run/user/"+strconv.Itoa(os.Getuid())); err != nil {
			return "", err
		}
	}
	return service.Run(name, args...)
}

// isTerminal says whether the file is a terminal, as Node's isTTY does: the null device is a character device, no terminal.
func isTerminal(file *os.File) bool {
	return term.IsTerminal(int(file.Fd()))
}

// startedAt is when the process started, as ps says how long it runs; empty when ps cannot tell.
func startedAt(pid int) string {
	output, err := exec.Command("ps", "-o", "etime=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return cli.StartedAtFrom(string(output), time.Now())
}
