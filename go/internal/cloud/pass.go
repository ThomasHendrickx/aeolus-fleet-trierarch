package cloud

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/config"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/detection"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/failedstarts"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/notices"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// The cloud trierarch's own timings (docs/timings-and-limits.md).
const (
	// RegisterWindow is how long a started cloud session has to register its ship.
	RegisterWindow = 10 * time.Minute
	// WakeWindow is how long a wake stays out: a ship not seen through it has lost its crew.
	WakeWindow = 10 * time.Minute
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
	Recrew(shipID string) (string, error)
	Release(shipID string) error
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

// Models are the models the claude program confirmed for its login: their ids in order, and when they were last confirmed; none
// until they are.
type Models struct {
	Names       []string
	ConfirmedAt *string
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
	// Models are the models confirmed now, read each pass, and ConfirmModels has them confirmed when they are due, without the
	// pass waiting for it: a probe takes up to a minute per model.
	Models        func() Models
	ConfirmModels func()
	Now           func() time.Time
	Log           func(line string)
	// SignInInterval is how often at most the claude program's sign-in is read; that of this package when zero.
	SignInInterval time.Duration
	// RegisterWindow is how long a started session has to register, and WakeWindow how long a wake stays out; those of this
	// package when zero.
	RegisterWindow time.Duration
	WakeWindow     time.Duration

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
	if isSignedIn && p.Configuration.Enabled {
		p.ConfirmModels()
	}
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
		if request, isListed := requested[shipID]; isListed {
			state, err = p.step(ctx, state, state.Entries[shipID], request, isSignedIn)
		} else {
			state, err = p.forget(ctx, state, state.Entries[shipID])
		}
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

// signedIn is whether the claude program is signed in to claude.ai, read at most once in its interval. A sign-in that cannot be
// read counts as none.
func (p *Pass) signedIn(ctx context.Context) bool {
	now := p.Now()
	interval := p.SignInInterval
	if interval == 0 {
		interval = SignInInterval
	}
	if p.isSignInRead && now.Sub(p.signInReadAt) < interval {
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

func (p *Pass) wakeWindow() time.Duration {
	if p.WakeWindow > 0 {
		return p.WakeWindow
	}
	return WakeWindow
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
	return p.whyNotModel(settings)
}

// whyNotModel is why no session starts on the model the settings name: it is none of those confirmed, or no model id at all, which
// the claude program could read as a flag. Before any is confirmed, a model id is left to the claude program.
func (p *Pass) whyNotModel(settings reconciler.Settings) string {
	model, isNamed := settings.Options[config.ModelOption]
	offered := p.Models().Names
	switch {
	case !isNamed:
		return ""
	case len(offered) > 0 && !slices.Contains(offered, model):
		return reasonModelNotOffered(offered)
	case !detection.IsName(model):
		return reasonNoModelID(model)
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

// step takes a ship the cloud trierarch holds one step on. A crashed ship stays as it is until its request is written again or
// removed.
func (p *Pass) step(ctx context.Context, state State, entry Entry, request reconciler.Request, isSignedIn bool) (State, error) {
	if request.Status != nil && *request.Status == StatusReleasing {
		return p.release(ctx, state, entry)
	}
	if request.SettingsVersion != entry.SettingsVersion && request.SettingsVersion != entry.NotApplied {
		return p.applyNewSettings(ctx, state, entry, request, isSignedIn)
	}
	switch {
	case entry.Status == StatusCrewing && entry.StartAskedAt == "":
		// No session was started for it yet, so it is crewed as a new request is: not while switched off or not signed in.
		if reason := p.whyNot(request.Settings, isSignedIn); reason != "" {
			return p.giveBack(state, entry, request, reason)
		}
		return p.crew(ctx, state, entry, request, "")
	case entry.Status == StatusRestarting && entry.StartAskedAt == "":
		return p.giveNewCrew(ctx, state, entry, request)
	case entry.Status == StatusCrewing || entry.Status == StatusRestarting:
		return p.awaitRegister(ctx, state, entry, request)
	case entry.Status == StatusRunning:
		return p.watch(ctx, state, entry, request)
	}
	return state, nil
}

// shipOf reads the ship; one the fleet holds no more is read as not found, and crewed by nobody.
func (p *Pass) shipOf(shipID string) (fleet.CloudShip, error) {
	ship, err := p.Fleet.CloudShip(shipID)
	var refusal *fleet.Refusal
	if errors.As(err, &refusal) && refusal.Code == "NOT_FOUND" {
		return fleet.CloudShip{Status: "notFound"}, nil
	}
	if err != nil {
		return ship, fmt.Errorf("read the ship: %w", err)
	}
	return ship, nil
}

// crew starts the ship's cloud session on its repository, with a first message that holds no secret, and gives it its crew
// line as its second message. The start is kept as asked before the claude program is asked, so a session is never started
// twice for one request: a start whose outcome is not known, or that named no session, is not asked again, and the wait for
// the register decides it.
func (p *Pass) crew(ctx context.Context, state State, entry Entry, request reconciler.Request, secret string) (State, error) {
	folder, err := p.Repositories.Checkout(ctx, entry.Repository, entry.Ref)
	if err != nil {
		return p.startFailed(state, entry, request, err.Error(), reasonCrewFailed(reconciler.CrewFailureBudget, err))
	}
	if entry.ShipName == "" {
		ship, err := p.shipOf(entry.ShipID)
		if err != nil {
			return state, err
		}
		entry.ShipName = ship.Name
	}
	entry.StartAskedAt = p.stamp()
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	session, err := p.Sessions.Start(ctx, cloudsession.Start{
		Folder:         folder,
		Environment:    p.Configuration.Environment,
		PermissionMode: p.Configuration.PermissionMode,
		Model:          request.Settings.Options[config.ModelOption],
		Message:        startMessage(nameOf(entry)),
	})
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
	if session.ID == "" {
		p.Log(fmt.Sprintf("%s (%s): the start of its cloud session named no session, so its crew line cannot go in; no second one is asked, and the request is given back unless the session registers within %s", nameOf(entry), entry.ShipID, p.registerWindow()))
		return state, nil
	}
	entry.SessionID, entry.SessionLink = session.ID, session.Link
	if entry.SessionLink == "" {
		entry.SessionLink = cloudsession.LinkOf(session.ID)
	}
	p.Log(fmt.Sprintf("%s (%s): cloud session %s started on %s", nameOf(entry), entry.ShipID, entry.SessionLink, entry.Repository))
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	return p.giveCrewLine(ctx, state, entry, request, secret)
}

// giveCrewLine puts the crew line, then the request's first prompt, into the new session as its second message, on standard
// input: the secret is on no command line. A line the claude program refuses goes in again on the next pass, with a new
// secret, while the wait for the register lasts; one whose outcome is not known goes in no second time.
func (p *Pass) giveCrewLine(ctx context.Context, state State, entry Entry, request reconciler.Request, secret string) (State, error) {
	var err error
	if secret == "" {
		if secret, err = p.Fleet.StartingSecret(entry.ShipID); err != nil {
			return state, fmt.Errorf("ask its starting secret: %w", err)
		}
	}
	entry.CrewLineAskedAt = p.stamp()
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	line := crewLine(p.Self.FleetURL, entry.ShipID, secret, request.Settings.Squadron)
	_, err = p.Sessions.Send(ctx, entry.SessionID, crewMessage(line, request.Settings.FirstPrompt))
	var refusal *cloudsession.Refusal
	if errors.As(err, &refusal) {
		entry.CrewLineAskedAt = ""
		p.Log(fmt.Sprintf("%s (%s): Claude Code cloud refused its crew line: %s; the next pass sends it again", nameOf(entry), entry.ShipID, strings.ReplaceAll(refusal.Reason, secret, maskedSecret)))
		return p.put(state, entry)
	}
	if err != nil {
		p.Log(fmt.Sprintf("%s (%s): its crew line gave no answer: %s; it is not sent a second time, and the request is given back unless the session registers within %s", nameOf(entry), entry.ShipID, strings.ReplaceAll(err.Error(), secret, maskedSecret), p.registerWindow()))
		return state, nil
	}
	p.Log(fmt.Sprintf("%s (%s): its crew line went into its cloud session; waiting for it to register", nameOf(entry), entry.ShipID))
	return state, nil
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

// awaitRegister waits for the session to register the ship. Registered, the ship runs. Not registered when the window ends: a
// first crew is given back, its owner told once and the start counted as failed; a new crew after a lost one did not hold, and
// the next one is given while the budget lasts.
func (p *Pass) awaitRegister(ctx context.Context, state State, entry Entry, request reconciler.Request) (State, error) {
	ship, err := p.shipOf(entry.ShipID)
	if err != nil {
		return state, err
	}
	if ship.Name != "" {
		entry.ShipName = ship.Name
	}
	if ship.Status == "crewed" && ship.CrewedByID == p.Self.ShipID && p.statesItsSession(entry, ship) {
		return p.registered(state, entry, ship)
	}
	if p.since(entry.StartAskedAt) < p.registerWindow() {
		if entry.Status == StatusCrewing && entry.SessionID != "" && entry.CrewLineAskedAt == "" {
			return p.giveCrewLine(ctx, state, entry, request, "")
		}
		return state, nil
	}
	if entry.Status == StatusRestarting {
		return p.lost(ctx, state, entry, request)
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

// statesItsSession is whether the crewed ship's report tells which session crews it now. A new session's ship states that
// session, never the one before, whose report stays until the new one replaced it. A new crew in the same session keeps the
// session the entry knows.
func (p *Pass) statesItsSession(entry Entry, ship fleet.CloudShip) bool {
	if entry.Status == StatusRestarting {
		return ship.SessionID != "" || entry.SessionID != ""
	}
	return ship.SessionID != "" && !isSameSession(ship.SessionID, entry.FormerSessionID)
}

// isSameSession is whether the two ids name one session: a session's own VM states it as `cse_`, and its page as `session_`.
func isSameSession(one string, other string) bool {
	return one != "" && cloudsession.LinkOf(one) == cloudsession.LinkOf(other)
}

// registered writes the status running, and keeps the session the ship's own report states where the cloud trierarch knows
// none.
func (p *Pass) registered(state State, entry Entry, ship fleet.CloudShip) (State, error) {
	entry = withSessionOf(entry, ship)
	now := p.stamp()
	entry.Status, entry.Since, entry.StartedAt = StatusRunning, now, now
	entry.StartAskedAt, entry.CrewLineAskedAt, entry.StartRefusals, entry.FormerSessionID = "", "", 0, ""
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

// withSessionOf is the entry with the session the ship's report states, where the entry knows none. The session the start
// named stays: it is the id the claude program takes a message for.
func withSessionOf(entry Entry, ship fleet.CloudShip) Entry {
	if entry.SessionID == "" && ship.SessionID != "" {
		entry.SessionID = ship.SessionID
	}
	if entry.SessionLink == "" {
		entry.SessionLink = cloudsession.LinkOf(entry.SessionID)
	}
	return entry
}

// watch looks after a running ship: it wakes its session once when a message waits, and finds a crew that was lost. What waits
// is what is open and not held by the crew, and what the crew holds once it held a delivery through the wake window without
// confirming it. A wake stays out until what waits drops, which restarts its window, as the plugin's
// hooks then take one message after the other; when the window ends, a ship the fleet saw since the wake line went is woken
// again, so also one that took a message and left others waiting, and one it did not see has lost its crew. A ship released
// elsewhere is crewed again, and one another crew holds is left alone.
func (p *Pass) watch(ctx context.Context, state State, entry Entry, request reconciler.Request) (State, error) {
	ship, err := p.shipOf(entry.ShipID)
	if err != nil {
		return state, err
	}
	if ship.Status == "awaitingCrew" {
		p.Log(fmt.Sprintf("%s (%s): released elsewhere while still assigned; crewing it again in a new cloud session", nameOf(entry), entry.ShipID))
		return p.crewAfresh(ctx, state, entry, request, "")
	}
	if ship.Status != "crewed" || ship.CrewedByID != p.Self.ShipID {
		return state, nil
	}
	known := entry
	entry = withSessionOf(entry, ship)
	entry.HeldSince = p.heldSince(entry, ship)
	waiting := ship.OpenDeliveries - ship.InFlightDeliveries
	if entry.HeldSince != "" && p.since(entry.HeldSince) >= p.wakeWindow() {
		waiting = ship.OpenDeliveries
	}
	switch {
	case entry.Wake == nil && waiting > 0:
		return p.wake(ctx, state, entry, waiting)
	case entry.Wake == nil:
	case waiting <= 0:
		entry.Wake = nil
	case waiting < entry.Wake.Waiting:
		entry.Wake = &Wake{At: entry.Wake.At, Waiting: waiting, DroppedAt: p.stamp()}
	case p.since(entry.Wake.windowFrom()) < p.wakeWindow():
		entry.Wake = &Wake{At: entry.Wake.At, Waiting: waiting, DroppedAt: entry.Wake.DroppedAt}
	case p.since(entry.Wake.At) > p.Now().Sub(ship.LastSeenAt):
		return p.wake(ctx, state, entry, waiting)
	default:
		p.Log(fmt.Sprintf("%s (%s): not seen by the fleet for %s after its wake, so its crew is lost", nameOf(entry), entry.ShipID, p.wakeWindow()))
		return p.lost(ctx, state, entry, request)
	}
	if entry.SessionID == known.SessionID && isSameWake(entry.Wake, known.Wake) && entry.HeldSince == known.HeldSince {
		return state, nil
	}
	return p.put(state, entry)
}

// heldSince is since when the crew holds a delivery it took and did not confirm: this pass when it held none the pass before,
// and no time when it holds none now.
func (p *Pass) heldSince(entry Entry, ship fleet.CloudShip) string {
	switch {
	case ship.InFlightDeliveries <= 0:
		return ""
	case entry.HeldSince == "":
		return p.stamp()
	default:
		return entry.HeldSince
	}
}

func isSameWake(one *Wake, other *Wake) bool {
	if one == nil || other == nil {
		return one == other
	}
	return *one == *other
}

// wake sends the wake line into the ship's session. A wake that could not be sent is out all the same: its window decides what
// is next, so a session the claude program does not reach is not asked every pass.
func (p *Pass) wake(ctx context.Context, state State, entry Entry, waiting int) (State, error) {
	if _, err := p.Sessions.Send(ctx, entry.SessionID, wakeLine(nameOf(entry))); err != nil {
		p.Log(fmt.Sprintf("%s (%s): the wake line did not go into its cloud session: %v", nameOf(entry), entry.ShipID, err))
	} else {
		p.Log(fmt.Sprintf("%s (%s): woken, %d waiting", nameOf(entry), entry.ShipID, waiting))
	}
	entry.Wake = &Wake{At: p.stamp(), Waiting: waiting}
	return p.put(state, entry)
}

// lost gives a ship whose crew was lost a new crew in the same session, while its budget of new crews lasts: past it the ship
// is crashed and its owner is told once.
func (p *Pass) lost(ctx context.Context, state State, entry Entry, request reconciler.Request) (State, error) {
	entry.NewCrews = slices.DeleteFunc(slices.Clone(entry.NewCrews), func(given string) bool { return p.since(given) >= reconciler.RestartWindow })
	if len(entry.NewCrews) >= reconciler.RestartBudget {
		key := fmt.Sprintf("cloud:%s:%d:crashed", entry.ShipID, entry.SettingsVersion)
		return p.crashed(state, entry, request, key, crashedMessage(p.Self.Name, nameOf(entry), entry.SessionLink))
	}
	now := p.stamp()
	entry.NewCrews = append(entry.NewCrews, now)
	entry.Status, entry.Since, entry.StartAskedAt, entry.Wake, entry.HeldSince = StatusRestarting, now, "", nil, ""
	state, err := p.put(state, entry)
	if err != nil {
		return state, err
	}
	return p.giveNewCrew(ctx, state, entry, request)
}

// giveNewCrew asks the fleet a new crew for the ship and sends the crew line alone into its session: the conversation is
// still there, so the first prompt is not given again. A fleet that lets a trierarch give no new crew leaves the ship crashed
// at once, and its owner is told what to do.
func (p *Pass) giveNewCrew(ctx context.Context, state State, entry Entry, request reconciler.Request) (State, error) {
	ship, err := p.shipOf(entry.ShipID)
	if err != nil {
		return state, err
	}
	var secret string
	if ship.Status == "crewed" {
		secret, err = p.Fleet.Recrew(entry.ShipID)
		if fleet.IsRecrewNotAllowed(err) {
			key := fmt.Sprintf("cloud:%s:%d:no-new-crew", entry.ShipID, entry.SettingsVersion)
			return p.crashed(state, entry, request, key, noNewCrewMessage(p.Self.Name, nameOf(entry)))
		}
	} else {
		// The crew before is gone already, as after a new crew that did not register.
		secret, err = p.Fleet.StartingSecret(entry.ShipID)
	}
	if err != nil {
		return state, fmt.Errorf("ask a new crew: %w", err)
	}
	if err := p.Fleet.WriteStatus(entry.ShipID, StatusRestarting, len(entry.NewCrews), ""); err != nil {
		return state, err
	}
	entry.StartAskedAt = p.stamp()
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	if _, err := p.Sessions.Send(ctx, entry.SessionID, crewLine(p.Self.FleetURL, entry.ShipID, secret, request.Settings.Squadron)); err != nil {
		p.Log(fmt.Sprintf("%s (%s): the crew line of its new crew did not go into its cloud session: %s", nameOf(entry), entry.ShipID, strings.ReplaceAll(err.Error(), secret, maskedSecret)))
		return state, nil
	}
	p.Log(fmt.Sprintf("%s (%s): new crew %d given in its cloud session; waiting for it to register", nameOf(entry), entry.ShipID, len(entry.NewCrews)))
	return state, nil
}

// crashed writes the status crashed and tells the ship's owner, once per key.
func (p *Pass) crashed(state State, entry Entry, request reconciler.Request, key string, text string) (State, error) {
	if err := p.Fleet.WriteStatus(entry.ShipID, StatusCrashed, len(entry.NewCrews), ""); err != nil {
		return state, err
	}
	if err := p.tellOwner(request, entry, key, text); err != nil {
		return state, err
	}
	entry.Status, entry.Since, entry.StartAskedAt, entry.Wake, entry.HeldSince = StatusCrashed, p.stamp(), "", nil, ""
	p.Log(fmt.Sprintf("%s (%s): crashed; its owner is told", nameOf(entry), entry.ShipID))
	return p.put(state, entry)
}

// applyNewSettings crews a ship whose request was written again: a new crew in a new cloud session, as a first crew, with the
// new settings and their first prompt, and a fresh budget. Settings the cloud trierarch does not crew give the request back.
// A fleet that lets a trierarch give no new crew, or does not take the request back, leaves the settings not applied: the
// ship goes on as it was, and its owner is told once.
func (p *Pass) applyNewSettings(ctx context.Context, state State, entry Entry, request reconciler.Request, isSignedIn bool) (State, error) {
	if reason := p.whyNot(request.Settings, isSignedIn); reason != "" {
		return p.giveNewSettingsBack(ctx, state, entry, request, reason)
	}
	ship, err := p.shipOf(entry.ShipID)
	if err != nil {
		return state, err
	}
	secret := ""
	if ship.Status == "crewed" {
		secret, err = p.Fleet.Recrew(entry.ShipID)
		if fleet.IsRecrewNotAllowed(err) {
			key := fmt.Sprintf("cloud:%s:%d:no-new-crew", entry.ShipID, request.SettingsVersion)
			if err := p.tellOwner(request, entry, key, noNewCrewMessage(p.Self.Name, nameOf(entry))); err != nil {
				return state, err
			}
			entry.NotApplied = request.SettingsVersion
			p.Log(fmt.Sprintf("%s (%s): settings version %d is not applied: this fleet lets a trierarch give no new crew; its owner is told", nameOf(entry), entry.ShipID, request.SettingsVersion))
			return p.put(state, entry)
		}
		if err != nil {
			return state, fmt.Errorf("ask a new crew: %w", err)
		}
	}
	p.Log(fmt.Sprintf("%s (%s): its request was written again; crewing settings version %d in a new cloud session", nameOf(entry), entry.ShipID, request.SettingsVersion))
	return p.crewAfresh(ctx, state, entry, request, secret)
}

// giveNewSettingsBack gives back a request written again with settings the cloud trierarch does not crew: its lease ends with
// the give back, and the session is told it is released.
func (p *Pass) giveNewSettingsBack(ctx context.Context, state State, entry Entry, request reconciler.Request, reason string) (State, error) {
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
		entry.NotApplied = request.SettingsVersion
		p.Log(fmt.Sprintf("%s (%s): settings version %d is not applied, %s; the fleet did not take its request back: %s: %s", nameOf(entry), entry.ShipID, request.SettingsVersion, given, refusal.Code, refusal.Message))
		return p.put(state, entry)
	}
	p.tellReleased(ctx, entry)
	p.Log(fmt.Sprintf("%s (%s): given back, %s", nameOf(entry), entry.ShipID, given))
	return p.remove(state, entry.ShipID)
}

// crewAfresh crews the ship as a first crew in a new cloud session, with the secret when the fleet gave one already. The
// session before is told it is released, before the new entry is kept, so a pass that stops meanwhile tells it again.
func (p *Pass) crewAfresh(ctx context.Context, state State, entry Entry, request reconciler.Request, secret string) (State, error) {
	p.tellReleased(ctx, entry)
	fresh := Entry{
		ShipID:          entry.ShipID,
		ShipName:        entry.ShipName,
		SettingsVersion: request.SettingsVersion,
		Repository:      request.Settings.Workspace.Main.Repository,
		Ref:             request.Settings.Workspace.Main.Ref,
		Status:          StatusCrewing,
		Since:           p.stamp(),
		FormerSessionID: entry.SessionID,
	}
	if err := p.Fleet.WriteStatus(fresh.ShipID, StatusCrewing, 0, ""); err != nil {
		return state, err
	}
	state, err := p.put(state, fresh)
	if err != nil {
		return state, err
	}
	return p.crew(ctx, state, fresh, request, secret)
}

// tellReleased sends the release line into the session the entry knows; a line that could not be sent is logged, and the pass
// goes on: the session crews the ship no more either way.
func (p *Pass) tellReleased(ctx context.Context, entry Entry) {
	if entry.SessionID == "" {
		return
	}
	if _, err := p.Sessions.Send(ctx, entry.SessionID, releaseLine(nameOf(entry))); err != nil {
		p.Log(fmt.Sprintf("%s (%s): the release line did not go into its cloud session: %v", nameOf(entry), entry.ShipID, err))
	}
}

// release ends the cloud trierarch's part of a ship whose request was removed: the lease ends, the session is told, and the
// release is confirmed with a report that lists nothing, as the session's VM is not read. The session stays on claude.ai.
func (p *Pass) release(ctx context.Context, state State, entry Entry) (State, error) {
	ship, err := p.shipOf(entry.ShipID)
	if err != nil {
		return state, err
	}
	if ship.Name != "" {
		entry.ShipName = ship.Name
	}
	if ship.Status == "crewed" {
		if err := p.Fleet.Release(entry.ShipID); err != nil {
			return state, fmt.Errorf("end its lease: %w", err)
		}
	}
	p.tellReleased(ctx, entry)
	// The session is told once: a confirmation that fails is asked again without it.
	entry.Status, entry.Since, entry.SessionID, entry.Wake, entry.HeldSince = StatusReleasing, p.stamp(), "", nil, ""
	if state, err = p.put(state, entry); err != nil {
		return state, err
	}
	if err := p.Fleet.ConfirmRelease(entry.ShipID, &reconciler.ReleaseReport{State: "notListed", Reason: releaseReportReason}); err != nil {
		return state, fmt.Errorf("confirm its release: %w", err)
	}
	p.Log(fmt.Sprintf("%s (%s): released", nameOf(entry), entry.ShipID))
	return p.remove(state, entry.ShipID)
}

// forget forgets a ship whose request is assigned to the cloud trierarch no more, and tells its session it is released.
func (p *Pass) forget(ctx context.Context, state State, entry Entry) (State, error) {
	p.tellReleased(ctx, entry)
	p.Log(fmt.Sprintf("%s (%s): its request is assigned here no more; forgotten", nameOf(entry), entry.ShipID))
	return p.remove(state, entry.ShipID)
}
