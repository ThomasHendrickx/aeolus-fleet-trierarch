package cloud

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/failedstarts"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/notices"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// The cloud trierarch's own timings (docs/timings-and-limits.md).
const (
	// RegisterWindow is how long a started cloud session has to register its ship.
	RegisterWindow = 10 * time.Minute
	// SignInInterval is how often at most the claude program's sign-in is read.
	SignInInterval = time.Minute
)

// isoMillis is a time as the trierarch writes it, to the millisecond in UTC.
const isoMillis = "2006-01-02T15:04:05.000Z"

// argoName is argo's name: trouble of a ship argo owns, or of one with no owner, goes to argo by name.
const argoName = "argo"

// Fleet is the fleet as the cloud trierarch calls it, with its own crew token: the crew:run calls for the ships assigned to it,
// and its own ship's report and messages.
type Fleet interface {
	AssignedRequests() ([]reconciler.Request, error)
	CloudShip(shipID string) (fleet.CloudShip, error)
	StartingSecret(shipID string) (string, error)
	ConfirmRelease(shipID string, report *reconciler.ReleaseReport) error
	WriteStatus(shipID string, status string, attempt int, startedAt string) error
	GiveBack(shipID string, settingsVersion int, reason string) (*fleet.Refusal, error)
	ReportToOwner(ownerShipID string, text string, idempotencyKey string) (*fleet.Refusal, error)
	ReportToArgo(text string, idempotencyKey string) error
	ReportSelf(state string, note string, details any) error
}

// Sessions is Claude Code cloud as the claude program reaches it.
type Sessions interface {
	SignedIn(ctx context.Context) (bool, error)
	Start(ctx context.Context, start cloudsession.Start) (cloudsession.Session, error)
	Send(ctx context.Context, sessionID string, text string) (cloudsession.Session, error)
}

// Repositories are the cloud trierarch's clones of the trusted repositories on github.com.
type Repositories interface {
	// Trusted are the names of the trusted repositories on github.com.
	Trusted() []string
	// Checkout puts the repository's clone at the ref, its default branch for none, and answers the clone's folder.
	Checkout(ctx context.Context, repository string, ref string) (string, error)
}

// Store keeps the state.
type Store interface {
	Load() (State, error)
	Save(state State) error
}

// Self is the cloud trierarch's own ship and its fleet.
type Self struct {
	ShipID   string
	Name     string
	FleetURL string
}

// Pass is the cloud trierarch's pass: one reading of the requests assigned to it, and each ship it holds taken one step on.
type Pass struct {
	Fleet        Fleet
	Sessions     Sessions
	Repositories Repositories
	Store        Store
	Self         Self
	// Configuration is the configuration the process started with, and ConfigurationFile its text: failed starts counted under
	// another one count no more.
	Configuration     Configuration
	ConfigurationFile string
	// Version is the trierarch's own version, and ClaudeVersion the claude program's, empty when it could not be read.
	Version       string
	ClaudeVersion string
	Now           func() time.Time
	Log           func(line string)
	// RegisterWindow is how long a started session has to register; RegisterWindow of this package when zero.
	RegisterWindow time.Duration

	lastReport   string
	signInReadAt time.Time
	isSignInRead bool
	isSignedIn   bool
}

// Run runs one pass. A pass that cannot read its state or its requests crews and wakes nothing; a ship whose step fails is
// answered with the other failures once every ship had its step, so one ship holds no other back.
func (p *Pass) Run(ctx context.Context) error {
	state, err := p.Store.Load()
	if err != nil {
		return fmt.Errorf("load the state: %w", err)
	}
	requests, err := p.Fleet.AssignedRequests()
	if err != nil {
		return fmt.Errorf("read the assigned crew requests: %w", err)
	}
	state.FailedStarts = failedstarts.WithConfiguration(state.FailedStarts, p.ConfigurationFile)
	requested := map[string]reconciler.Request{}
	for _, request := range requests {
		requested[request.ShipID] = request
	}
	isSignedIn := p.signedIn(ctx)
	var failures []error
	fail := func(shipID string, err error) {
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", shipID, err))
		}
	}
	if state, err = p.forgetRefused(state, requested); err != nil {
		return err
	}
	// A ship held when the pass began has its one step: a request given back in it is not taken up again by the same pass.
	held := slices.Sorted(maps.Keys(state.Entries))
	for _, shipID := range held {
		request, isListed := requested[shipID]
		if !isListed {
			continue
		}
		state, err = p.step(ctx, state, state.Entries[shipID], request)
		fail(shipID, err)
	}
	for _, request := range requests {
		if slices.Contains(held, request.ShipID) {
			continue
		}
		state, err = p.take(ctx, state, request, isSignedIn)
		fail(request.ShipID, err)
	}
	fail(p.Self.ShipID, p.report(state, isSignedIn))
	return errors.Join(failures...)
}

