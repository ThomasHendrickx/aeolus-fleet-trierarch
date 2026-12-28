package cloud

import (
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

const (
	wakeOfShip1    = "aeolus: a message waits for ship-1. The plugin hands it into this turn. If none came in, end your turn."
	releaseOfShip1 = "aeolus: ship-1 is released and this session no longer crews it. Stop here."
)

func TestAMessageForAnIdleCloudShipWakesItsSessionOnce(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 1)

	w.run()

	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})

	w.runs(5 * time.Minute)
	equal(t, "the lines sent in all while the wake is out", len(w.sessions.sent), 1)
}

func TestNoWakeGoesWhileNothingWaits(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")

	w.runs(time.Minute)
	equal(t, "the lines sent while the inbox is empty", len(w.sessions.sent), 0)

	w.fleet.ships["shp_1"].OpenDeliveries, w.fleet.ships["shp_1"].InFlightDeliveries = 1, 1
	w.runs(time.Minute)
	equal(t, "the lines sent while its crew holds the one open delivery", len(w.sessions.sent), 0)
}

func TestMessagesThatWaitComeInOnOneWakeWhileWhatWaitsKeepsDropping(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.waits("shp_1", 3)
	w.run()

	for _, waiting := range []int{2, 1, 0} {
		w.after(8 * time.Minute)
		w.waits("shp_1", waiting)
		w.run()
	}

	equal(t, "the lines sent for three messages", len(w.sessions.sent), 1)
	if wake := w.entry("shp_1").Wake; wake != nil {
		t.Errorf("a wake is still out once nothing waits: %+v", wake)
	}

	w.waits("shp_1", 1)
	w.run()
	equal(t, "the lines sent once a later message waits", len(w.sessions.sent), 2)
}

func TestAShipSeenSinceItsWakeIsWokenAgainAfterTenMinutes(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()
	w.after(time.Minute)
	w.seen("shp_1")

	w.after(9*time.Minute - time.Second)
	w.run()
	equal(t, "the lines sent one second before the ten minutes end", len(w.sessions.sent), 1)

	w.after(time.Second)
	w.run()
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, wakeOfShip1})
	equal(t, "the new crews asked", len(w.fleet.recrewed), 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
}

func TestAShipThatTookAMessageAndLeftOthersWaitingIsWokenAgainTenMinutesAfterWhatWaitsDropped(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 3)
	w.run()
	w.after(time.Minute)
	w.seen("shp_1")
	w.after(time.Minute)
	w.waits("shp_1", 2)
	w.run()

	w.after(10*time.Minute - time.Second)
	w.run()
	equal(t, "the lines sent one second before the ten minutes end", len(w.sessions.sent), 1)

	w.after(time.Second)
	w.run()
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, wakeOfShip1})
	equal(t, "the new crews asked", len(w.fleet.recrewed), 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
}

func TestAShipNotSeenForTenMinutesAfterItsSecondWakeGetsANewCrew(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 3)
	w.run()
	w.after(time.Minute)
	w.seen("shp_1")
	w.after(time.Minute)
	w.waits("shp_1", 2)
	w.run()
	w.after(10 * time.Minute)
	w.run()

	w.after(10*time.Minute - time.Second)
	w.run()
	equal(t, "the new crews asked one second before the ten minutes of the second wake end", len(w.fleet.recrewed), 0)

	w.after(time.Second)
	w.run()
	equal(t, "the new crews asked", w.fleet.recrewed, []string{"shp_1"})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, wakeOfShip1, "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch"})
}

