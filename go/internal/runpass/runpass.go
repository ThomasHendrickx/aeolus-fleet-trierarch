// Package runpass is one pass of the run loop: it reads the crew requests
// assigned to the trierarch, its saved state and what runs, asks the
// reconciler what to do, and carries the actions out, saving the state as it
// goes. A failed action is logged and the others are carried out; what it
// left undone is done again on a later pass.
package runpass

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/activity"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/failedstarts"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/machineload"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mask"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/notices"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/paths"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/plugin"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/seen"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/sessions"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/trash"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/usage"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/workspace"
)

// Fleet is the fleet as a pass calls it: the trierarch's crew:run calls, and a report with a session's crew token.
type Fleet interface {
	AssignedRequests() ([]reconciler.Request, error)
	// PendingClears are the pending clear requests to the trierarch's ship (decision 0032).
	PendingClears() ([]reconciler.ClearRequest, error)
	// ConfirmCleared confirms a clear request with how it came out: removed or not-kept.
	ConfirmCleared(shipID string, repository string, outcome string) error
	Ship(shipID string) (fleet.Ship, error)
	StartingSecret(shipID string) (string, error)
	RegisterShip(shipID string, secret string, harness string) (string, error)
	Release(shipID string) error
	ConfirmRelease(shipID string, report *reconciler.ReleaseReport) error
	WriteStatus(shipID string, status string, attempt int, startedAt string) error
	// GiveBack gives a request back; the fleet's refusal is answered, not failed.
	GiveBack(shipID string, settingsVersion int, reason string) (*fleet.Refusal, error)
	// ReportActivity writes the sessions' activities with the interval stated (monitoring W3b).
	ReportActivity(intervalSeconds int, activities []fleet.ShipActivity) error
	// Name is the trierarch's own ship's name.
	Name() (string, error)
	ReportFor(crewToken string, state string, note string) error
	UsageLimitRecipient(shipID string) (string, error)
	Inbox(crewToken string) (reconciler.Inbox, error)
	// ReportToArgo tells argo; a key makes a retry safe.
	ReportToArgo(text string, idempotencyKey string) error
	// ReportToOwner tells a ship's owner; the fleet's refusal is answered, not failed.
	ReportToOwner(ownerShipID string, text string, idempotencyKey string) (*fleet.Refusal, error)
}

// Sockets are the ships' sockets, each session's fleet calls (decision 0026).
type Sockets interface {
	// Open opens the ship's socket in its ship's folder, or for a ship crewed before the ship folders (none) where it was, or keeps the
	// one open, and answers its path.
	Open(shipID string, shipFolder string) (string, error)
	Close(shipID string, shipFolder string)
}

// Sessions are the sessions that run, as the passes list and stop them.
type Sessions interface {
	List() ([]sessions.Observed, error)
	Stop(shipID string) error
}

// Harness is one harness: its session's launch and launch window, and the session's identity through the aeolus-fleet plugin.
type Harness interface {
	// Launch starts the entry's session in its folder, with its first prompt on a first start and the wake otherwise.
	Launch(entry reconciler.Entry, isFirstStart bool, launchID string) error
	LaunchSeen(entry reconciler.Entry) reconciler.LaunchSeen
	// FailureReason is the latest failed turn reason; a later success clears it.
	FailureReason(entry reconciler.Entry) string
	WriteIdentity(entry reconciler.Entry, identity plugin.Identity, crewToken string) error
	HasIdentity(entry reconciler.Entry) bool
	DeleteIdentity(entry reconciler.Entry) error
	SessionDied(entry reconciler.Entry) error
	// Turn is the session's turn as its plugin marks it: busy, idle or unknown.
	Turn(entry reconciler.Entry) plugin.Turn
	// IsHolding is whether the session's store holds a message to hand.
	IsHolding(entry reconciler.Entry) bool
	// HandOver hands one message over to the idle session (#756); false when nothing is handed.
	HandOver(entry reconciler.Entry) (bool, error)
	// ForceOver hands a forced message over, its busy turn stopped first (decision 0040); false when nothing is handed.
	ForceOver(entry reconciler.Entry, isTurnBusy bool) (bool, error)
	// Activity is what the entry's session did last, from its events; none while they show none.
	Activity(entry reconciler.Entry) (activity.Activity, bool)
	// Problem is why no session of it can start on this machine now, nil when one can (#827).
	Problem() error
	// MarksLaunches is whether the harness's aeolus-fleet plugin keeps launch markers (#490); it fails when the plugin cannot be found (#1212).
	MarksLaunches() (bool, error)
	// NotOfferedReason is why the machine does not offer the harness now (CC3, CC10); empty when it does.
	NotOfferedReason() string
}

// Guarded is a harness whose sessions start with the guard (aeolus-fleet docs/design/guard, sections 4.5 and 4.6).
type Guarded interface {
	// IsGuarded is whether its sessions start guarded on this machine.
	IsGuarded() bool
	// GuardProblem is why the entry's session cannot start guarded, as the settings it would load disable hooks; "" when it can. An
	// error when its settings could not be read within ctx.
	GuardProblem(ctx context.Context, entry reconciler.Entry) (string, error)
}

// GuardRules are the guard rules the trierarch keeps for each ship.
type GuardRules interface {
	// KeptVersion is the settings version of the rules kept for the ship, false when none are kept.
	KeptVersion(ctx context.Context, shipID string) (int, bool, error)
	// Forget removes the ship's guard folder, its rules, settings and refusals, as its request is released.
	Forget(ctx context.Context, shipID string) error
}

// guardReadWait is how long a pass waits on one read or removal of a guard file: one that stalls holds the pass no longer.
const guardReadWait = 5 * time.Second

// GuardRulesWait is how long a crew waits for the rules of its settings version before its request is given back (design 4.5).
const GuardRulesWait = 10 * time.Minute

// guardRulesDidNotArrive is why a request whose rules did not arrive in time is given back.
const guardRulesDidNotArrive = "guard rules did not arrive"

// guardedOf is the harness as it guards its sessions, false when it starts them without the guard.
func guardedOf(harness Harness) (Guarded, bool) {
	guarded, ok := harness.(Guarded)
	if !ok {
		return nil, false
	}
	needsRules, _ := harness.(interface{ NeedsGuardRules() bool })
	if (needsRules == nil || !needsRules.NeedsGuardRules()) && !guarded.IsGuarded() {
		return nil, false
	}
	return guarded, true
}

// hasGuardRules is whether the rules of the entry's settings version are kept, as a guarded session needs to start.
func (p Pass) hasGuardRules(ctx context.Context, entry reconciler.Entry) (bool, error) {
	if p.GuardRules == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(ctx, guardReadWait)
	defer cancel()
	version, ok, err := p.GuardRules.KeptVersion(ctx, entry.ShipID)
	if err != nil {
		return false, err
	}
	return ok && version == entry.SettingsVersion, nil
}

// guardGate is what the guard's start conditions say of a start of the entry's session (guard design 4.5, 4.6): it starts; it waits
// for the rules of its settings version, its wait kept in the entry from its first; or its request is given back, with why, once they
// did not arrive within GuardRulesWait of that first wait, or when the settings it would load disable hooks.
type guardGate struct {
	isWaiting bool
	givenBack string
	// entry is the entry with its wait kept.
	entry reconciler.Entry
}

// guardGateOf is the guard's start conditions for the entry's session now, the one place every start of a guarded session asks
// them. The settings are read only of an entry with a folder: a crew asks again once its folder is made, before it registers.
func (p Pass) guardGateOf(ctx context.Context, harness Harness, entry reconciler.Entry) (guardGate, error) {
	guarded, ok := guardedOf(harness)
	if !ok {
		return guardGate{entry: entry}, nil
	}
	has, err := p.hasGuardRules(ctx, entry)
	if err != nil {
		return guardGate{entry: entry}, err
	}
	if !has {
		if entry.GuardWaitSince == "" {
			entry.GuardWaitSince = p.Now().UTC().Format(time.RFC3339)
		}
		since, err := time.Parse(time.RFC3339, entry.GuardWaitSince)
		if err == nil && p.Now().Sub(since) >= GuardRulesWait {
			return guardGate{givenBack: guardRulesDidNotArrive, entry: entry}, nil
		}
		return guardGate{isWaiting: true, entry: entry}, nil
	}
	entry.GuardWaitSince = ""
	if entry.Folder == "" {
		return guardGate{entry: entry}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, guardReadWait)
	defer cancel()
	problem, err := guarded.GuardProblem(ctx, entry)
	return guardGate{givenBack: problem, entry: entry}, err
}

// isWaitingForGuardRules is whether the entry's session, which would start again, waits for the rules of its settings version: it
// waited for them before and its wait is not over. The first wait begins at a start, which keeps it.
func (p Pass) isWaitingForGuardRules(ctx context.Context, harness Harness, entry reconciler.Entry) bool {
	if entry.GuardWaitSince == "" {
		return false
	}
	gate, err := p.guardGateOf(ctx, harness, entry)
	return err != nil || gate.isWaiting
}

// heldByGuard asks the guard's start conditions of the entry's session: held when it waits, its wait kept, or when its request was
// given back.
func (p Pass) heldByGuard(ctx context.Context, state reconciler.State, harness Harness, entry reconciler.Entry) (reconciler.State, guardGate, bool, error) {
	gate, err := p.guardGateOf(ctx, harness, entry)
	switch {
	case err != nil:
		return state, gate, true, err
	case gate.givenBack != "":
		state, err = p.giveBack(state, entry.ShipID, entry.SettingsVersion, gate.givenBack, &gate.entry)
		return state, gate, true, err
	case gate.isWaiting:
		state, err = p.put(state, gate.entry)
		return state, gate, true, err
	}
	return state, gate, false, nil
}

// sessionStart is one start of a session: the entry as kept, the entry as its harness starts it, and how.
type sessionStart struct {
	entry    reconciler.Entry
	starting reconciler.Entry
	// isFirstStart starts it with its first prompt; isAgain starts the session of one that died, its messages kept for the new one.
	isFirstStart bool
	isAgain      bool
	launchID     string
}

