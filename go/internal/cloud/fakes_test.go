package cloud

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

const (
	cloudShipID   = "shp_cloud"
	cloudShipName = "cloud-trierarch"
	fleetURL      = "https://fleet.example"
	ownerShipID   = "shp_owner"
	ownerName     = "orchestrator"
)

type givenBack struct {
	ShipID          string
	SettingsVersion int
	Reason          string
}

type told struct {
	To   string
	Text string
	Key  string
}

type confirmedRelease struct {
	ShipID string
	Report *reconciler.ReleaseReport
}

type selfReport struct {
	State   string
	Note    string
	Details any
}

// fakeFleet is the fleet as the cloud trierarch calls it, in memory: the requests assigned to it, the ships they name, and what
// it wrote, gave back and told.
type fakeFleet struct {
	requests        []reconciler.Request
	ships           map[string]*fleet.CloudShip
	secrets         int
	statuses        map[string][]string
	attempts        map[string][]int
	givenBack       []givenBack
	released        []string
	recrewed        []string
	confirmed       []confirmedRelease
	toldOwner       []told
	toldArgo        []told
	reports         []selfReport
	failRequests    error
	isRecrewRefused bool
	giveBackRefusal *fleet.Refusal
	ownerRefusal    *fleet.Refusal
}

func (f *fakeFleet) AssignedRequests() ([]reconciler.Request, error) {
	if f.failRequests != nil {
		return nil, f.failRequests
	}
	return slices.Clone(f.requests), nil
}

func (f *fakeFleet) CloudShip(shipID string) (fleet.CloudShip, error) {
	ship, ok := f.ships[shipID]
	if !ok {
		return fleet.CloudShip{}, &fleet.Refusal{Code: "NOT_FOUND", Message: "no such ship"}
	}
	return *ship, nil
}

func (f *fakeFleet) issue() string {
	f.secrets++
	return fmt.Sprintf("secret-%d", f.secrets)
}

func (f *fakeFleet) StartingSecret(shipID string) (string, error) {
	if f.ships[shipID].Status == "crewed" {
		return "", &fleet.Refusal{Code: "SHIP_CREWED", Message: "the ship is crewed"}
	}
	return f.issue(), nil
}

func (f *fakeFleet) Recrew(shipID string) (string, error) {
	if f.isRecrewRefused {
		return "", &fleet.Refusal{Code: "FORBIDDEN", Message: "fleet/recrew needs fleet:manage"}
	}
	ship := f.ships[shipID]
	if ship.Status != "crewed" {
		return "", &fleet.Refusal{Code: "SHIP_NOT_CREWED", Message: "only a crewed ship is released"}
	}
	f.recrewed = append(f.recrewed, shipID)
	// The lease ends; the ship's report stays as its last crew left it.
	ship.Status, ship.CrewedByID = "awaitingCrew", ""
	return f.issue(), nil
}

func (f *fakeFleet) Release(shipID string) error {
	f.released = append(f.released, shipID)
	f.ships[shipID].Status, f.ships[shipID].CrewedByID = "awaitingCrew", ""
	return nil
}

func (f *fakeFleet) ConfirmRelease(shipID string, report *reconciler.ReleaseReport) error {
	f.confirmed = append(f.confirmed, confirmedRelease{shipID, report})
	f.remove(shipID)
	return nil
}

func (f *fakeFleet) WriteStatus(shipID string, status string, attempt int, startedAt string) error {
	f.statuses[shipID] = append(f.statuses[shipID], status)
	f.attempts[shipID] = append(f.attempts[shipID], attempt)
	return nil
}

func (f *fakeFleet) GiveBack(shipID string, settingsVersion int, reason string) (*fleet.Refusal, error) {
	f.givenBack = append(f.givenBack, givenBack{shipID, settingsVersion, reason})
	if f.giveBackRefusal != nil {
		return f.giveBackRefusal, nil
	}
	f.remove(shipID)
	f.ships[shipID].Status, f.ships[shipID].CrewedByID = "awaitingCrew", ""
	return nil, nil
}