func TestADeliveryItsCrewHoldsUnconfirmedForTenMinutesWakesItsSession(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()

	w.after(10*time.Minute - time.Second)
	w.run()
	equal(t, "the lines sent one second before the ten minutes end", len(w.sessions.sent), 0)

	w.after(time.Second)
	w.run()
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestADeliveryItsCrewConfirmsWithinTenMinutesWakesNoSessionAlsoWhenALaterOneIsHeld(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()
	w.after(6 * time.Minute)
	w.crewHolds("shp_1", 0)
	w.run()
	w.after(time.Minute)
	w.crewHolds("shp_1", 1)
	w.run()

	w.after(10*time.Minute - time.Second)
	w.run()
	equal(t, "the lines sent while no delivery was held for ten minutes on end", len(w.sessions.sent), 0)

	w.after(time.Second)
	w.run()
	equal(t, "the lines sent once the later one was held for ten minutes", len(w.sessions.sent), 1)
}

func TestAShipSeenSinceItsWakeForADeliveryItHoldsIsWokenAgainAfterTenMinutes(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()
	w.after(10 * time.Minute)
	w.run()
	w.after(time.Minute)
	w.seen("shp_1")

	w.after(9*time.Minute - time.Second)
	w.run()
	equal(t, "the lines sent one second before ten minutes after its wake", len(w.sessions.sent), 1)

	w.after(time.Second)
	w.run()
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, wakeOfShip1})
	equal(t, "the new crews asked", len(w.fleet.recrewed), 0)
}

func TestAShipNotSeenForTenMinutesAfterItsWakeForADeliveryItHoldsGetsANewCrew(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()
	w.after(10 * time.Minute)
	w.run()

	w.after(10 * time.Minute)
	w.run()

	equal(t, "the new crews asked", w.fleet.recrewed, []string{"shp_1"})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch"})
}

func TestAWakeForADeliveryItsCrewHeldEndsOnceTheCrewConfirmedIt(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()
	w.after(10 * time.Minute)
	w.run()
	w.after(time.Minute)
	w.crewHolds("shp_1", 0)
	w.run()

	if wake := w.entry("shp_1").Wake; wake != nil {
		t.Errorf("a wake is still out once its crew confirmed the delivery: %+v", wake)
	}
	w.runs(15 * time.Minute)
	equal(t, "the lines sent in all", len(w.sessions.sent), 1)
}

func TestADeliveryHeldWhileTheProcessWasAwayWakesItsSessionTenMinutesAfterItWasFirstSeenHeld(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.crewHolds("shp_1", 1)
	w.run()

	w.after(10 * time.Minute)
	w.startProcess()
	w.run()

	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestAShipNotSeenForTenMinutesAfterAWakeGetsANewCrewInTheSameSession(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()

	w.after(10 * time.Minute)
	w.run()

	equal(t, "the new crews asked", w.fleet.recrewed, []string{"shp_1"})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1, "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch"})
	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running", "restarting"})
	equal(t, "the attempts the statuses count as", w.fleet.attempts["shp_1"], []int{0, 0, 1})
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRestarting)

	w.registers("shp_1", session)
	w.run()

	equal(t, "the statuses written once the session registered again", w.fleet.statuses["shp_1"], []string{"crewing", "running", "restarting", "running"})
	equal(t, "the session it keeps", w.entry("shp_1").SessionID, session)
	equal(t, "the sessions started in all", len(w.sessions.starts), 1)

	w.run()
	equal(t, "the lines sent into its session once the message that still waits wakes it", w.sessions.sentInto(session), []string{wakeOfShip1, "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch", wakeOfShip1})
}

func TestTheSecretOfANewCrewIsInNoLogLineWhenItsLineCouldNotBeSent(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()
	w.sessions.sendFailure = &cloudsession.Refusal{Reason: "could not send /aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch"}

	w.after(10 * time.Minute)
	w.run()

	for _, line := range w.logged {
		if strings.Contains(line, "secret-2") {
			t.Errorf("a log line holds the secret: %s", line)
		}
	}
}