// startSession starts a session as every path does, a crew, a start again, an upgrade's and a recovery's: only once the guard's
// start conditions let it, so no path starts a guarded session without them. A session that waits keeps its wait in its entry; one
// that cannot start guarded gives its request back. The entry answered is the one kept, false when it did not start.
func (p Pass) startSession(ctx context.Context, state reconciler.State, harness Harness, start sessionStart) (reconciler.State, reconciler.Entry, bool, error) {
	state, gate, isHeld, err := p.heldByGuard(ctx, state, harness, start.entry)
	if err != nil || isHeld {
		return state, gate.entry, false, err
	}
	if start.isAgain {
		if err := harness.SessionDied(start.entry); err != nil {
			return state, start.entry, false, err
		}
	}
	if err := p.Workspace.WriteRootFiles(start.starting); err != nil {
		return state, start.entry, false, err
	}
	if err := harness.Launch(start.starting, start.isFirstStart, start.launchID); err != nil {
		var disabled *guard.DisabledError
		if errors.As(err, &disabled) {
			next, err := p.giveBack(state, start.entry.ShipID, start.entry.SettingsVersion, disabled.Error(), &start.entry)
			return next, start.entry, false, err
		}
		if errors.Is(err, guard.ErrCheckFailed) {
			next, err := p.giveBack(state, start.entry.ShipID, start.entry.SettingsVersion, guard.ErrCheckFailed.Error(), &start.entry)
			return next, start.entry, false, err
		}
		return state, start.entry, false, err
	}
	return state, gate.entry, true, nil
}

// Workspace makes and removes a ship's workspace, and lists every folder under the root.
type Workspace interface {
	// ShipFolderOf is the folder a ship crewed fresh keeps every file of its own in.
	ShipFolderOf(shipID string) string
	// HasShipFolder is whether the ship's folder is there; one removed by hand is not.
	HasShipFolder(folder string) bool
	// Prepare makes the ship folder, or brings the one the entry has to its settings' repositories, or takes the configured folder.
	Prepare(entry reconciler.Entry, shipName string) (string, error)
	// WriteRootFiles writes the ship folder's root files again, as at every start; nothing for a configured folder.
	WriteRootFiles(entry reconciler.Entry) error
	Unsaved(folder string) ([]string, error)
	// UnsavedInShipFolder is what removing each repository the ship folder holds would discard, by the repository's folder.
	UnsavedInShipFolder(folder string) ([]workspace.Held, error)
	ReleaseReport(ctx context.Context, entry reconciler.Entry) reconciler.ReleaseReport
	Remove(entry reconciler.Entry) error
	// FoldersUnderRoot are every folder under the root a workspace could be, whatever made it (gap rule 2); never the trash, a link or a
	// configured folder.
	FoldersUnderRoot() ([]string, error)
	// RemoveWorktree removes a folder under the root, whatever it is; never one outside it, the root or its trash.
	RemoveWorktree(folder string) error
	// Prune drops the git records of the configured repository's worktrees whose folder is gone; a worktree whose folder exists stays,
	// wherever it is. It fails for a repository the configuration lacks.
	Prune(repository string) error
	// DeleteBranchesWhoseRemoteBranchIsGone deletes the configured repository's local branches checked out in no worktree whose remote
	// branch is gone from the remote; a branch whose remote branch exists, or that never had one, stays. It fails, deleting nothing, when
	// the remote cannot be read, and for a repository the configuration lacks.
	DeleteBranchesWhoseRemoteBranchIsGone(repository string) error
}

// FolderProcesses are the processes running in a folder, whatever started them: a dev server a session left behind (#1041).
type FolderProcesses interface {
	// StopIn stops every process whose working folder is the folder or inside it, and answers how many it stopped.
	StopIn(folder string) (int, error)
}

// Trash is where a released clone and ship's home go aside, emptied every pass; what it cannot remove holds back no release.
type Trash interface {
	Empty() []trash.Left
	MarkTold(path string) error
}

// Logins are which login each session starts on and whether it can start on it now (api keys K5, K9).
type Logins interface {
	// LoginOf is the login a ship's next session starts on: its own, else its harness's default, else its subscription.
	LoginOf(harness string, shipName string) string
	// StartProblem is why a session of the harness, with the options, in the folder, cannot start on the login now, empty when it can.
	StartProblem(harness string, login string, options map[string]string, folder string) string
	IsKeyReady(harness string) bool
	// KeyState is where the harness's API key stands: none, ready, refused or outOfCredit, and since when for one its vendor's answer set.
	KeyState(harness string) (state string, at string)
}

// Proxy is the model proxy, kept running while it is needed (headless H16).
type Proxy interface {
	Keep(isNeeded bool) error
}

// Keys are the harnesses' API key files.
type Keys interface {
	Has(harness string) bool
}

// keyHarnesses are the harnesses that may hold an API key.
var keyHarnesses = []string{"claude-code", "codex"}

type Store interface {
	Load() (reconciler.State, error)
	Save(state reconciler.State) error
}

// SeenStore saves what the successful pass read of its watched sessions.
type SeenStore interface{ Save(seen.Snapshot) error }

type Pass struct {
	// Paths locates local session evidence; an empty Home disables keeping ends.
	Paths paths.Paths
	// Seen keeps the last successful pass on the machine.
	Seen SeenStore
	// Approvals are each ship's approvals: asked and answered each pass, ended with its request; none asks none.
	Approvals Approvals
	Fleet     Fleet
	Sessions  Sessions
	Harnesses map[string]Harness
	// GuardRules are the guard rules kept for each ship, which a guarded session starts only with.
	GuardRules GuardRules
	// GuardStatuses read each guarded session's guard; GuardReports report it.
	GuardStatuses GuardStatuses
	GuardReports  GuardReports
	ToolCalls     ToolCalls
	Workspace     Workspace
	// FolderProcesses are stopped in an orphan worktree before it is removed.
	FolderProcesses FolderProcesses
	Store           Store
	Log             func(line string)
	Now             func() time.Time
	// FirstRestartDelay is the wait before the first restart of a session that died; none waits the reconciler's own.
	FirstRestartDelay time.Duration
	// NewLaunchID is a launch id of its own for each start (#490).
	NewLaunchID func() string
	FleetURL    string
	// Sockets are the ships' sockets, which their identities name (decision 0026).
	Sockets      Sockets
	Offered      []string
	Repositories []string
	Folders      []string
	RunningCap   int
	// ConfigurationFile is the configuration as its file gives it, as the failed starts keep it: another one than the machine stopped offering itself with offers it again (#853).
	ConfigurationFile string
	// Logins are each session's login; every session starts on its subscription without.
	Logins Logins
	// Proxy runs while any harness in Keys holds a key or any harness offers an MCP server; none is kept without.
	Proxy Proxy
	Keys  Keys
	// VersionOf is the version detection found of a harness, empty when it found none; asked only for a harness whose session refused its model.
	VersionOf func(harness string) string
	// Offers are, by harness, each option it offers now and its value names in order, read each pass: a model a session refused is offered no more (#382).
	Offers func() map[string]map[string][]string
	// McpServers are, by harness, the names of the MCP servers it offers now, read each pass; none offers none.
	McpServers func() map[string][]string
	// Configuration is each offered harness as configured and detected, read each pass: the flags a session launches with.
	Configuration func() map[string]config.Harness
	// Trusted is, by harness, what it trusts, read each pass from its own files (#381, #403).
	Trusted func() map[string]reconciler.Trust
	// ConfirmModels confirms a harness's models again, and has Offers answer what that found: asked before a request for a model the harness does not list is given back (#333). None when nothing is to confirm.
	ConfirmModels func(harness string)
	// ModelsConfirmed are, by ship, the settings version at which its request's harness's models were confirmed again, kept while the trierarch runs, so a request waiting to be crewed is confirmed once at it. None confirms again each pass.
	ModelsConfirmed map[string]int
	// ConfirmDue starts, in the background, the confirming again of the models of each harness last detected a day ago or more (#333); asked once per pass.
	ConfirmDue func()
	// RefuseModel keeps a model a session refused as refused for its harness's detected version.
	RefuseModel func(harness string, model string) error
	// ReadUsage reads the harnesses' usage as often as its own intervals allow: a harness whose subscription window is used up is not offered until it resets (#263). None offers every harness.
	ReadUsage func() (usage.Usage, error)
	// ReportBeforeRelease publishes the stopped session's working time while its lease is still held.
	ReportBeforeRelease func() error
	// SendReleasedUsage sends a released ship's last usage before its folder goes (the usage design, U9); it fails while the fleet does not take it, so the folder stays. None sends nothing.
	SendReleasedUsage func(entry reconciler.Entry) error
	// Load reads the machine's load, at most once a minute; none reads nothing (#400).
	Load *machineload.Reader
	// Trash is emptied every pass; none empties nothing.
	Trash Trash
}

// modelsToConfirm are the harnesses to confirm the models of again this pass, each once, for the requests not confirmed at their settings version yet, which it counts confirmed.
func (p Pass) modelsToConfirm(state reconciler.State, context reconciler.Context) []string {
	harnesses := []string{}
	for _, confirmation := range reconciler.ModelsToConfirm(state, context) {
		if version, ok := p.ModelsConfirmed[confirmation.ShipID]; ok && version == confirmation.SettingsVersion {
			continue
		}
		if p.ModelsConfirmed != nil {
			p.ModelsConfirmed[confirmation.ShipID] = confirmation.SettingsVersion
		}
		if !slices.Contains(harnesses, confirmation.Harness) {
			harnesses = append(harnesses, confirmation.Harness)
		}
	}
	return harnesses
}

// mcpServers are the MCP servers each harness offers now; none without a source.
func (p Pass) mcpServers() map[string][]string {
	if p.McpServers == nil {
		return nil
	}
	return p.McpServers()
}

func (p Pass) loginOf(entry reconciler.Entry) string {
	if p.Logins == nil {
		return "subscription"
	}
	return p.Logins.LoginOf(entry.Harness, nameOf(entry))
}