func (f *fakeFleet) ReportToOwner(ownerShipID string, text string, idempotencyKey string) (*fleet.Refusal, error) {
	if f.ownerRefusal != nil {
		return f.ownerRefusal, nil
	}
	// The fleet keeps one message per idempotency key.
	if !slices.ContainsFunc(f.toldOwner, func(each told) bool { return each.Key == idempotencyKey }) {
		f.toldOwner = append(f.toldOwner, told{ownerShipID, text, idempotencyKey})
	}
	return nil, nil
}

func (f *fakeFleet) ReportToArgo(text string, idempotencyKey string) error {
	if !slices.ContainsFunc(f.toldArgo, func(each told) bool { return each.Key == idempotencyKey }) {
		f.toldArgo = append(f.toldArgo, told{"argo", text, idempotencyKey})
	}
	return nil
}

func (f *fakeFleet) ReportSelf(state string, note string, details any) error {
	f.reports = append(f.reports, selfReport{state, note, details})
	return nil
}

func (f *fakeFleet) remove(shipID string) {
	f.requests = slices.DeleteFunc(f.requests, func(each reconciler.Request) bool { return each.ShipID == shipID })
}

type sentLine struct {
	SessionID string
	Text      string
}

// fakeSessions is Claude Code cloud as the claude program reaches it, in memory: the starts it was asked, the message that
// crews each new session, and the lines sent into its sessions after that.
type fakeSessions struct {
	isSignedIn  bool
	signInReads int
	starts      []cloudsession.Start
	// crewMessages are the messages sent to crew a new session, each time one was sent: the crew line, then the first prompt.
	crewMessages []sentLine
	// sent are the lines sent into sessions that got their crew message.
	sent []sentLine
	// isCrewed is whether the session took its crew message.
	isCrewed map[string]bool
	// startFailures are the failures of the next starts, in order: nil starts a session.
	startFailures []error
	// isSilent answers a start with no session id.
	isSilent bool
	// sendFailures are the failures of the next sends, in order: nil sends the line. sendFailure fails every send after them.
	sendFailures []error
	sendFailure  error
}

func (s *fakeSessions) SignedIn(context.Context) (bool, error) {
	s.signInReads++
	return s.isSignedIn, nil
}

func (s *fakeSessions) Start(_ context.Context, start cloudsession.Start) (cloudsession.Session, error) {
	if len(s.startFailures) > 0 {
		failure := s.startFailures[0]
		s.startFailures = s.startFailures[1:]
		if failure != nil {
			return cloudsession.Session{}, failure
		}
	}
	s.starts = append(s.starts, start)
	if s.isSilent {
		return cloudsession.Session{}, nil
	}
	id := s.lastSessionID()
	return cloudsession.Session{ID: id, Link: cloudsession.LinkOf(id)}, nil
}

func (s *fakeSessions) Send(_ context.Context, sessionID string, text string) (cloudsession.Session, error) {
	isCrewMessage := !s.isCrewed[sessionID] && strings.HasPrefix(text, "/aeolus-fleet:crew ")
	if isCrewMessage {
		s.crewMessages = append(s.crewMessages, sentLine{sessionID, text})
	} else {
		s.sent = append(s.sent, sentLine{sessionID, text})
	}
	failure := s.sendFailure
	if len(s.sendFailures) > 0 {
		failure, s.sendFailures = s.sendFailures[0], s.sendFailures[1:]
	}
	if failure != nil {
		return cloudsession.Session{}, failure
	}
	if isCrewMessage {
		if s.isCrewed == nil {
			s.isCrewed = map[string]bool{}
		}
		s.isCrewed[sessionID] = true
	}
	return cloudsession.Session{ID: sessionID, Link: cloudsession.LinkOf(sessionID)}, nil
}

// crewMessageOf is the message the session took as its crew message; none when it took none.
func (s *fakeSessions) crewMessageOf(sessionID string) string {
	if !s.isCrewed[sessionID] {
		return ""
	}
	for index := len(s.crewMessages) - 1; index >= 0; index-- {
		if s.crewMessages[index].SessionID == sessionID {
			return s.crewMessages[index].Text
		}
	}
	return ""
}