func TestTheFifthNewCrewWithinSixtyMinutesThatDoesNotHoldLeavesTheShipCrashedAndItsOwnerToldOnce(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()

	for range 5 {
		w.after(10 * time.Minute)
		w.run()
	}
	equal(t, "the crew lines sent into its session", len(w.sessions.sentInto(session))-1, 5)
	equal(t, "the entry's status after five new crews", w.entry("shp_1").Status, StatusRestarting)

	w.after(10 * time.Minute)
	w.run()

	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrashed)
	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running", "restarting", "restarting", "restarting", "restarting", "restarting", "crashed"})
	equal(t, "what the owner is told", w.fleet.toldOwner, []told{{
		To:   ownerShipID,
		Text: "cloud-trierarch: ship-1 on Claude Code cloud is crashed: 5 new crews within 60 minutes did not hold. Session: https://claude.ai/code/session_1. What it pushed is kept. Restart crews it again in a new session.",
		Key:  "cloud:shp_1:1:crashed",
	}})
	equal(t, "its note", w.lastReport().Note, "0 of 10 running, 1 crashed")

	sent := len(w.sessions.sent)
	w.runs(15 * time.Minute)
	equal(t, "the lines sent into a crashed ship's session", len(w.sessions.sent)-sent, 0)
	equal(t, "what the owner is told in all", len(w.fleet.toldOwner), 1)
}

func TestNewCrewsMoreThanSixtyMinutesApartLeaveTheShipRunning(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")

	for range 6 {
		w.waits("shp_1", 1)
		w.run()
		w.after(10 * time.Minute)
		w.run()
		w.registers("shp_1", session)
		w.waits("shp_1", 0)
		w.run()
		w.after(61 * time.Minute)
	}

	equal(t, "the new crews asked", len(w.fleet.recrewed), 6)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
}

func TestAFleetThatRefusesANewCrewLeavesALostCrewCrashedAtOnceAndItsOwnerTold(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.isRecrewRefused = true
	w.waits("shp_1", 1)
	w.run()

	w.after(10 * time.Minute)
	w.run()

	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running", "crashed"})
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrashed)
	equal(t, "what the owner is told", w.fleet.toldOwner, []told{{
		To:   ownerShipID,
		Text: "cloud-trierarch: ship-1 on Claude Code cloud needs a new crew (its crew was lost, or its settings changed) and this fleet does not let a trierarch give one. Remove its crew request and make it again.",
		Key:  "cloud:shp_1:1:no-new-crew",
	}})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestARequestWrittenAgainIsCrewedInANewSessionAndTheSessionBeforeToldItIsReleased(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.writtenAgain("shp_1", func(r *reconciler.Request) {
		r.Settings.Workspace.Main.Ref = "release/2"
		r.Settings.FirstPrompt = "Ship release 2"
	})

	w.run()

	equal(t, "the new crews asked", w.fleet.recrewed, []string{"shp_1"})
	if len(w.sessions.starts) != 2 {
		t.Fatalf("%d sessions were started, want 2", len(w.sessions.starts))
	}
	equal(t, "the clone checked out for the new session", w.repositories.checkouts[1], checkout{"website", "release/2"})
	equal(t, "the new session's crew message", w.sessions.crewMessageOf("cse_2"), "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch\n\nShip release 2")
	equal(t, "the lines sent into the session before", w.sessions.sentInto(session), []string{releaseOfShip1})
	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running", "crewing"})

	w.registers("shp_1", "cse_2")
	w.run()

	entry := w.entry("shp_1")
	equal(t, "the settings version it crews", entry.SettingsVersion, 2)
	equal(t, "the entry's status", entry.Status, StatusRunning)
	equal(t, "the session it keeps", entry.SessionID, "cse_2")
	equal(t, "the ref it keeps", entry.Ref, "release/2")
}

func TestTheSessionBeforeIsNotTakenForTheNewOneWhileTheShipsReportStillStatesIt(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.writtenAgain("shp_1", func(*reconciler.Request) {})
	w.run()

	// The new session registered, and its report has yet to replace the one of the session before.
	w.registers("shp_1", session)
	w.run()
	equal(t, "the entry's status while the report states the session before", w.entry("shp_1").Status, StatusCrewing)

	w.registers("shp_1", "cse_2")
	w.run()
	equal(t, "the session it keeps", w.entry("shp_1").SessionID, "cse_2")
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
}