// startProblem is why the entry's session cannot start on the login now, asked in its folder with its options, whose own settings count (api keys K6).
func (p Pass) startProblem(entry reconciler.Entry, login string) string {
	if p.Logins == nil {
		return ""
	}
	return p.Logins.StartProblem(entry.Harness, login, entry.Options, entry.Folder)
}

// keepProxy runs the proxy while any harness holds a key or offers an MCP server, which its sessions reach through it; a failure is logged, and the next pass tries again.
func (p Pass) keepProxy() {
	if p.Proxy == nil {
		return
	}
	isOffering := false
	for _, names := range p.mcpServers() {
		isOffering = isOffering || len(names) > 0
	}
	isNeeded := isOffering || slices.Contains(p.Offered, "claude-code")
	if p.Keys != nil {
		isNeeded = isNeeded || slices.ContainsFunc(keyHarnesses, p.Keys.Has)
	}
	if err := p.Proxy.Keep(isNeeded); err != nil {
		p.Log("the model proxy: " + err.Error())
	}
}

// startedOn is the entry once a session started on the login at the time: the login before kept while it differs (api keys K8).
func startedOn(entry reconciler.Entry, login string, at string) reconciler.Entry {
	if entry.Login != "" && entry.Login != login {
		entry.EarlierLogins = append(append([]reconciler.EarlierLogin{}, entry.EarlierLogins...), reconciler.EarlierLogin{Login: entry.Login, Until: at})
	}
	entry.Login = login
	return entry
}

// nextAfterFailure is what a failed pass tells next to its reason.
const nextAfterFailure = "the next pass tries again; aeolus-trierarch status and list show where it stands"

// Run runs one pass. State loading and snapshot writing errors are returned to the caller. A pass that cannot read what it reconciles is logged and kept in the state with its reason and since when, which a pass that succeeds clears. A watched ship's inbox that cannot be read fails the pass the same way once its actions are carried out: the other ships are reconciled all the same, so one ship's inbox holds no crew back from running (#719), and the pass publishes no snapshot.
func (p Pass) Run(ctx context.Context) error {
	p.keepProxy()
	p.watchLoad()
	if p.ConfirmDue != nil {
		p.ConfirmDue()
	}
	state, err := p.Store.Load()
	if err != nil {
		return err
	}
	state = p.reportUsageLimits(state)
	// Answers are taken out of the plugin's store before any hand-over of this pass.
	p.askApprovals(ctx, state)
	in := seenInPass{snapshot: seen.Snapshot{Ships: map[string]seen.Ship{}}}
	next, actions, err := p.reconcile(ctx, state, &in)
	if err != nil {
		p.Log(fmt.Sprintf("The pass failed: %v; %s", err, nextAfterFailure))
		since := p.Now().UTC().Format(isoMillis)
		if next.PassFailure != nil {
			since = next.PassFailure.Since
		}
		next.PassFailure = &reconciler.PassFailure{Reason: err.Error(), Since: since}
		// The prune and the branch deletion need neither the fleet nor the reconcile, so a failed pass does them too.
		saved := p.Store.Save(next)
		p.tidyRepositories()
		return saved
	}
	// Every action is carried out, whatever an earlier one did: a failed action is logged and the pass goes on from the saved state.
	for _, action := range actions {
		if next, err = p.carryOut(ctx, next, action); err != nil {
			if action.Kind == reconciler.RemoveStray {
				// A stray is no ship's: the next stray is removed all the same.
				p.Log(fmt.Sprintf("Could not remove %s, a folder under the root no crewed ship uses: %v; %s", action.Folder, err, nextAfterFailure))
				continue
			}
			if action.Kind == reconciler.Clear {
				// A clear holds back no other: the next clear request is carried out all the same.
				p.Log(fmt.Sprintf("%s of %s failed: %v", action.Kind, action.ShipID, err))
				continue
			}
			if action.Kind == reconciler.Crew {
				next = p.crewFailed(next, action.ShipID, err)
				continue
			}
			p.Log(fmt.Sprintf("%s of %s failed: %v", action.Kind, action.ShipID, err))
		}
	}
	p.tidyRepositories()
	p.emptyTrash()
	p.tellApprovals(next)
	refusals := p.reportGuards(ctx, next)
	next = p.reportApprovals(ctx, next)
	p.writeActivities(ctx, next, refusals)
	if unread := errors.Join(in.unread...); unread != nil {
		p.Log(fmt.Sprintf("The pass failed: %v; %s", unread, nextAfterFailure))
		since := p.Now().UTC().Format(isoMillis)
		if state.PassFailure != nil {
			since = state.PassFailure.Since
		}
		next.PassFailure = &reconciler.PassFailure{Reason: unread.Error(), Since: since}
		return p.Store.Save(next)
	}
	if p.Seen != nil {
		in.snapshot.PassAt = p.Now().UTC().Format(isoMillis)
		if err := p.Seen.Save(in.snapshot); err != nil {
			since := p.Now().UTC().Format(isoMillis)
			if state.PassFailure != nil {
				since = state.PassFailure.Since
			}
			next.PassFailure = &reconciler.PassFailure{Reason: err.Error(), Since: since}
			return errors.Join(err, p.Store.Save(next))
		}
	}
	return nil
}

// tidyRepositories, in each configured repository, drops the git records of worktrees whose folder is gone, then deletes the local branches
// checked out nowhere whose remote branch is gone: a branch a removed worktree had is checked out nowhere only once its record is gone. A
// step that fails is logged and fails neither the pass nor the other steps.
func (p Pass) tidyRepositories() {
	for _, repository := range slices.Sorted(slices.Values(p.Repositories)) {
		if err := p.Workspace.Prune(repository); err != nil {
			p.Log(fmt.Sprintf("Could not prune the worktree records of %s: %v; the next pass tries again", repository, err))
		}
		if err := p.Workspace.DeleteBranchesWhoseRemoteBranchIsGone(repository); err != nil {
			p.Log(fmt.Sprintf("Could not delete the local branches whose remote branch is gone in %s: %v; the next pass tries again", repository, err))
		}
	}
}

// trashToldAfter is how long the trash tries to remove a folder before argo is told it cannot.
const trashToldAfter = 24 * time.Hour

// emptyTrash empties the trash: what it cannot remove is logged the first time, and argo told once after a day. It never fails the pass.
func (p Pass) emptyTrash() {
	if p.Trash == nil {
		return
	}
	for _, left := range p.Trash.Empty() {
		if left.IsNew {
			p.Log(fmt.Sprintf("Could not remove %s, in the trash at %s: %v; every pass tries again", left.Folder, left.Path, left.Why))
		}
		if left.IsTold || p.Now().Sub(left.TrashedAt) < trashToldAfter {
			continue
		}
		text := notices.LeftInTrash(left.Folder, left.Path, left.TrashedAt, left.Why.Error())
		if err := p.Fleet.ReportToArgo(text, "trierarch:trash:"+left.PathHash); err != nil {
			p.Log(fmt.Sprintf("Argo was not told %s stays in the trash: %v; the next pass tries again", left.Folder, err))
			continue
		}
		if err := p.Trash.MarkTold(left.Path); err != nil {
			p.Log(fmt.Sprintf("Argo was told %s stays in the trash, but it was not marked told: %v", left.Folder, err))
		}
	}
}

// activityIntervalSeconds is the interval the trierarch states with the activity it writes each pass: the fleet reads it as unknown past twice this, a pass being 5 seconds and a slow one a few more.
const activityIntervalSeconds = 30

// writeActivities writes the activity of every running session, each pass (monitoring W3b): a trierarch that is down then reads as unknown, not as stopped work. A failure is logged and never fails the pass.
func (p Pass) writeActivities(ctx context.Context, state reconciler.State, refusals map[string]activity.Activity) {
	running, err := p.Sessions.List()
	if err != nil {
		p.Log(fmt.Sprintf("The activity of the sessions was not written: %v; the next pass tries again", err))
		return
	}
	var activities []fleet.ShipActivity
	for _, shipID := range sortedIDs(state.Entries) {
		entry := state.Entries[shipID]
		harness, ok := p.Harnesses[entry.Harness]
		if !ok || entry.State != "running" || entry.Folder == "" {
			continue
		}
		at := slices.IndexFunc(running, func(each sessions.Observed) bool { return each.ShipID == shipID })
		if at < 0 || running[at].Status != reconciler.SessionRunning {
			continue
		}
		shown, ok := harness.Activity(entry)
		if p.ToolCalls != nil && entry.CrewToken != "" {
			handled, err := p.writeToolActivity(ctx, state, entry, shown, ok)
			if err != nil {
				p.Log(fmt.Sprintf("The activity of %s was not written: %v; the next pass tries again", nameOf(entry), err))
			}
			if handled {
				continue
			}
		}
		if refused, exists := refusals[shipID]; exists && (!ok || !refused.At.Before(shown.At)) {
			shown, ok = refused, true
		}
		if ok {
			activities = append(activities, fleet.ShipActivity{ShipID: shipID, Activity: shown})
		}
	}
	if len(activities) == 0 {
		return
	}
	if err := p.Fleet.ReportActivity(activityIntervalSeconds, activities); err != nil {
		p.Log(fmt.Sprintf("The activity of the sessions was not written: %v; the next pass tries again", err))
	}
}

// crewFailed counts a failed crew against its settings version, from the state the crew saved before it failed: the last of the budget gives the request back with the last failure as the reason (#827). What fails here is logged and left to the next pass.
// keptMainMade answers a Prepare that failed: when main/ was made before a sub-repository failed, the entry keeps what main/ is made of,
// so the next try never trashes it.
func (p Pass) keptMainMade(state reconciler.State, entry reconciler.Entry, failure error) (reconciler.State, error) {
	var made *workspace.MainMadeError
	if !errors.As(failure, &made) {
		return state, failure
	}
	entry.MadeMain = made.Repository
	next, err := p.put(state, entry)
	if err != nil {
		return next, fmt.Errorf("%w; keeping main/ made of %s: %w", failure, made.Repository, err)
	}
	return next, failure
}