// lastSessionID is the id of the session the last start made.
func (s *fakeSessions) lastSessionID() string {
	return fmt.Sprintf("cse_%d", len(s.starts))
}

func (s *fakeSessions) sentInto(sessionID string) []string {
	lines := []string{}
	for _, each := range s.sent {
		if each.SessionID == sessionID {
			lines = append(lines, each.Text)
		}
	}
	return lines
}

type checkout struct {
	Repository string
	Ref        string
}

// fakeRepositories are the cloud trierarch's clones of the trusted repositories on github.com, in memory.
type fakeRepositories struct {
	trusted   []string
	checkouts []checkout
	failure   error
}

func (r *fakeRepositories) Trusted() []string { return slices.Clone(r.trusted) }

func (r *fakeRepositories) Checkout(_ context.Context, repository string, ref string) (string, error) {
	if r.failure != nil {
		return "", r.failure
	}
	r.checkouts = append(r.checkouts, checkout{repository, ref})
	return "/clones/" + repository, nil
}

// world is a cloud trierarch with the fleet, Claude Code cloud and its clones in memory, at a clock the test moves.
type world struct {
	// models are the models detection confirmed, and confirms how often a pass asked to confirm them.
	models       Models
	confirms     int
	t            *testing.T
	fleet        *fakeFleet
	sessions     *fakeSessions
	repositories *fakeRepositories
	store        StateFile
	now          time.Time
	logged       []string
	pass         *Pass
	// configuration is what the next process of the cloud trierarch starts with.
	configuration Configuration
}

func aWorld(t *testing.T) *world {
	t.Helper()
	w := &world{
		t: t,
		fleet: &fakeFleet{
			ships:    map[string]*fleet.CloudShip{},
			statuses: map[string][]string{},
			attempts: map[string][]int{},
		},
		sessions:      &fakeSessions{isSignedIn: true},
		repositories:  &fakeRepositories{trusted: []string{"website", "worker"}},
		store:         StateFile{Path: filepath.Join(t.TempDir(), "cloud", "state.json")},
		now:           time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC),
		configuration: InitialConfiguration(),
	}
	w.startProcess()
	return w
}

// startProcess starts the cloud trierarch's process anew, on the state it saved.
func (w *world) startProcess() {
	w.pass = &Pass{
		Fleet:             w.fleet,
		Sessions:          w.sessions,
		Repositories:      w.repositories,
		Store:             w.store,
		Self:              Self{ShipID: cloudShipID, Name: cloudShipName, FleetURL: fleetURL},
		Configuration:     w.configuration,
		ConfigurationFile: fmt.Sprintf("%+v", w.configuration),
		Version:           "0.52.0",
		ClaudeVersion:     "2.1.358",
		Models:            func() Models { return w.models },
		ConfirmModels:     func() { w.confirms++ },
		Now:               func() time.Time { return w.now },
		Log:               func(line string) { w.logged = append(w.logged, line) },
	}
}

// run runs one pass that must succeed.
func (w *world) run() {
	w.t.Helper()
	if err := w.pass.Run(context.Background()); err != nil {
		w.t.Fatalf("the pass failed: %v", err)
	}
}

// runs runs a pass every 5 seconds for as long as given.
func (w *world) runs(during time.Duration) {
	w.t.Helper()
	for passed := time.Duration(0); passed < during; passed += 5 * time.Second {
		w.now = w.now.Add(5 * time.Second)
		w.run()
	}
}

func (w *world) after(wait time.Duration) {
	w.now = w.now.Add(wait)
}