// signedIn is whether the claude program is signed in to claude.ai, read at most once in SignInInterval. A sign-in that cannot be
// read counts as none.
func (p *Pass) signedIn(ctx context.Context) bool {
	now := p.Now()
	if p.isSignInRead && now.Sub(p.signInReadAt) < SignInInterval {
		return p.isSignedIn
	}
	isSignedIn, err := p.Sessions.SignedIn(ctx)
	if err != nil {
		p.Log(fmt.Sprintf("The claude program's sign-in could not be read, so it counts as not signed in: %v", err))
		isSignedIn = false
	}
	p.isSignInRead, p.signInReadAt, p.isSignedIn = true, now, isSignedIn
	return isSignedIn
}

func (p *Pass) registerWindow() time.Duration {
	if p.RegisterWindow > 0 {
		return p.RegisterWindow
	}
	return RegisterWindow
}

func (p *Pass) stamp() string {
	return p.Now().UTC().Format(isoMillis)
}

// since is how long ago the stamp was; longer than any window for a stamp that is none.
func (p *Pass) since(stamp string) time.Duration {
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return time.Duration(1<<63 - 1)
	}
	return p.Now().Sub(at)
}

func nameOf(entry Entry) string {
	if entry.ShipName != "" {
		return entry.ShipName
	}
	return entry.ShipID
}

func (p *Pass) put(state State, entry Entry) (State, error) {
	state.Entries[entry.ShipID] = entry
	return state, p.Store.Save(state)
}

func (p *Pass) remove(state State, shipID string) (State, error) {
	delete(state.Entries, shipID)
	return state, p.Store.Save(state)
}

// forgetRefused forgets each request the fleet did not take back once it is gone or written again.
func (p *Pass) forgetRefused(state State, requested map[string]reconciler.Request) (State, error) {
	isChanged := false
	for shipID, settingsVersion := range state.Refused {
		if request, isListed := requested[shipID]; !isListed || request.SettingsVersion != settingsVersion {
			delete(state.Refused, shipID)
			isChanged = true
		}
	}
	if !isChanged {
		return state, nil
	}
	return state, p.Store.Save(state)
}

// whyNot is why the cloud trierarch does not crew the settings, as the reason on the request given back; empty when it does.
func (p *Pass) whyNot(settings reconciler.Settings, isSignedIn bool) string {
	workspace := settings.Workspace
	switch {
	case settings.Harness != Harness:
		return reasonAnotherHarness
	case workspace.Kind != "repositories" || len(workspace.SubRepositories) > 0 || !slices.Contains(p.Repositories.Trusted(), workspace.Main.Repository):
		return reasonWorkspace
	case !p.Configuration.Enabled:
		return reasonSwitchedOff(p.Self.Name)
	case !isSignedIn:
		return reasonNotSignedIn(p.Self.Name)
	}
	return ""
}

// take takes up a request the cloud trierarch holds no ship for: it confirms one being released, gives back one it does not crew,
// and crews the others.
func (p *Pass) take(ctx context.Context, state State, request reconciler.Request, isSignedIn bool) (State, error) {
	if request.Status != nil && *request.Status == StatusReleasing {
		return state, p.Fleet.ConfirmRelease(request.ShipID, nil)
	}
	if version, isRefused := state.Refused[request.ShipID]; isRefused && version == request.SettingsVersion {
		return state, nil
	}
	entry := Entry{
		ShipID:          request.ShipID,
		SettingsVersion: request.SettingsVersion,
		Repository:      request.Settings.Workspace.Main.Repository,
		Ref:             request.Settings.Workspace.Main.Ref,
		Status:          StatusCrewing,
		Since:           p.stamp(),
	}
	if reason := p.whyNot(request.Settings, isSignedIn); reason != "" {
		return p.giveBack(state, entry, request, reason)
	}
	if err := p.Fleet.WriteStatus(entry.ShipID, StatusCrewing, 0, ""); err != nil {
		return state, err
	}
	state, err := p.put(state, entry)
	if err != nil {
		return state, err
	}
	return p.crew(ctx, state, entry, request, "")
}

// step takes a ship the cloud trierarch holds one step on.
func (p *Pass) step(ctx context.Context, state State, entry Entry, request reconciler.Request) (State, error) {
	switch {
	case entry.Status == StatusCrewing && entry.StartAskedAt == "":
		return p.crew(ctx, state, entry, request, "")
	case entry.Status == StatusCrewing:
		return p.awaitRegister(state, entry, request)
	}
	return state, nil
}