func (p Pass) crewFailed(held reconciler.State, shipID string, failure error) reconciler.State {
	state, err := p.Store.Load()
	if err != nil {
		p.Log(fmt.Sprintf("crew of %s failed: %v; counting it failed: %v", shipID, failure, err))
		return held
	}
	entry, ok := state.Entries[shipID]
	if !ok {
		p.Log(fmt.Sprintf("crew of %s failed: %v", shipID, failure))
		return state
	}
	logged := fmt.Sprintf("%s (%s): crew failed: %v; ", nameOf(entry), shipID, failure)
	entry.CrewFailures++
	// Every failed crew is a failed start of the machine's too (#853).
	counted, isNewlyStopped := failedstarts.Count(failedstarts.WithConfiguration(state.FailedStarts, p.ConfigurationFile), failedstarts.Outcome{ShipID: shipID, Reason: failure.Error()}, p.Now(), p.ConfigurationFile)
	state.FailedStarts = counted
	if entry.CrewFailures < reconciler.CrewFailureBudget {
		p.Log(logged + nextAfterFailure)
		next, err := p.put(state, entry)
		if err != nil {
			p.Log(fmt.Sprintf("%s (%s): the failed crew was not counted: %v", nameOf(entry), shipID, err))
			return state
		}
		if isNewlyStopped {
			p.tellStopped(counted)
		}
		return next
	}
	p.Log(fmt.Sprintf("%sfailed %d times in a row, so the trierarch gives it back", logged, reconciler.CrewFailureBudget))
	if err := p.Store.Save(state); err != nil {
		p.Log(fmt.Sprintf("%s (%s): the failed crew was not counted: %v", nameOf(entry), shipID, err))
	} else if isNewlyStopped {
		p.tellStopped(counted)
	}
	given := fmt.Sprintf("crew failed %d times: %v", reconciler.CrewFailureBudget, failure)
	next, err := p.giveBack(state, shipID, entry.SettingsVersion, given, &entry)
	if err != nil {
		p.Log(fmt.Sprintf("%s (%s): giving it back failed: %v; %s", nameOf(entry), shipID, err, nextAfterFailure))
		return state
	}
	return next
}

// observe is what runs: the sessions, what each in its launch window did, and for each entry whose session runs its inbox and turn. An inbox is watched only while its session runs, a crewing one from the moment its session runs (#473); its socket is opened again, as after the trierarch stopped, since its session keeps running and calls over it (decision 0026).
// seenInPass is what a pass saw of its watched ships for its snapshot, and the reads of their inboxes that failed.
type seenInPass struct {
	snapshot seen.Snapshot
	unread   []error
}

func (p Pass) observe(ctx context.Context, state reconciler.State, running []sessions.Observed, in *seenInPass) (reconciler.Observed, map[string]string, error) {
	observed := reconciler.Observed{Sessions: []reconciler.Session{}, Launches: map[string]reconciler.LaunchSeen{}, Ships: map[string]reconciler.Seen{}, StartProblems: map[string]string{}, FailureReasons: map[string]string{}}
	versions := map[string]string{}
	statusOf := map[string]string{}
	for _, session := range running {
		observed.Sessions = append(observed.Sessions, reconciler.Session{ShipID: session.ShipID, Status: session.Status, IsOtherVersion: session.IsOtherVersion})
		statusOf[session.ShipID] = session.Status
		if session.Status == reconciler.SessionExited {
			observed.FailureReasons[session.ShipID] = session.ExitReason
			if entry, ok := state.Entries[session.ShipID]; ok && (entry.State == "running" || entry.State == "crewing") {
				p.keepEnd(entry, session.ExitReason)
			}
		}
	}
	for _, shipID := range sortedIDs(state.Entries) {
		entry := state.Entries[shipID]
		harness, ok := p.Harnesses[entry.Harness]
		status, hasSession := statusOf[shipID]
		// Asked only of an entry whose session would start: a running session keeps the login it started with (K3).
		if entry.State == "restarting" || (entry.State == "running" && !hasSession) {
			if problem := p.startProblem(entry, p.loginOf(entry)); problem != "" {
				observed.StartProblems[shipID] = problem
			} else if ok && p.isWaitingForGuardRules(ctx, harness, entry) {
				// It waits, restarting, until the rules of its settings version are kept again, or its wait is over.
				observed.StartProblems[shipID] = "waiting for the guard rules of its settings version"
			}
		}
		if !ok || entry.Folder == "" {
			continue
		}
		isCrewed := entry.State == "running" || entry.State == "restarting" || entry.State == "crashed" || (entry.State == "crewing" && hasSession)
		if isCrewed && entry.ShipFolder != "" && !p.Workspace.HasShipFolder(entry.ShipFolder) {
			observed.ShipFoldersGone = append(observed.ShipFoldersGone, shipID)
			continue
		}
		if entry.State == "running" && status == reconciler.SessionExited {
			if reason := harness.FailureReason(entry); reason != "" {
				if processReason := observed.FailureReasons[shipID]; processReason != "" {
					reason = processReason + "; " + reason
				}
				observed.FailureReasons[shipID] = reason
			}
		}
		if entry.LaunchedAt != "" && status == reconciler.SessionRunning {
			launch := harness.LaunchSeen(entry)
			if launch.Kind == reconciler.LaunchRefused {
				// The model the settings picked is the one named, else the one the refusal names.
				if model := entry.Options[modelOption]; model != "" {
					launch.Model = model
				}
				if _, ok := versions[entry.Harness]; !ok && p.VersionOf != nil {
					versions[entry.Harness] = p.VersionOf(entry.Harness)
				}
			}
			observed.Launches[shipID] = launch
		}
		isWatched := (entry.State == "running" || entry.State == "crewing") && status == reconciler.SessionRunning
		// Its identity is looked at too while the trierarch would report on its behalf, as when its session exits in this pass (#664). An entry with no crew token is crewed again, so its identity says nothing.
		holdsIdentity := entry.State == "running" || entry.State == "restarting" || entry.State == "crashed"
		if (!isWatched && !holdsIdentity) || entry.CrewToken == "" {
			continue
		}
		if !harness.HasIdentity(entry) {
			observed.WithoutIdentity = append(observed.WithoutIdentity, shipID)
			continue
		}
		if !isWatched {
			continue
		}
		if _, err := p.Sockets.Open(shipID, entry.ShipFolder); err != nil {
			return observed, versions, err
		}
		turn := harness.Turn(entry)
		turnAt := p.Now().UTC().Format(isoMillis)
		// The store is asked only when a hand-over could follow.
		isHolding := turn.State == reconciler.TurnIdle && harness.IsHolding(entry)
		inbox, err := p.Fleet.Inbox(entry.CrewToken)
		if err != nil {
			// Seen as nothing waiting, so nothing is handed to it in this pass.
			in.unread = append(in.unread, fmt.Errorf("read the inbox of %s (%s): %w", nameOf(entry), shipID, err))
			continue
		}
		isKeyNotReady := entry.Login == "apiKey" && p.Logins != nil && !p.Logins.IsKeyReady(entry.Harness)
		in.snapshot.Ships[shipID] = seen.Ship{
			Inbox: seen.Inbox{Waiting: inbox.Waiting, Forced: inbox.Forced, SeenAt: p.Now().UTC().Format(isoMillis)},
			Turn:  seen.Turn{State: turn.State, Since: turn.Since, SeenAt: turnAt},
		}
		observed.Ships[shipID] = reconciler.Seen{Inbox: inbox, Turn: turn.State, IsHolding: isHolding, IsKeyNotReady: isKeyNotReady}
	}
	return observed, versions, nil
}

// modelOption is the option that names the model a session launches with.
const modelOption = "model"