// aRequest is a crew request for Claude Code cloud on the trusted repository website, owned by the orchestrator.
func aRequest(shipID string, change ...func(*reconciler.Request)) reconciler.Request {
	owner, name := ownerShipID, ownerName
	request := reconciler.Request{
		ShipID: shipID,
		Settings: reconciler.Settings{
			Harness:     Harness,
			Workspace:   reconciler.Workspace{Kind: "repositories", Main: reconciler.RepositoryAt{Repository: "website"}},
			FirstPrompt: "Build the page",
		},
		SettingsVersion: 1,
		OwnerShipID:     &owner,
		OwnerName:       &name,
	}
	for _, each := range change {
		each(&request)
	}
	return request
}

// assign assigns the request to the cloud trierarch; its ship awaits crew, named as its id without the prefix.
func (w *world) assign(request reconciler.Request) {
	w.fleet.requests = append(w.fleet.requests, request)
	if _, ok := w.fleet.ships[request.ShipID]; !ok {
		w.fleet.ships[request.ShipID] = &fleet.CloudShip{Name: "ship-" + strings.TrimPrefix(request.ShipID, "shp_"), Status: "awaitingCrew"}
	}
}

// registers is the plugin's hook in the session: it registers the ship with the secret the cloud trierarch asked, and states
// the session in the ship's report.
func (w *world) registers(shipID string, sessionID string) {
	ship := w.fleet.ships[shipID]
	ship.Status, ship.CrewedByID, ship.SessionID, ship.LastSeenAt = "crewed", cloudShipID, sessionID, w.now
}

// crewed assigns a request and runs it to running in the session the start made.
func (w *world) crewed(shipID string, change ...func(*reconciler.Request)) string {
	w.t.Helper()
	w.assign(aRequest(shipID, change...))
	w.run()
	sessionID := w.sessions.lastSessionID()
	w.registers(shipID, sessionID)
	w.run()
	if status := w.entry(shipID).Status; status != StatusRunning {
		w.t.Fatalf("%s is %s after its session registered, want running", shipID, status)
	}
	return sessionID
}

// waits is how many deliveries wait for the ship, none held by its crew.
func (w *world) waits(shipID string, waiting int) {
	w.fleet.ships[shipID].OpenDeliveries, w.fleet.ships[shipID].InFlightDeliveries = waiting, 0
}

// crewHolds is the ship's crew holding deliveries it took and did not confirm, with none pending.
func (w *world) crewHolds(shipID string, held int) {
	w.fleet.ships[shipID].OpenDeliveries, w.fleet.ships[shipID].InFlightDeliveries = held, held
}

// seen is the ship's session calling the fleet now.
func (w *world) seen(shipID string) {
	w.fleet.ships[shipID].LastSeenAt = w.now
}

// writtenAgain is the request written again by its requester: a new settings version.
func (w *world) writtenAgain(shipID string, change func(*reconciler.Request)) {
	for index := range w.fleet.requests {
		if w.fleet.requests[index].ShipID == shipID {
			w.fleet.requests[index].SettingsVersion++
			change(&w.fleet.requests[index])
		}
	}
}

// removed is the request removed by its requester: it stays listed as releasing until the release is confirmed.
func (w *world) removed(shipID string) {
	releasing := StatusReleasing
	w.writtenAgain(shipID, func(r *reconciler.Request) { r.SettingsVersion--; r.Status = &releasing })
}

func (w *world) state() State {
	w.t.Helper()
	state, err := w.store.Load()
	if err != nil {
		w.t.Fatalf("load the state: %v", err)
	}
	return state
}

func (w *world) entry(shipID string) Entry {
	w.t.Helper()
	entry, ok := w.state().Entries[shipID]
	if !ok {
		w.t.Fatalf("the state holds no entry for %s", shipID)
	}
	return entry
}

func (w *world) holds(shipID string) bool {
	_, ok := w.state().Entries[shipID]
	return ok
}

func (w *world) lastReport() selfReport {
	w.t.Helper()
	if len(w.fleet.reports) == 0 {
		w.t.Fatal("the cloud trierarch reported nothing")
	}
	return w.fleet.reports[len(w.fleet.reports)-1]
}

func equal(t *testing.T, what string, got any, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

var errUnknownOutcome = errors.New("claude --cloud did not answer in 2m0s")