// crew starts the ship's cloud session on its repository, with the first message on standard input. The start is kept as asked
// before the claude program is asked, so a session is never started twice for one secret: a start whose outcome is not known
// is not asked again, and the wait for the register decides it.
func (p *Pass) crew(ctx context.Context, state State, entry Entry, request reconciler.Request, secret string) (State, error) {
	folder, err := p.Repositories.Checkout(ctx, entry.Repository, entry.Ref)
	if err != nil {
		return p.startFailed(state, entry, request, err.Error(), reasonCrewFailed(reconciler.CrewFailureBudget, err))
	}
	if secret == "" {
		if secret, err = p.Fleet.StartingSecret(entry.ShipID); err != nil {
			return state, fmt.Errorf("ask its starting secret: %w", err)
		}
	}
	entry.StartAskedAt = p.stamp()
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	line := crewLine(p.Self.FleetURL, entry.ShipID, secret, request.Settings.Squadron)
	session, err := p.Sessions.Start(ctx, cloudsession.Start{Folder: folder, Environment: p.Configuration.Environment, Message: firstMessage(line, request.Settings.FirstPrompt), Secret: secret})
	var refusal *cloudsession.Refusal
	if errors.As(err, &refusal) {
		// A refused start made no session, so the next pass asks again.
		entry.StartAskedAt = ""
		return p.startFailed(state, entry, request, "Claude Code cloud refused the start: "+refusal.Reason, reasonStartRefused(reconciler.CrewFailureBudget, refusal.Reason))
	}
	if err != nil {
		p.Log(fmt.Sprintf("%s (%s): the start of its cloud session gave no answer: %v; no second one is asked, and the request is given back unless the session registers within %s", nameOf(entry), entry.ShipID, err, p.registerWindow()))
		return state, nil
	}
	entry.SessionID, entry.SessionLink = session.ID, session.Link
	p.Log(fmt.Sprintf("%s (%s): cloud session started on %s; waiting for it to register", nameOf(entry), entry.ShipID, entry.Repository))
	return p.put(state, entry)
}

// startFailed counts a start that made no session: the next pass tries again, and the third in a row gives the request back
// with the reason (aeolus-fleet#827). It is a failed start of the cloud trierarch's too (aeolus-fleet#853).
func (p *Pass) startFailed(state State, entry Entry, request reconciler.Request, failure string, given string) (State, error) {
	entry.StartRefusals++
	state, isNewlyStopped := p.countFailedStart(state, entry.ShipID, failure)
	var err error
	if entry.StartRefusals < reconciler.CrewFailureBudget {
		p.Log(fmt.Sprintf("%s (%s): %s; the next pass tries again", nameOf(entry), entry.ShipID, failure))
		state, err = p.put(state, entry)
	} else {
		state, err = p.giveBack(state, entry, request, given)
	}
	if err == nil && isNewlyStopped {
		p.tellStopped(state.FailedStarts)
	}
	return state, err
}

// countFailedStart counts a failed start of a ship, and answers whether it stopped the cloud trierarch offering itself.
func (p *Pass) countFailedStart(state State, shipID string, reason string) (State, bool) {
	counted, isNewlyStopped := failedstarts.Count(state.FailedStarts, failedstarts.Outcome{ShipID: shipID, Reason: reason}, p.Now(), p.ConfigurationFile)
	state.FailedStarts = counted
	return state, isNewlyStopped
}

// tellStopped tells argo, once per stop, that the cloud trierarch stopped offering itself; a failure to tell is logged, and the
// pass goes on.
func (p *Pass) tellStopped(starts *failedstarts.Starts) {
	if starts == nil || starts.Stopped == nil {
		return
	}
	p.Log(fmt.Sprintf("It stops offering itself: the starts of %d ships failed in a row, first: %s; it offers itself again %d minutes after its last failed start", len(starts.ShipIDs), starts.Reason, int(failedstarts.ProbeAfter.Minutes())))
	if err := p.Fleet.ReportToArgo(notices.StoppedOffering(len(starts.ShipIDs), starts.Reason), "trierarch:stopped-offering:"+starts.Stopped.Since); err != nil {
		p.Log(fmt.Sprintf("Could not tell argo it stopped offering itself: %v", err))
	}
}