func sortedIDs(entries map[string]reconciler.Entry) []string {
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (p Pass) put(state reconciler.State, entry reconciler.Entry) (reconciler.State, error) {
	state.Entries[entry.ShipID] = entry
	return state, p.Store.Save(state)
}

func (p Pass) remove(state reconciler.State, shipID string) (reconciler.State, error) {
	delete(state.Entries, shipID)
	return state, p.Store.Save(state)
}

func (p Pass) harnessOf(entry reconciler.Entry) (Harness, error) {
	harness, ok := p.Harnesses[entry.Harness]
	if !ok {
		return nil, fmt.Errorf("no adapter for the harness %s", entry.Harness)
	}
	return harness, nil
}

func (p Pass) carryOut(ctx context.Context, state reconciler.State, action reconciler.Action) (reconciler.State, error) {
	entry, isEntry := state.Entries[action.ShipID]
	switch action.Kind {
	case reconciler.Crew:
		if !isEntry {
			return state, nil
		}
		return p.crew(ctx, state, entry, action.IsResumed)
	case reconciler.Launch:
		if !isEntry {
			return state, nil
		}
		return p.launch(ctx, state, entry)
	case reconciler.Stop:
		return state, p.stop(action.ShipID)
	case reconciler.Release:
		if !isEntry {
			return state, nil
		}
		return p.release(ctx, state, entry)
	case reconciler.Confirm:
		return state, p.Fleet.ConfirmRelease(action.ShipID, nil)
	case reconciler.Forget:
		// Its request is no longer assigned here, as when its ship is retired or moved to another trierarch: its workspace goes as a release's does (gap rule 1).
		if err := p.stop(action.ShipID); err != nil {
			return state, err
		}
		p.forgetApprovals(ctx, *action.Entry)
		if err := p.endWorkspace(*action.Entry); err != nil {
			return state, err
		}
		p.Log(fmt.Sprintf("%s (%s): its request is no longer assigned here, so its session ended and its worktree was removed", nameOf(*action.Entry), action.ShipID))
		return p.remove(state, action.ShipID)
	case reconciler.WriteStatus:
		return p.writeCrewStatus(ctx, state, action)
	case reconciler.Report:
		// Keep the cleaned restart evidence even when reporting to the fleet fails or its identity is gone.
		if strings.HasPrefix(action.Note, "blocked: session crashed") {
			note := action.Note
			if action.FailedStart != "" {
				note += ": " + action.FailedStart
			}
			p.Log(fmt.Sprintf("%s (%s): %s", nameOf(entry), action.ShipID, note))
		}
		if !isEntry || entry.CrewToken == "" || entry.Folder == "" {
			return state, nil
		}
		harness, err := p.harnessOf(entry)
		if err != nil || !harness.HasIdentity(entry) {
			p.Log(fmt.Sprintf("%s (%s): not reported %s, as its folder holds no identity", nameOf(entry), entry.ShipID, action.Note))
			return state, nil
		}
		return state, p.Fleet.ReportFor(entry.CrewToken, "blocked", action.Note)
	case reconciler.GiveBack:
		return p.giveBack(state, action.ShipID, action.SettingsVersion, action.Reason, action.Entry)
	case reconciler.ModelRefused:
		return state, p.modelRefused(action)
	case reconciler.IdentityGone:
		return state, p.identityGone(action)
	case reconciler.Crashed:
		return state, p.crashed(action)
	case reconciler.StoppedOffering:
		p.tellStopped(action.FailedStarts)
		return state, nil
	case reconciler.Wake, reconciler.Force:
		if !isEntry || entry.Folder == "" {
			return state, nil
		}
		err := p.handOver(entry, action)
		var disabled *guard.DisabledError
		if errors.As(err, &disabled) {
			return p.giveBack(state, entry.ShipID, entry.SettingsVersion, disabled.Error(), &entry)
		}
		return state, err
	case reconciler.RemoveStray:
		return state, p.removeStray(state, action.Folder)
	case reconciler.Clear:
		return p.clear(state, action)
	}
	return state, fmt.Errorf("no such action %s", action.Kind)
}

func nameOf(entry reconciler.Entry) string {
	if entry.ShipName != "" {
		return entry.ShipName
	}
	return entry.ShipID
}

// crew crews the ship (crew:run): once its harness can start a session, makes the workspace, gets its starting prompt and registers with the secret, so the session never sees it; writes the folder's identity and starts the harness, the status crewing, until its session shows activity in its launch window (#382). A ship another session crews before its crew is left; one gone is forgotten; a resumed crew whose ship is crewed holds it by its own lease: with the crew token its entry keeps, as a new settings version's does, it is crewed again under that lease, never released, as core removes the crew request on a release (#367); one that lost its register reply is released and crewed again.
func (p Pass) crew(ctx context.Context, state reconciler.State, entry reconciler.Entry, isResumed bool) (reconciler.State, error) {
	harness, err := p.harnessOf(entry)
	if err != nil {
		return state, err
	}
	// A guarded session starts only with the rules of its settings version (guard design 4.5): it waits for them, and is given back
	// before it registers when they did not arrive in time.
	state, gate, isHeld, err := p.heldByGuard(ctx, state, harness, entry)
	if err != nil || isHeld {
		return state, err
	}
	entry = gate.entry
	if entry.IsOldLayout && entry.CrewToken != "" {
		return p.crewInTheShipFolderLayout(ctx, state, entry, harness)
	}
	if entry.IsShipFolderGone {
		return p.crewInAFreshShipFolder(ctx, state, entry, harness)
	}
	ship, err := p.Fleet.Ship(entry.ShipID)
	if err != nil {
		return state, err
	}
	switch {
	case ship.Status == "notFound" || ship.Status == "retired":
		// Forgotten as a request no longer assigned here is.
		if err := p.stop(entry.ShipID); err != nil {
			return state, err
		}
		p.forgetApprovals(ctx, entry)
		if err := p.deleteIdentity(entry); err != nil {
			return state, err
		}
		return p.remove(state, entry.ShipID)
	case ship.Status == "crewed" && !isResumed:
		p.Log(fmt.Sprintf("%s (%s): crewed by another session, so the trierarch leaves it", ship.Name, entry.ShipID))
		return p.remove(state, entry.ShipID)
	case ship.Status == "crewed" && entry.CrewToken == "":
		if err := p.Fleet.Release(entry.ShipID); err != nil {
			return state, err
		}
	}
	// One its entry holds the crew token of, as a new settings version's does, is crewed again under the lease it holds: core removes the crew request on a release (#367).
	isUnderItsLease := ship.Status == "crewed" && entry.CrewToken != ""
	if entry.IsReleasedElsewhere {
		var err error
		if state, entry, err = p.freshAfterReleaseElsewhere(ctx, state, entry); err != nil {
			return state, err
		}
	}
	if err := p.Fleet.WriteStatus(entry.ShipID, "crewing", 0, ""); err != nil {
		return state, err
	}
	// Registered only once the crew can start, so a crew that cannot never takes the ship's lease (#827).
	if problem := harness.Problem(); problem != nil {
		return state, problem
	}
	// A ship crewed fresh keeps every file of its own in its ship's folder, kept before anything is made in it; one crewed before the
	// ship folders keeps its workspace where it was.
	if entry.Folder == "" && entry.ShipFolder == "" {
		entry.ShipFolder = p.Workspace.ShipFolderOf(entry.ShipID)
		if state, err = p.put(state, entry); err != nil {
			return state, err
		}
	}
	folder, err := p.Workspace.Prepare(entry, ship.Name)
	if err != nil {
		return p.keptMainMade(state, entry, err)
	}
	// Kept at once, so a crew that stops here knows the workspace to remove.
	entry.ShipName, entry.Folder, entry.MadeMain = ship.Name, folder, madeMainOf(entry.Workspace)
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	// A login that cannot start it is this computer's state (api keys A5): given back at once, it may be crewed on another. Asked in its folder with its options, whose own settings count (K6).
	login := p.loginOf(entry)
	if problem := p.startProblem(entry, login); problem != "" {
		return p.giveBack(state, entry.ShipID, entry.SettingsVersion, problem, &entry)
	}
	// Settings that keep the guard from running are this computer's state too: given back before it registers (guard design 4.6).
	if state, _, isHeld, err := p.heldByGuard(ctx, state, harness, entry); err != nil || isHeld {
		return state, err
	}
	crewToken := entry.CrewToken
	if !isUnderItsLease {
		if crewToken, err = p.registered(entry); err != nil {
			return state, err
		}
	}
	// The crew token stays in the state; the session calls over its ship's socket (decision 0026).
	entry.CrewToken = crewToken
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	socket, err := p.Sockets.Open(entry.ShipID, entry.ShipFolder)
	if err != nil {
		return state, err
	}
	identity := plugin.Identity{FleetURL: p.FleetURL, ShipID: entry.ShipID, ShipName: ship.Name, Socket: socket, Squadron: entry.Squadron}
	if err := harness.WriteIdentity(entry, identity, crewToken); err != nil {
		return state, err
	}
	p.readOwnerRoot(ctx, entry)
	launchID := p.NewLaunchID()
	starting := entry
	starting.Login = login
	state, entry, isStarted, err := p.startSession(ctx, state, harness, sessionStart{entry: entry, starting: starting, isFirstStart: !entry.HasStarted, launchID: launchID})
	if err != nil || !isStarted {
		return state, err
	}
	entry.CrewFailures = 0
	entry.HasStarted, entry.LaunchedAt, entry.LaunchID = true, p.Now().UTC().Format(isoMillis), launchID
	entry = startedOn(entry, login, entry.LaunchedAt)
	p.Log(fmt.Sprintf("%s (%s): crewed, %s started in %s", ship.Name, entry.ShipID, entry.Harness, folder))
	return p.put(state, entry)
}

// registered registers the ship with a new starting prompt's secret, so the session never sees it: the crew token its lease gives.
func (p Pass) registered(entry reconciler.Entry) (string, error) {
	secret, err := p.Fleet.StartingSecret(entry.ShipID)
	if err != nil {
		return "", err
	}
	return p.Fleet.RegisterShip(entry.ShipID, secret, entry.Harness)
}

// freshAfterReleaseElsewhere forgets the approvals and removes the workspace of a ship released elsewhere before it is crewed again in a fresh one (row 11, #475). Its session stops first, as a release's does, so nothing reads the worktree while a session works in it, whatever the pass's stop did. The entry is saved without its mark only once that is done, so a failed stop or removal is tried again on the next pass.
func (p Pass) freshAfterReleaseElsewhere(ctx context.Context, state reconciler.State, entry reconciler.Entry) (reconciler.State, reconciler.Entry, error) {
	if err := p.stop(entry.ShipID); err != nil {
		return state, entry, err
	}
	// Its lease ended elsewhere: no grant or open request of it survives into the new crew.
	p.forgetApprovals(ctx, entry)
	if err := p.endWorkspace(entry); err != nil {
		return state, entry, err
	}
	p.Log(fmt.Sprintf("%s (%s): released elsewhere, its worktree removed", nameOf(entry), entry.ShipID))
	// Crewed fresh, in a ship's folder of its own, whatever its workspace was.
	entry.IsReleasedElsewhere, entry.Folder, entry.ShipFolder = false, "", ""
	state, err := p.put(state, entry)
	return state, entry, err
}

// crewInTheShipFolderLayout crews a ship saved before the ship folder layout (decision 0013) again in a fresh ship folder under the lease
// it holds: its session stops, its workspace goes as a release's does, what it held unsaved logged, and it is crewed as a ship whose
// ship's folder is gone is, a first start telling nobody. The entry is saved without its mark once its workspace is gone, so an
// interruption crews it again in a fresh ship folder.
func (p Pass) crewInTheShipFolderLayout(ctx context.Context, state reconciler.State, entry reconciler.Entry, harness Harness) (reconciler.State, error) {
	if err := p.stop(entry.ShipID); err != nil {
		return state, err
	}
	if err := p.endWorkspace(entry); err != nil {
		return state, err
	}
	p.Log(fmt.Sprintf("%s (%s): crewed before the ship folder layout, its worktree removed, so it is crewed again in a fresh ship folder", nameOf(entry), entry.ShipID))
	entry.IsOldLayout, entry.Folder, entry.ShipFolder, entry.IsShipFolderGone = false, "", "", true
	state, err := p.put(state, entry)
	if err != nil {
		return state, err
	}
	return p.crewInAFreshShipFolder(ctx, state, entry, harness)
}

// madeMainOf is the repository a ship folder's `main/` is made of, kept with its entry so a new settings version naming another
// repository replaces it; none for a configured folder.
func madeMainOf(workspace reconciler.Workspace) string {
	if workspace.Kind != "repositories" {
		return ""
	}
	return workspace.Main.Repository
}

// crewInAFreshShipFolder crews a ship whose ship's folder is gone, removed by hand, again in a fresh one, under the lease it holds:
// core removes the crew request on a release, so the ship is never released and registered again. Its session stops and its identity
// and socket go; then its workspace is made in a new ship's folder, its identity written with the crew token its state keeps, and its
// fresh session given a continuation prompt. Its usage since the last send went with the folder.
func (p Pass) crewInAFreshShipFolder(ctx context.Context, state reconciler.State, entry reconciler.Entry, harness Harness) (reconciler.State, error) {
	if err := p.stop(entry.ShipID); err != nil {
		return state, err
	}
	if err := p.deleteIdentity(entry); err != nil {
		return state, err
	}
	p.Log(fmt.Sprintf("%s (%s): its ship's folder %s is gone, so it is crewed again in a fresh one", nameOf(entry), entry.ShipID, entry.ShipFolder))
	entry.ShipFolder = p.Workspace.ShipFolderOf(entry.ShipID)
	folder, err := p.Workspace.Prepare(entry, entry.ShipName)
	if err != nil {
		return state, err
	}
	entry.Folder, entry.MadeMain = folder, madeMainOf(entry.Workspace)
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	socket, err := p.Sockets.Open(entry.ShipID, entry.ShipFolder)
	if err != nil {
		return state, err
	}
	identity := plugin.Identity{FleetURL: p.FleetURL, ShipID: entry.ShipID, ShipName: entry.ShipName, Socket: socket, Squadron: entry.Squadron}
	if err := harness.WriteIdentity(entry, identity, entry.CrewToken); err != nil {
		return state, err
	}
	login := p.loginOf(entry)
	launchID := p.NewLaunchID()
	starting := entry
	starting.Login = login
	starting.FirstPrompt = "This is a continuation of an existing crew request in a fresh session. Your previous conversation is unavailable. Recover the current task and progress from the fleet before acting; do not repeat completed work."
	state, entry, isStarted, err := p.startSession(ctx, state, harness, sessionStart{entry: entry, starting: starting, isFirstStart: true, launchID: launchID})
	if err != nil || !isStarted {
		return state, err
	}
	entry.IsShipFolderGone, entry.HasStarted, entry.LaunchedAt, entry.LaunchID = false, true, p.Now().UTC().Format(isoMillis), launchID
	entry = startedOn(entry, login, entry.LaunchedAt)
	p.Log(fmt.Sprintf("%s (%s): crewed again, %s started in %s", entry.ShipName, entry.ShipID, entry.Harness, folder))
	return p.put(state, entry)
}

// launch starts the entry's session again in its folder, continuing, its first minute checked from now (#397). The session that held its messages is gone: its store marks them for the session started now (#756).
func (p Pass) launch(ctx context.Context, state reconciler.State, entry reconciler.Entry) (reconciler.State, error) {
	harness, err := p.harnessOf(entry)
	if err != nil || entry.Folder == "" {
		return state, err
	}
	launchID := p.NewLaunchID()
	login := p.loginOf(entry)
	starting := entry
	starting.Login = login
	state, entry, isStarted, err := p.startSession(ctx, state, harness, sessionStart{entry: entry, starting: starting, isAgain: true, launchID: launchID})
	if err != nil || !isStarted {
		return state, err
	}
	entry.LaunchedAt, entry.LaunchID = p.Now().UTC().Format(isoMillis), launchID
	entry = startedOn(entry, login, entry.LaunchedAt)
	p.Log(fmt.Sprintf("%s (%s): started again in %s", nameOf(entry), entry.ShipID, entry.Folder))
	return p.put(state, entry)
}

// release ends what a removed request held (row 7): the session stops, the lease ends, then the workspace goes; only then is the request confirmed.
func (p Pass) release(ctx context.Context, state reconciler.State, entry reconciler.Entry) (reconciler.State, error) {
	if err := p.stop(entry.ShipID); err != nil {
		return state, err
	}
	if err := p.endApprovals(ctx, entry); err != nil {
		return state, err
	}
	ship, err := p.Fleet.Ship(entry.ShipID)
	if err != nil {
		return state, err
	}
	if ship.Status == "crewed" {
		if p.ToolCalls != nil {
			if err := p.flushToolCalls(ctx, state, entry); err != nil {
				return state, err
			}
		}
		if p.ReportBeforeRelease != nil {
			if err := p.ReportBeforeRelease(); err != nil {
				return state, fmt.Errorf("report working time before releasing %s: %w", entry.ShipID, err)
			}
		}
		if err := p.Fleet.Release(entry.ShipID); err != nil {
			return state, err
		}
	}
	if err := p.endWorkspaceBeforeRemoval(entry, func() error {
		if entry.ReleaseReport != nil {
			return nil
		}
		report := p.Workspace.ReleaseReport(ctx, entry)
		entry.ReleaseReport = &report
		var err error
		state, err = p.put(state, entry)
		if err != nil {
			entry.ReleaseReport = nil
			state.Entries[entry.ShipID] = entry
		}
		return err
	}); err != nil {
		return state, err
	}
	if p.GuardRules != nil {
		forget, cancel := context.WithTimeout(ctx, guardReadWait)
		err := p.GuardRules.Forget(forget, entry.ShipID)
		cancel()
		if err != nil {
			return state, err
		}
	}
	if err := p.confirmRelease(entry); err != nil {
		return state, err
	}
	p.Log(fmt.Sprintf("%s (%s): released, its worktree removed", nameOf(entry), entry.ShipID))
	return p.remove(state, entry.ShipID)
}

// giveBack gives back a request it cannot crew, with why. The session of the entry it crewed with stops first; then, given back or refused, its workspace goes as a release's does, and the entry only after it, so a failed removal is tried again on the next pass, the request then no longer assigned here.
func (p Pass) giveBack(state reconciler.State, shipID string, settingsVersion int, reason string, entry *reconciler.Entry) (reconciler.State, error) {
	reason = p.maskedReason(reason)
	kept := ""
	if entry != nil {
		kept = p.keepGivenBackEnd(*entry, reason)
		if err := p.stop(shipID); err != nil {
			return state, err
		}
		if err := p.endApprovals(context.Background(), *entry); err != nil {
			return state, err
		}
	}
	name, err := p.Fleet.Name()
	if err != nil {
		return state, err
	}
	given := cutToUTF16(name+": "+reason, reasonMaxLength)
	refusal, err := p.Fleet.GiveBack(shipID, settingsVersion, given)
	if err != nil {
		return state, err
	}
	if refusal != nil {
		p.Log(fmt.Sprintf("The fleet refused to take back the crew request of %s: %s: %s", shipID, refusal.Code, refusal.Message))
		if state, err = p.refuse(state, shipID, settingsVersion, reason); err != nil {
			return state, err
		}
	}
	if entry != nil {
		if err := p.endWorkspace(*entry); err != nil {
			return state, err
		}
		if state, err = p.remove(state, shipID); err != nil {
			return state, err
		}
	}
	if refusal == nil {
		p.Log(fmt.Sprintf("%s: given back, %s%s", shipID, given, kept))
	}
	return state, nil
}

// maskedReason is a reason as the given-back record shows it: through the same masker, before it is cut, sent or logged. Without a home there are no credentials to load, so it stands as it is.
func (p Pass) maskedReason(reason string) string {
	if p.Paths.Home == "" {
		return reason
	}
	masker, err := mask.Load(context.Background(), p.Paths)
	if err != nil {
		return "not shown: cannot load known secrets to mask the reason"
	}
	return masker.Line(reason)
}

// reasonMaxLength is how long a given-back reason may be, in the UTF-16 units a JavaScript string counts them in, as the fleet counts them.
const reasonMaxLength = 200

// cutToUTF16 cuts text to at most length UTF-16 units, as today's trierarch cuts it with slice.
func cutToUTF16(text string, length int) string {
	units := utf16.Encode([]rune(text))
	if len(units) <= length {
		return text
	}
	return string(utf16.Decode(units[:length]))
}

// refuse keeps a request the trierarch cannot crew, and the fleet will not take back, as refused at its settings version, and tells its ship's owner once.
func (p Pass) refuse(state reconciler.State, shipID string, settingsVersion int, why string) (reconciler.State, error) {
	ship, err := p.Fleet.Ship(shipID)
	if err != nil {
		return state, err
	}
	named := notices.Ship{ID: shipID, Name: ship.Name}
	key := fmt.Sprintf("trierarch:refused:%s:%d", shipID, settingsVersion)
	if _, err := p.reportTrouble(named, key, func(bool) string { return notices.SettingsRefused(named, settingsVersion, why) }); err != nil {
		return state, err
	}
	state.Refused = maps.Clone(state.Refused)
	if state.Refused == nil {
		state.Refused = map[string]int{}
	}
	state.Refused[shipID] = settingsVersion
	p.Log(fmt.Sprintf("Cannot crew %s (%s), settings version %d: %s", nameOfShip(named), shipID, settingsVersion, why))
	return state, p.Store.Save(state)
}

// handOver hands a message over to the entry's session, forced or not.
func (p Pass) handOver(entry reconciler.Entry, action reconciler.Action) error {
	harness, err := p.harnessOf(entry)
	if err != nil {
		return err
	}
	var isHanded bool
	if action.Kind == reconciler.Force {
		isHanded, err = harness.ForceOver(entry, action.IsTurnBusy)
	} else {
		isHanded, err = harness.HandOver(entry)
	}
	if err != nil || !isHanded {
		return err
	}
	switch {
	case action.Kind == reconciler.Wake:
		p.Log(fmt.Sprintf("%s (%s): handed a message over", nameOf(entry), entry.ShipID))
	case action.IsTurnBusy:
		p.Log(fmt.Sprintf("%s (%s): stopped its turn and handed a forced message over", nameOf(entry), entry.ShipID))
	default:
		p.Log(fmt.Sprintf("%s (%s): handed a forced message over", nameOf(entry), entry.ShipID))
	}
	return nil
}

// deleteIdentity removes the entry's identity, and with it its ship's socket, as nothing calls over it any more (decision 0026).
func (p Pass) deleteIdentity(entry reconciler.Entry) error {
	p.Sockets.Close(entry.ShipID, entry.ShipFolder)
	if entry.Folder == "" {
		return nil
	}
	// Even without its identity: the harness may keep more for the ship, as Claude Code keeps its home in a container.
	if harness, err := p.harnessOf(entry); err == nil {
		return harness.DeleteIdentity(entry)
	}
	return nil
}

// endWorkspace ends the workspace of an entry whose crew ended here (gap rule 1): what runs in its worktree stops, its last usage is sent, its identity goes, then a worktree it made is removed whatever it holds. What it held is logged. A usage send that fails leaves it all for the next pass. A configured folder is never removed.
func (p Pass) endWorkspace(entry reconciler.Entry) error {
	return p.endWorkspaceBeforeRemoval(entry, nil)
}

func (p Pass) endWorkspaceBeforeRemoval(entry reconciler.Entry, beforeRemoval func() error) error {
	isWorktree := entry.Folder != "" && entry.Workspace.Kind == "repositories"
	// The ship's folder goes whole, so what runs anywhere in it stops, not only in its repositories (#436); a ship crewed before the ship folders has only its worktree. A configured folder is never stopped in.
	stopFolder := entry.ShipFolder
	if stopFolder == "" && isWorktree {
		stopFolder = entry.Folder
	}
	if stopFolder != "" && p.FolderProcesses != nil {
		if _, err := p.FolderProcesses.StopIn(stopFolder); err != nil {
			return err
		}
	}
	// Its usage goes before its folder: what it used since the last send would be lost with it.
	if entry.Folder != "" && p.SendReleasedUsage != nil {
		if err := p.SendReleasedUsage(entry); err != nil {
			return err
		}
	}
	if err := p.deleteIdentity(entry); err != nil {
		return err
	}
	if err := p.removeEnd(entry.ShipID); err != nil {
		return err
	}
	var held []workspace.Held
	if isWorktree {
		var err error
		held, err = p.heldIn(entry)
		if err != nil {
			// What it holds is not known, so it is not removed unlogged: the next pass reads it again.
			return err
		}
	}
	if beforeRemoval != nil {
		if err := beforeRemoval(); err != nil {
			return err
		}
	}
	if err := p.Workspace.Remove(entry); err != nil {
		return err
	}
	for _, each := range held {
		if len(each.Unsaved) > 0 {
			p.Log(fmt.Sprintf("Discarded from the worktree of %s (%s), %s: %s", nameOf(entry), entry.ShipID, each.Folder, strings.Join(each.Unsaved, "; ")))
		}
	}
	return nil
}

// heldIn is what removing the entry's workspace would discard, by each repository's folder: each repository of its ship folder, or the
// one worktree of a ship saved before the ship folder layout.
func (p Pass) heldIn(entry reconciler.Entry) ([]workspace.Held, error) {
	if !entry.IsOldLayout {
		return p.Workspace.UnsavedInShipFolder(entry.Folder)
	}
	unsaved, err := p.Workspace.Unsaved(entry.Folder)
	if err != nil {
		return nil, err
	}
	return []workspace.Held{{Folder: entry.Folder, Unsaved: unsaved}}, nil
}

// removeStray removes a folder under the root no crewed ship uses (gap rule 2): an orphan worktree, a session's own clone, a folder git
// does not know. What runs in it stops first, as it would be left running from a folder that is gone; then it is removed, whatever it
// holds, and what it held is logged. A failure leaves it to the next pass.
func (p Pass) removeStray(state reconciler.State, folder string) error {
	// An entry crewed earlier in this pass works here now: the reconcile saw it with no folder.
	for _, entry := range state.Entries {
		for _, used := range []string{entry.Folder, entry.ShipFolder} {
			if used != "" && (used == folder || strings.HasPrefix(used, folder+"/") || strings.HasPrefix(folder, used+"/")) {
				return nil
			}
		}
	}
	stopped, err := p.FolderProcesses.StopIn(folder)
	if err != nil {
		return err
	}
	// What a folder git does not read held is not known; it goes all the same.
	held, err := p.Workspace.Unsaved(folder)
	if err != nil {
		held = nil
	}
	if err := p.Workspace.RemoveWorktree(folder); err != nil {
		return err
	}
	line := "Removed " + folder + ", a folder under the root no crewed ship uses"
	if stopped == 1 {
		line += ", after stopping 1 process in it"
	} else if stopped > 1 {
		line += fmt.Sprintf(", after stopping %d processes in it", stopped)
	}
	if len(held) > 0 {
		line += ", discarding: " + strings.Join(held, "; ")
	}
	p.Log(line)
	return nil
}

// clear carries out a clear request (decision 0032): no worktree is kept, so it is confirmed not-kept.
func (p Pass) clear(state reconciler.State, action reconciler.Action) (reconciler.State, error) {
	if err := p.Fleet.ConfirmCleared(action.ShipID, action.Repository, "not-kept"); err != nil {
		return state, err
	}
	p.Log(fmt.Sprintf("%s: cleared, no kept %s worktree of it here", action.ShipID, action.Repository))
	return state, nil
}

// modelRefused keeps the model a session refused as refused at its harness's version, so this machine offers it no more, and tells argo once per harness, version and model (#382).
func (p Pass) modelRefused(action reconciler.Action) error {
	if err := p.RefuseModel(action.Harness, action.Model); err != nil {
		return err
	}
	ship := notices.Ship{ID: action.ShipID, Name: action.ShipName}
	key := fmt.Sprintf("trierarch:refused-model:%s:%s:%s", action.Harness, action.Version, action.Model)
	if err := p.Fleet.ReportToArgo(notices.ModelRefused(ship, action.Harness, action.Version, action.Model), key); err != nil {
		return err
	}
	p.Log(fmt.Sprintf("%s (%s): %s %s refused %s, offered no more at this version", nameOfShip(ship), action.ShipID, action.Harness, action.Version, action.Model))
	return nil
}

// identityGone tells argo that a ship's folder holds no identity: the trierarch cannot report on its behalf or see its inbox, so nothing wakes it while its lease holds (#659, #664).
func (p Pass) identityGone(action reconciler.Action) error {
	ship := notices.Ship{ID: action.ShipID, Name: action.ShipName}
	key := fmt.Sprintf("trierarch:identity-gone:%s:%s", action.ShipID, p.Now().UTC().Format(isoMillis))
	if err := p.Fleet.ReportToArgo(notices.IdentityGone(ship), key); err != nil {
		return err
	}
	p.Log(fmt.Sprintf("%s (%s): its folder holds no identity, so it is no longer woken; argo told", nameOfShip(ship), action.ShipID))
	return nil
}

// tellStopped tells argo, once per stop, that the machine stopped offering itself, with the first reason (#853); a failure to tell is logged, and the pass goes on.
func (p Pass) tellStopped(starts *failedstarts.Starts) {
	if starts == nil || starts.Stopped == nil {
		return
	}
	p.Log(fmt.Sprintf("The machine stops offering itself: the starts of %d ships failed in a row, first: %s; it offers itself again %d minutes after its last failed start", len(starts.ShipIDs), starts.Reason, int(failedstarts.ProbeAfter.Minutes())))
	if err := p.Fleet.ReportToArgo(notices.StoppedOffering(len(starts.ShipIDs), starts.Reason), "trierarch:stopped-offering:"+starts.Stopped.Since); err != nil {
		p.Log(fmt.Sprintf("Could not tell argo the machine stopped offering itself: %v", err))
	}
}

// isoMillis is a time as today's trierarch writes it in a key, to the millisecond in UTC.
const isoMillis = "2006-01-02T15:04:05.000Z"

func nameOfShip(ship notices.Ship) string {
	if ship.Name != "" {
		return ship.Name
	}
	return ship.ID
}

// argoName is argo's name: trouble of a ship argo owns, or of one with no owner, goes to argo by name.
const argoName = "argo"

// crashed tells the ship's owner its session's restart budget is spent (decision 0045): its owner as the fleet holds it now, argo when argo owns it. When the fleet refuses the report to a person's ship, as when no rule lets this trierarch reach it, argo is told instead, with why.
func (p Pass) crashed(action reconciler.Action) error {
	ship := notices.Ship{ID: action.ShipID, Name: action.ShipName}
	told, err := p.reportTrouble(ship, action.Key, func(isForArgo bool) string {
		return notices.Crash(ship, action.Exits, action.FailedStart, isForArgo, action.FailureReason)
	})
	if err != nil {
		return err
	}
	p.Log(fmt.Sprintf("%s (%s): crashed, its restart budget spent; %s told", nameOfShip(ship), action.ShipID, told))
	return nil
}

// reportTrouble tells a ship's owner of trouble with its crew and answers the name of the ship told.
func (p Pass) reportTrouble(ship notices.Ship, key string, text func(isForArgo bool) string) (string, error) {
	requests, err := p.Fleet.AssignedRequests()
	if err != nil {
		return "", err
	}
	var ownerID, ownerName string
	for _, request := range requests {
		if request.ShipID == ship.ID && request.OwnerShipID != nil && request.OwnerName != nil {
			ownerID, ownerName = *request.OwnerShipID, *request.OwnerName
		}
	}
	if ownerID == "" || ownerName == argoName {
		return argoName, p.Fleet.ReportToArgo(text(true), key)
	}
	refusal, err := p.Fleet.ReportToOwner(ownerID, text(false), key)
	if err != nil {
		return "", err
	}
	if refusal == nil {
		return ownerName, nil
	}
	p.Log(fmt.Sprintf("Could not reach %s (%s), the owner of %s (%s): %s: %s; argo is told instead", ownerName, ownerID, nameOfShip(ship), ship.ID, refusal.Code, refusal.Message))
	return argoName, p.Fleet.ReportToArgo(notices.OwnerUnreachable(text(true), ownerName, refusal.Code, refusal.Message), key+":owner-unreachable")
}

// tellKeysNotReady tells argo once per harness and state of its API key while ships on it wait (api keys K9): the harness, the state since when and those ships. A key ready again is forgotten, so a later state is told again; a key no ship here is on is nobody's concern. A failure to tell is logged and tried again on the next pass.
func (p Pass) tellKeysNotReady(state reconciler.State) (reconciler.State, error) {
	if p.Logins == nil {
		return state, nil
	}
	onKey := []reconciler.Entry{}
	for _, shipID := range sortedIDs(state.Entries) {
		entry := state.Entries[shipID]
		login := entry.Login
		if login == "" {
			login = p.loginOf(entry)
		}
		if login == "apiKey" {
			onKey = append(onKey, entry)
		}
	}
	harnesses := []string{}
	for _, entry := range onKey {
		if !slices.Contains(harnesses, entry.Harness) {
			harnesses = append(harnesses, entry.Harness)
		}
	}
	slices.Sort(harnesses)
	told := map[string]string{}
	for _, harness := range harnesses {
		key, at := p.Logins.KeyState(harness)
		if key == "ready" {
			continue
		}
		if state.KeysTold[harness] == key {
			told[harness] = key
			continue
		}
		ships := []notices.Ship{}
		for _, entry := range onKey {
			if entry.Harness == harness {
				ships = append(ships, notices.Ship{ID: entry.ShipID, Name: entry.ShipName})
			}
		}
		if err := p.Fleet.ReportToArgo(notices.KeyNotReady(harness, key, at, ships), fmt.Sprintf("trierarch:key:%s:%s:%s", harness, key, at)); err != nil {
			p.Log(fmt.Sprintf("Could not tell argo that %s's API key is not ready: %v", harness, err))
			continue
		}
		told[harness] = key
	}
	if maps.Equal(told, state.KeysTold) || (len(told) == 0 && len(state.KeysTold) == 0) {
		return state, nil
	}
	if len(told) == 0 {
		told = nil
	}
	state.KeysTold = told
	return state, p.Store.Save(state)
}

// reconcile reads the requests, what runs and the ships' inboxes, saves what the reconciler made of them and answers the actions to carry out. It answers the latest state it saved, or was given, with the error.
func (p Pass) reconcile(ctx context.Context, state reconciler.State, in *seenInPass) (reconciler.State, []reconciler.Action, error) {
	requests, err := p.Fleet.AssignedRequests()
	if err != nil {
		return state, nil, err
	}
	clears, err := p.Fleet.PendingClears()
	if err != nil {
		return state, nil, err
	}
	running, err := p.Sessions.List()
	if err != nil {
		return state, nil, err
	}
	observed, versions, err := p.observe(ctx, state, running, in)
	if err != nil {
		return state, nil, err
	}
	if observed.Folders, err = p.Workspace.FoldersUnderRoot(); err != nil {
		return state, nil, err
	}
	now := p.Now()
	marksLaunches, missingPlugins, notOffered := p.launchMarks()
	context := reconciler.Context{Requests: requests, Clears: clears, Observed: observed, Now: now, Harnesses: p.Offered, Repositories: p.Repositories, Folders: p.Folders, RunningCap: p.RunningCap, Versions: versions, Options: p.Offers(), McpServers: p.mcpServers(), Configuration: p.Configuration(), Trusted: p.Trusted(), ConfigurationFile: p.ConfigurationFile, MarksLaunches: marksLaunches, MissingPlugins: missingPlugins, NotOffered: notOffered, FirstRestartDelay: p.FirstRestartDelay}
	// A request for a model its harness does not list may name one the vendor added since: the harness's models are confirmed again before the request is given back (#333).
	if p.ConfirmModels != nil {
		if harnesses := p.modelsToConfirm(state, context); len(harnesses) > 0 {
			for _, harness := range harnesses {
				p.ConfirmModels(harness)
			}
			// The settings too: a model the confirming found launches with the flag it found (#335).
			context.Options, context.Configuration = p.Offers(), p.Configuration()
		}
	}
	next, actions := reconciler.Reconcile(state, context)
	next.PassFailure = nil
	next.MissingPlugins, next.NotOffered = notOfferedState(missingPlugins, notOffered)
	if err := p.Store.Save(next); err != nil {
		return state, nil, err
	}
	if next, err = p.tellKeysNotReady(next); err != nil {
		return next, nil, err
	}
	return next, actions, nil
}

// notOfferedState are the harnesses whose plugin could not be found and those not offered with why, by harness, as the state keeps them for the report; none when there are none.
func notOfferedState(missingPlugins []string, notOffered map[string]string) ([]string, []reconciler.NotOfferedHarness) {
	var missing []string
	if len(missingPlugins) > 0 {
		missing = slices.Sorted(slices.Values(missingPlugins))
	}
	var offeredNot []reconciler.NotOfferedHarness
	for _, harness := range slices.Sorted(maps.Keys(notOffered)) {
		offeredNot = append(offeredNot, reconciler.NotOfferedHarness{Harness: harness, Reason: notOffered[harness]})
	}
	return missing, offeredNot
}

// launchMarks reads whether each harness's aeolus-fleet plugin marks launches, which harnesses have no plugin to ask (#1212), one missing never failing the pass for the others, and why the machine does not offer a harness (CC3, CC10).
func (p Pass) launchMarks() (map[string]bool, []string, map[string]string) {
	marksLaunches := map[string]bool{}
	missingPlugins := []string{}
	notOffered := map[string]string{}
	subscriptions := p.subscriptions()
	now := p.Now()
	for _, name := range slices.Sorted(maps.Keys(p.Harnesses)) {
		harness := p.Harnesses[name]
		if reason := harness.NotOfferedReason(); reason != "" {
			notOffered[name] = reason
		} else if reason := usedUpReason(subscriptions[name], now); reason != "" {
			notOffered[name] = reason
		}
		marks, err := harness.MarksLaunches()
		if err != nil {
			missingPlugins = append(missingPlugins, name)
			p.Log(fmt.Sprintf("The aeolus-fleet plugin for %s cannot be used: %v; its requests are given back until it is installed (aeolus-trierarch upgrade)", name, err))
			continue
		}
		marksLaunches[name] = marks
	}
	return marksLaunches, missingPlugins, notOffered
}

// subscriptions are the harnesses' subscription windows by harness; none when the usage cannot be read, which holds no harness back.
func (p Pass) subscriptions() map[string][]usage.WindowReport {
	read := map[string][]usage.WindowReport{}
	if p.ReadUsage == nil {
		return read
	}
	used, err := p.ReadUsage()
	if err != nil {
		p.Log("The subscriptions were not read, so no used-up window holds a harness back: " + err.Error())
		return read
	}
	for _, subscription := range used.Subscriptions {
		read[subscription.Harness] = subscription.Windows
	}
	return read
}

// usedUpReason is why a harness is not offered while a window of its subscription is used up (#263): a window at 100% holds until it resets, so the one that resets last decides. Empty while none is used up, or each has reset.
func usedUpReason(windows []usage.WindowReport, now time.Time) string {
	var holding usage.WindowReport
	var until time.Time
	for _, window := range windows {
		resetsAt, err := time.Parse(time.RFC3339, window.ResetsAt)
		if err != nil || window.UsedPercent < 100 || !resetsAt.After(now) || !resetsAt.After(until) {
			continue
		}
		holding, until = window, resetsAt
	}
	if until.IsZero() {
		return ""
	}
	return fmt.Sprintf("its %s subscription window is used up until %s UTC", windowLength(holding.WindowMinutes), until.UTC().Format("2006-01-02 15:04"))
}

// windowLength is how long a window is, as a person says it: 5-hour, weekly, or in minutes when it is neither.
func windowLength(minutes float64) string {
	switch {
	case minutes == 7*24*60:
		return "weekly"
	case math.Mod(minutes, 24*60) == 0:
		return fmt.Sprintf("%.0f-day", minutes/(24*60))
	case math.Mod(minutes, 60) == 0:
		return fmt.Sprintf("%.0f-hour", minutes/60)
	}
	return fmt.Sprintf("%g-minute", minutes)
}

// watchLoad reads the machine's load and tells argo each resource it started to be low on, once: again only after it recovered and dropped again. What argo was told is kept in the state, so a restart while it stays low tells nothing. A failure is logged; the next read tries again (#400).
func (p Pass) watchLoad() {
	if p.Load == nil {
		return
	}
	load, isFresh := p.Load.Read()
	if load == nil || !isFresh {
		return
	}
	if err := p.tellLow(*load); err != nil {
		p.Log("Could not tell argo the machine is low: " + err.Error())
	}
}

func (p Pass) tellLow(load machineload.Load) error {
	state, err := p.Store.Load()
	if err != nil {
		return err
	}
	low := load.Low()
	for _, resource := range low {
		if slices.Contains(state.LowResources, resource) {
			continue
		}
		key := "low-" + resource + "-" + p.Now().UTC().Format(isoMillis)
		if err := p.Fleet.ReportToArgo(notices.LowResource(resource, load), key); err != nil {
			return err
		}
	}
	if slices.Equal(low, state.LowResources) || (len(low) == 0 && len(state.LowResources) == 0) {
		return nil
	}
	state.LowResources = low
	return p.Store.Save(state)
}

// fleetTime is a time as the fleet accepts it: ISO 8601 in UTC with milliseconds, whatever the machine's zone; as it came when it is not a time, and empty stays empty.
func fleetTime(text string) string {
	at, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return text
	}
	return at.UTC().Format("2006-01-02T15:04:05.000Z")
}

func (p Pass) stop(ship string) error {
	return p.Sessions.Stop(ship)
}