func TestTheSessionBeforeIsNotTakenForTheNewOneInWhateverFormTheReportStatesIt(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.writtenAgain("shp_1", func(*reconciler.Request) {})
	w.run()

	// The new session registered; the report still states the session before, as its VM names it.
	w.registers("shp_1", "session_1")
	w.run()

	equal(t, "the entry's status while the report states the session before", w.entry("shp_1").Status, StatusCrewing)
}

func TestARequestWrittenAgainHasAFreshBudgetOfNewCrews(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()
	w.after(10 * time.Minute)
	w.run()
	w.registers("shp_1", session)
	w.waits("shp_1", 0)
	w.run()
	equal(t, "the new crews it counts before", len(w.entry("shp_1").NewCrews), 1)

	w.writtenAgain("shp_1", func(*reconciler.Request) {})
	w.run()

	equal(t, "the new crews it counts after", len(w.entry("shp_1").NewCrews), 0)
}

func TestAFleetThatRefusesANewCrewDoesNotApplyNewSettingsAndTheOwnerIsToldOnce(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.isRecrewRefused = true
	w.writtenAgain("shp_1", func(r *reconciler.Request) { r.Settings.FirstPrompt = "Another task" })

	w.run()
	w.runs(time.Minute)

	equal(t, "the sessions started", len(w.sessions.starts), 1)
	equal(t, "the settings version it crews", w.entry("shp_1").SettingsVersion, 1)
	equal(t, "what the owner is told", w.fleet.toldOwner, []told{{
		To:   ownerShipID,
		Text: "cloud-trierarch: ship-1 on Claude Code cloud needs a new crew (its crew was lost, or its settings changed) and this fleet does not let a trierarch give one. Remove its crew request and make it again.",
		Key:  "cloud:shp_1:2:no-new-crew",
	}})

	w.waits("shp_1", 1)
	w.run()
	equal(t, "the lines sent into its session, which goes on", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestNewSettingsItDoesNotCrewGiveTheRequestBackAndTheSessionIsToldItIsReleased(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.writtenAgain("shp_1", func(r *reconciler.Request) { r.Settings.Harness = "codex" })

	w.run()

	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 2, "a cloud session is crewed only for a request that names harness claude-code-cloud"}})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{releaseOfShip1})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
}

func TestNewSettingsTheFleetDoesNotTakeBackAreNotAppliedAndTheShipGoesOn(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.giveBackRefusal = &fleet.Refusal{Code: "CREW_REQUEST_FINAL", Message: "no other trierarch fits"}
	w.writtenAgain("shp_1", func(r *reconciler.Request) { r.Settings.Harness = "codex" })

	w.run()
	w.runs(time.Minute)

	equal(t, "the give backs asked", len(w.fleet.givenBack), 1)
	equal(t, "what the owner is told", len(w.fleet.toldOwner), 1)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)

	w.waits("shp_1", 1)
	w.run()
	equal(t, "the lines sent into its session, which goes on", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestAShipReleasedElsewhereIsCrewedAgainInANewSession(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.ships["shp_1"].Status, w.fleet.ships["shp_1"].CrewedByID = "awaitingCrew", ""

	w.run()

	if len(w.sessions.starts) != 2 {
		t.Fatalf("%d sessions were started, want 2", len(w.sessions.starts))
	}
	equal(t, "the new session's crew message", w.sessions.crewMessageOf("cse_2"), "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch\n\nBuild the page")
	equal(t, "the lines sent into the session before", w.sessions.sentInto(session), []string{releaseOfShip1})
	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running", "crewing"})
	equal(t, "the new crews asked of a ship that awaits crew", len(w.fleet.recrewed), 0)
}

func TestARemovedRequestEndsTheLeaseTellsTheSessionAndIsConfirmedAsNotListed(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.removed("shp_1")

	w.run()

	equal(t, "the leases ended", w.fleet.released, []string{"shp_1"})
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{releaseOfShip1})
	equal(t, "the releases confirmed", w.fleet.confirmed, []confirmedRelease{{"shp_1", &reconciler.ReleaseReport{State: "notListed", Reason: "the session ran on Claude Code cloud: its VM is not read"}}})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
	equal(t, "the requests still assigned", len(w.fleet.requests), 0)
}