// awaitRegister waits for the session to register the ship: registered, the ship runs; not registered when the window ends, the
// request is given back, its owner is told once, and the start counts as failed.
func (p *Pass) awaitRegister(state State, entry Entry, request reconciler.Request) (State, error) {
	ship, err := p.Fleet.CloudShip(entry.ShipID)
	if err != nil {
		return state, fmt.Errorf("read the ship: %w", err)
	}
	entry.ShipName = ship.Name
	if ship.Status == "crewed" && ship.CrewedByID == p.Self.ShipID && ship.SessionID != "" {
		return p.registered(state, entry, ship)
	}
	if p.since(entry.StartAskedAt) < p.registerWindow() {
		return state, nil
	}
	key := fmt.Sprintf("cloud:%s:%d:not-registered", entry.ShipID, entry.SettingsVersion)
	if err := p.tellOwner(request, entry, key, notRegisteredMessage(p.Self.Name, nameOf(entry), entry.SessionLink, p.Self.FleetURL)); err != nil {
		return state, err
	}
	state, isNewlyStopped := p.countFailedStart(state, entry.ShipID, reasonNotRegistered)
	state, err = p.giveBack(state, entry, request, reasonNotRegistered)
	if err == nil && isNewlyStopped {
		p.tellStopped(state.FailedStarts)
	}
	return state, err
}

// registered keeps the session the ship's own report states, and writes the status running.
func (p *Pass) registered(state State, entry Entry, ship fleet.CloudShip) (State, error) {
	if entry.SessionID != ship.SessionID || entry.SessionLink == "" {
		entry.SessionID, entry.SessionLink = ship.SessionID, cloudsession.LinkOf(ship.SessionID)
	}
	now := p.stamp()
	entry.Status, entry.Since, entry.StartedAt = StatusRunning, now, now
	entry.StartAskedAt, entry.StartRefusals = "", 0
	if err := p.Fleet.WriteStatus(entry.ShipID, StatusRunning, len(entry.NewCrews), entry.StartedAt); err != nil {
		return state, err
	}
	// A start that registered clears the failed starts: the cloud trierarch offers itself for good.
	state.FailedStarts = nil
	p.Log(fmt.Sprintf("%s (%s): running, crewed by cloud session %s", nameOf(entry), entry.ShipID, entry.SessionLink))
	return p.put(state, entry)
}

// giveBack gives the request back with why, and forgets the ship. A fleet that does not take it back is not asked again for
// this settings version, and the ship's owner is told once.
func (p *Pass) giveBack(state State, entry Entry, request reconciler.Request, reason string) (State, error) {
	given := cut(reason, reasonMaxLength)
	refusal, err := p.Fleet.GiveBack(entry.ShipID, request.SettingsVersion, given)
	if err != nil {
		return state, fmt.Errorf("give its request back: %w", err)
	}
	if refusal != nil {
		ship := notices.Ship{ID: entry.ShipID, Name: entry.ShipName}
		key := fmt.Sprintf("cloud:%s:%d:refused", entry.ShipID, request.SettingsVersion)
		if err := p.tellOwner(request, entry, key, notices.SettingsRefused(ship, request.SettingsVersion, reason)); err != nil {
			return state, err
		}
		if state.Refused == nil {
			state.Refused = map[string]int{}
		}
		state.Refused[entry.ShipID] = request.SettingsVersion
		p.Log(fmt.Sprintf("%s (%s): not crewed, %s; the fleet did not take its request back: %s: %s", nameOf(entry), entry.ShipID, given, refusal.Code, refusal.Message))
	} else {
		p.Log(fmt.Sprintf("%s (%s): given back, %s", nameOf(entry), entry.ShipID, given))
	}
	return p.remove(state, entry.ShipID)
}

// tellOwner tells the ship's owner as its request names it, argo when argo owns it or it has no owner. When the fleet lets the
// cloud trierarch not reach a person's ship, argo is told instead, with why.
func (p *Pass) tellOwner(request reconciler.Request, entry Entry, key string, text string) error {
	if request.OwnerShipID == nil || request.OwnerName == nil || *request.OwnerName == argoName {
		return p.Fleet.ReportToArgo(text, key)
	}
	refusal, err := p.Fleet.ReportToOwner(*request.OwnerShipID, text, key)
	if err != nil || refusal == nil {
		return err
	}
	p.Log(fmt.Sprintf("Could not reach %s (%s), the owner of %s (%s): %s: %s; argo is told instead", *request.OwnerName, *request.OwnerShipID, nameOf(entry), entry.ShipID, refusal.Code, refusal.Message))
	return p.Fleet.ReportToArgo(notices.OwnerUnreachable(text, *request.OwnerName, refusal.Code, refusal.Message), key+":owner-unreachable")
}