func TestARemovedRequestWhoseSessionNeverRegisteredEndsNoLease(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))
	w.run()
	w.removed("shp_1")

	w.run()

	equal(t, "the leases ended", len(w.fleet.released), 0)
	equal(t, "the lines sent into the session it started", w.sessions.sentInto("cse_1"), []string{releaseOfShip1})
	equal(t, "the releases confirmed", len(w.fleet.confirmed), 1)
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
}

func TestAShipWhoseRequestIsGoneIsForgottenAndItsSessionTold(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.requests = nil

	w.run()

	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{releaseOfShip1})
	equal(t, "the leases ended", len(w.fleet.released), 0)
	equal(t, "the releases confirmed", len(w.fleet.confirmed), 0)
}

func TestSwitchedOffAShipItCrewedBeforeIsStillWokenAndReleased(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.configuration.Enabled = false
	w.startProcess()
	w.waits("shp_1", 1)

	w.run()
	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})

	w.removed("shp_1")
	w.run()
	equal(t, "the releases confirmed", len(w.fleet.confirmed), 1)
}

func TestAfterTheProcessWasAwayAMessageThatWaitsIsHandedOver(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")

	w.after(time.Hour)
	w.waits("shp_1", 1)
	w.startProcess()
	w.run()

	equal(t, "the lines sent into its session", w.sessions.sentInto(session), []string{wakeOfShip1})
}

func TestAShipThatTookItsMessageWhileTheProcessWasAwayIsNotTakenForLost(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.waits("shp_1", 1)
	w.run()

	w.after(time.Hour)
	w.waits("shp_1", 0)
	w.startProcess()
	w.run()

	equal(t, "the new crews asked", len(w.fleet.recrewed), 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
	if wake := w.entry("shp_1").Wake; wake != nil {
		t.Errorf("a wake is still out once nothing waits: %+v", wake)
	}
}

func TestAShipCrewedByAnotherCrewIsLeftAlone(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.fleet.ships["shp_1"].CrewedByID = "shp_person"
	w.waits("shp_1", 1)

	w.run()
	w.after(10 * time.Minute)
	w.run()

	equal(t, "the lines sent", len(w.sessions.sent), 0)
	equal(t, "the new crews asked", len(w.fleet.recrewed), 0)
}

func TestTheSessionTheStartNamedIsTheOneItWakesInWhateverFormTheShipsReportStatesIt(t *testing.T) {
	w := aWorld(t)
	session := w.crewed("shp_1")
	w.fleet.ships["shp_1"].SessionID = "session_1"
	w.waits("shp_1", 1)

	w.run()

	equal(t, "the lines sent into the session the start named", w.sessions.sentInto(session), []string{wakeOfShip1})
	equal(t, "the lines sent into the session as the report states it", w.sessions.sentInto("session_1"), []string{})
	equal(t, "the session it keeps", w.entry("shp_1").SessionID, session)
}

func TestAWakeThatCouldNotBeSentIsOutAllTheSame(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.sessions.sendFailure = &cloudsession.Refusal{Reason: "session not found"}
	w.waits("shp_1", 1)

	w.run()
	w.runs(time.Minute)

	equal(t, "the wake lines tried within the ten minutes", len(w.sessions.sent), 1)
}

func TestACrashedShipIsCrewedAgainInANewSessionOnceItsRequestIsWrittenAgain(t *testing.T) {
	w := aWorld(t)
	w.crewed("shp_1")
	w.fleet.isRecrewRefused = true
	w.waits("shp_1", 1)
	w.run()
	w.after(10 * time.Minute)
	w.run()
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrashed)

	w.fleet.isRecrewRefused = false
	w.writtenAgain("shp_1", func(*reconciler.Request) {})
	w.run()

	equal(t, "the sessions started", len(w.sessions.starts), 2)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrewing)
}
