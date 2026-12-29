package cloud

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/cloudsession"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

func TestARequestForClaudeCodeCloudIsCrewedInACloudSessionAndRunsOnceItRegistered(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the statuses written before the session registered", w.fleet.statuses["shp_1"], []string{"crewing"})
	equal(t, "the starts asked", len(w.sessions.starts), 1)
	equal(t, "the folder the session starts in", w.sessions.starts[0].Folder, "/clones/website")
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrewing)

	w.registers("shp_1", "cse_1")
	w.run()

	equal(t, "the statuses written", w.fleet.statuses["shp_1"], []string{"crewing", "running"})
	entry := w.entry("shp_1")
	equal(t, "the entry's status", entry.Status, StatusRunning)
	equal(t, "the session it keeps", entry.SessionID, "cse_1")
	equal(t, "the session's link", entry.SessionLink, "https://claude.ai/code/session_1")
	equal(t, "the ship's name", entry.ShipName, "ship-1")

	w.runs(time.Minute)
	equal(t, "the starts asked in all, so the first prompt ran once", len(w.sessions.starts), 1)
	equal(t, "requests given back", len(w.fleet.givenBack), 0)
}

func TestANewSessionStartsOnAFirstMessageThatNamesTheShipAndHoldsNoSecret(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the first message", w.sessions.starts[0].Message, "aeolus: this session is started to crew ship-1. Its crew line comes in the next message. End your turn and wait for it.")
}

func TestTheSecondMessageIsTheCrewLineThenAnEmptyLineThenTheFirstPrompt(t *testing.T) {
	cases := []struct {
		name    string
		change  func(*reconciler.Request)
		message string
	}{
		{"a first prompt", func(*reconciler.Request) {}, "/aeolus-fleet:crew https://fleet.example shp_1 secret-1 --wake-by trierarch\n\nBuild the page"},
		{"a first prompt of several lines, as the request wrote it", func(r *reconciler.Request) { r.Settings.FirstPrompt = "Build the page.\n\n- keep it small\n" }, "/aeolus-fleet:crew https://fleet.example shp_1 secret-1 --wake-by trierarch\n\nBuild the page.\n\n- keep it small\n"},
		{"no first prompt", func(r *reconciler.Request) { r.Settings.FirstPrompt = "" }, "/aeolus-fleet:crew https://fleet.example shp_1 secret-1 --wake-by trierarch"},
		{"a squadron", func(r *reconciler.Request) { r.Settings.Squadron = "sqd_7" }, "/aeolus-fleet:crew https://fleet.example shp_1 secret-1 sqd_7 --wake-by trierarch\n\nBuild the page"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			w := aWorld(t)
			w.assign(aRequest("shp_1", each.change))

			w.run()

			equal(t, "the message sent into the session the start named", w.sessions.crewMessageOf("cse_1"), each.message)
			equal(t, "the messages sent to crew it", len(w.sessions.crewMessages), 1)
		})
	}
}

func TestTheSessionStartsOnTheRequestsRefOrElseTheDefaultBranch(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1", func(r *reconciler.Request) { r.Settings.Workspace.Main.Ref = "feature/login" }))
	w.assign(aRequest("shp_2", func(r *reconciler.Request) { r.Settings.Workspace.Main.Repository = "worker" }))

	w.run()

	equal(t, "the clones checked out", w.repositories.checkouts, []checkout{{"website", "feature/login"}, {"worker", ""}})
}

func TestTheSessionStartsInTheCloudEnvironmentTheConfigurationNames(t *testing.T) {
	w := aWorld(t)
	w.configuration.Environment = "fleet ships"
	w.startProcess()
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the cloud environment of the start", w.sessions.starts[0].Environment, "fleet ships")
}

func TestTheSessionStartsInTheConfiguredPermissionMode(t *testing.T) {
	w := aWorld(t)
	w.configuration.PermissionMode = "auto"
	w.startProcess()
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the permission mode of the start", w.sessions.starts[0].PermissionMode, "auto")
}

func TestTheReportShowsTheConfiguredPermissionMode(t *testing.T) {
	w := aWorld(t)
	w.configuration.PermissionMode = "acceptEdits"
	w.startProcess()

	w.run()

	harnesses := w.lastReport().Details.(map[string]any)["harnesses"].([]map[string]any)
	equal(t, "the reported harness flags", harnesses[0]["flags"], []string{"--permission-mode", "acceptEdits"})
}

func TestTheSecretIsInNoLogLineAndNotInTheState(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))

	w.run()
	w.registers("shp_1", "cse_1")
	w.run()

	equal(t, "the message that holds the secret, given on standard input", strings.Contains(w.sessions.crewMessageOf("cse_1"), " secret-1 "), true)
	for _, start := range w.sessions.starts {
		if strings.Contains(start.Message, "secret-1") {
			t.Errorf("a start's first message, a word of a command line, holds the secret: %s", start.Message)
		}
	}
	for _, line := range w.logged {
		if strings.Contains(line, "secret-1") {
			t.Errorf("a log line holds the secret: %s", line)
		}
	}
	saved, err := os.ReadFile(w.store.Path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), "secret-1") {
		t.Errorf("the state holds the secret: %s", saved)
	}
}

// Scenario 5, as far as it holds for a session that registers on its second message: no second session is started.
func TestAProcessThatEndedBeforeItKeptTheSessionSendsNoCrewLineAndStartsNoSecondSession(t *testing.T) {
	w := aWorld(t)
	w.sessions.isSilent = true
	w.assign(aRequest("shp_1"))
	w.run()
	equal(t, "the session it knows", w.entry("shp_1").SessionID, "")

	w.startProcess()
	w.runs(time.Minute)

	equal(t, "the starts asked", len(w.sessions.starts), 1)
	equal(t, "the messages sent to crew a session it cannot name", len(w.sessions.crewMessages), 0)
	equal(t, "the secrets asked", w.fleet.secrets, 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrewing)

	w.after(10 * time.Minute)
	w.run()
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "the cloud session did not register within 10 minutes"}})
}

func TestACrewLineTheClaudeProgramRefusesGoesInAgainOnTheNextPassWithANewSecret(t *testing.T) {
	w := aWorld(t)
	w.sessions.sendFailures = []error{&cloudsession.Refusal{Reason: "Error: the session is still starting"}}
	w.assign(aRequest("shp_1"))

	w.run()
	equal(t, "the messages sent to crew it after the first pass", w.sessions.crewMessages, []sentLine{{"cse_1", "/aeolus-fleet:crew https://fleet.example shp_1 secret-1 --wake-by trierarch\n\nBuild the page"}})
	equal(t, "the message the session took", w.sessions.crewMessageOf("cse_1"), "")

	w.run()
	equal(t, "the message the session took on the next pass", w.sessions.crewMessageOf("cse_1"), "/aeolus-fleet:crew https://fleet.example shp_1 secret-2 --wake-by trierarch\n\nBuild the page")
	equal(t, "the starts asked", len(w.sessions.starts), 1)

	w.runs(time.Minute)
	equal(t, "the messages sent to crew it in all", len(w.sessions.crewMessages), 2)

	w.registers("shp_1", "cse_1")
	w.run()
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
}

func TestACrewLineWhoseOutcomeIsNotKnownIsNotSentASecondTime(t *testing.T) {
	w := aWorld(t)
	w.sessions.sendFailures = []error{errUnknownOutcome}
	w.assign(aRequest("shp_1"))

	w.runs(time.Minute)

	equal(t, "the messages sent to crew it", len(w.sessions.crewMessages), 1)
	equal(t, "the starts asked", len(w.sessions.starts), 1)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrewing)
}

func TestTheSecretOfACrewLineIsInNoLogLineWhenItCouldNotBeSent(t *testing.T) {
	w := aWorld(t)
	w.sessions.sendFailures = []error{&cloudsession.Refusal{Reason: "could not send /aeolus-fleet:crew https://fleet.example shp_1 secret-1 --wake-by trierarch"}}
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the messages sent to crew it", len(w.sessions.crewMessages), 1)
	for _, line := range w.logged {
		if strings.Contains(line, "secret-1") {
			t.Errorf("a log line holds the secret: %s", line)
		}
	}
}

func TestASessionThatDoesNotTakeItsCrewLineWithinTenMinutesIsGivenBack(t *testing.T) {
	w := aWorld(t)
	w.sessions.sendFailure = &cloudsession.Refusal{Reason: "Error: session not found"}
	w.assign(aRequest("shp_1"))

	w.run()
	w.after(10 * time.Minute)
	w.run()

	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "the cloud session did not register within 10 minutes"}})
	if len(w.fleet.toldOwner) != 1 || !strings.Contains(w.fleet.toldOwner[0].Text, " Session: https://claude.ai/code/session_1. ") {
		t.Errorf("the owner is told %v, want one message with the session's link", w.fleet.toldOwner)
	}
}

func TestAStartWhoseOutcomeIsNotKnownIsNotAskedASecondTime(t *testing.T) {
	w := aWorld(t)
	w.sessions.startFailures = []error{errUnknownOutcome}
	w.assign(aRequest("shp_1"))

	w.runs(time.Minute)

	equal(t, "the starts that made a session", len(w.sessions.starts), 0)
	equal(t, "the starts still to fail, so none was asked again", len(w.sessions.startFailures), 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusCrewing)

	w.registers("shp_1", "cse_9")
	w.run()
	equal(t, "the entry's status once the session registered after all", w.entry("shp_1").Status, StatusRunning)
}

func TestARequestThatNamesAnotherHarnessOrNoneIsGivenBack(t *testing.T) {
	for _, harness := range []string{"", "claude-code", "codex"} {
		t.Run("harness "+harness, func(t *testing.T) {
			w := aWorld(t)
			w.assign(aRequest("shp_1", func(r *reconciler.Request) { r.Settings.Harness = harness }))

			w.run()

			equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "a cloud session is crewed only for a request that names harness claude-code-cloud"}})
			equal(t, "the starts asked", len(w.sessions.starts), 0)
			equal(t, "whether it holds the ship", w.holds("shp_1"), false)
		})
	}
}

func TestARequestThatIsNotOneTrustedRepositoryWithoutSubRepositoriesIsGivenBack(t *testing.T) {
	cases := []struct {
		name   string
		change func(*reconciler.Request)
	}{
		{"sub-repositories", func(r *reconciler.Request) {
			r.Settings.Workspace.SubRepositories = []reconciler.RepositoryAt{{Repository: "worker"}}
		}},
		{"a folder", func(r *reconciler.Request) {
			r.Settings.Workspace = reconciler.Workspace{Kind: "folder", Name: "notes"}
		}},
		{"a repository that is not on the trusted list", func(r *reconciler.Request) { r.Settings.Workspace.Main.Repository = "elsewhere" }},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			w := aWorld(t)
			w.assign(aRequest("shp_1", each.change))

			w.run()

			equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "a cloud session starts on one GitHub repository of the trusted list, without sub-repositories"}})
			equal(t, "the starts asked", len(w.sessions.starts), 0)
		})
	}
}

func TestARequestIsGivenBackWhileTheClaudeProgramIsNotSignedInToClaudeAi(t *testing.T) {
	w := aWorld(t)
	w.sessions.isSignedIn = false
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "not signed in to claude.ai on cloud-trierarch"}})
	equal(t, "the starts asked", len(w.sessions.starts), 0)
}

func TestNotSignedInItOffersNothingAndSaysWhyAndOffersItselfAgainOnceSignedIn(t *testing.T) {
	w := aWorld(t)
	w.sessions.isSignedIn = false

	w.run()

	details := w.lastReport().Details.(map[string]any)
	equal(t, "the harnesses it offers", details["harnesses"], []map[string]any{})
	equal(t, "the repositories it offers", details["workspaces"], map[string]any{"repositories": []string{}, "folders": []string{}})
	equal(t, "what it does not offer", details["notOffered"], []reconciler.NotOfferedHarness{{Harness: "claude-code-cloud", Reason: "not signed in to claude.ai"}})
	equal(t, "its note", w.lastReport().Note, "0 of 10 running, claude-code-cloud not offered: not signed in to claude.ai")

	w.sessions.isSignedIn = true
	w.runs(time.Minute)

	details = w.lastReport().Details.(map[string]any)
	equal(t, "the harnesses it offers once signed in", len(details["harnesses"].([]map[string]any)), 1)
	if _, isNamed := details["notOffered"]; isNamed {
		t.Errorf("the report still names what it does not offer: %v", details["notOffered"])
	}
}

func TestTheSignInIsReadAtMostOnceAMinute(t *testing.T) {
	w := aWorld(t)

	w.run()
	w.runs(55 * time.Second)
	equal(t, "the reads of the sign-in within a minute", w.sessions.signInReads, 1)

	w.runs(5 * time.Second)
	equal(t, "the reads of the sign-in once a minute passed", w.sessions.signInReads, 2)
}

func TestTheSignInIsReadAsOftenAsItsShortenedIntervalSays(t *testing.T) {
	w := aWorld(t)
	w.pass.SignInInterval = 10 * time.Second

	w.run()
	w.runs(5 * time.Second)
	equal(t, "the reads of the sign-in within its interval", w.sessions.signInReads, 1)

	w.runs(5 * time.Second)
	equal(t, "the reads of the sign-in once its interval passed", w.sessions.signInReads, 2)
}

func TestSwitchedOffItGivesANewRequestBackAndOffersNothing(t *testing.T) {
	w := aWorld(t)
	w.configuration.Enabled = false
	w.startProcess()
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "switched off in the configuration of cloud-trierarch"}})
	equal(t, "the starts asked", len(w.sessions.starts), 0)
	details := w.lastReport().Details.(map[string]any)
	equal(t, "the harnesses it offers", details["harnesses"], []map[string]any{})
	equal(t, "what it does not offer", details["notOffered"], []reconciler.NotOfferedHarness{{Harness: "claude-code-cloud", Reason: "switched off in its configuration"}})
}

// Scenario 10: switched off, no request is crewed, also one it kept from before whose session never started.
func TestSwitchedOffARequestWhoseStartWasRefusedBeforeIsGivenBackAndNotStarted(t *testing.T) {
	w := aWorld(t)
	w.sessions.startFailures = []error{&cloudsession.Refusal{Reason: "overloaded"}}
	w.assign(aRequest("shp_1"))
	w.run()
	equal(t, "whether it holds the ship after the refusal", w.holds("shp_1"), true)

	w.configuration.Enabled = false
	w.startProcess()
	w.run()

	equal(t, "the sessions started", len(w.sessions.starts), 0)
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "switched off in the configuration of cloud-trierarch"}})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
}

// Scenario 9: not signed in, no session is started, also for a request it kept from before whose session never started.
func TestNotSignedInARequestWhoseStartWasRefusedBeforeIsGivenBackAndNotStarted(t *testing.T) {
	w := aWorld(t)
	w.sessions.startFailures = []error{&cloudsession.Refusal{Reason: "overloaded"}}
	w.assign(aRequest("shp_1"))
	w.run()

	w.sessions.isSignedIn = false
	w.after(2 * time.Minute)
	w.run()

	equal(t, "the sessions started", len(w.sessions.starts), 0)
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "not signed in to claude.ai on cloud-trierarch"}})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
}

func TestASessionThatDoesNotRegisterWithinTenMinutesIsGivenBackAndItsOwnerToldOnce(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))
	w.run()

	w.after(10*time.Minute - time.Second)
	w.run()
	equal(t, "given back one second before the ten minutes end", len(w.fleet.givenBack), 0)

	w.after(time.Second)
	w.run()
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "the cloud session did not register within 10 minutes"}})
	equal(t, "what the owner is told", w.fleet.toldOwner, []told{{
		To:   ownerShipID,
		Text: "cloud-trierarch: ship-1 was not crewed on Claude Code cloud: its session did not register within 10 minutes. Session: https://claude.ai/code/session_1. Check that the cloud environment's setup script installs the aeolus-fleet plugin and that its network access allows fleet.example. The request is given back.",
		Key:  "cloud:shp_1:1:not-registered",
	}})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)

	w.runs(time.Minute)
	equal(t, "what the owner is told in all", len(w.fleet.toldOwner), 1)
	equal(t, "given back in all", len(w.fleet.givenBack), 1)
}

func TestTheOwnerIsToldTheSessionIsNotKnownWhenTheStartNamedNone(t *testing.T) {
	w := aWorld(t)
	w.sessions.isSilent = true
	w.assign(aRequest("shp_1"))
	w.run()

	w.after(10 * time.Minute)
	w.run()

	if len(w.fleet.toldOwner) != 1 || !strings.Contains(w.fleet.toldOwner[0].Text, " Session: not known. ") {
		t.Errorf("the owner is told %v, want one message that says the session is not known", w.fleet.toldOwner)
	}
}

func TestTroubleWithAShipWithoutAnOwnerOrOwnedByArgoGoesToArgo(t *testing.T) {
	argo := "argo"
	argoID := "shp_argo"
	cases := []struct {
		name   string
		change func(*reconciler.Request)
	}{
		{"no owner", func(r *reconciler.Request) { r.OwnerShipID, r.OwnerName = nil, nil }},
		{"owned by argo", func(r *reconciler.Request) { r.OwnerShipID, r.OwnerName = &argoID, &argo }},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			w := aWorld(t)
			w.assign(aRequest("shp_1", each.change))
			w.run()
			w.after(10 * time.Minute)
			w.run()

			equal(t, "what a ship's owner is told", len(w.fleet.toldOwner), 0)
			if len(w.fleet.toldArgo) != 1 || !strings.HasPrefix(w.fleet.toldArgo[0].Text, "cloud-trierarch: ship-1 was not crewed on Claude Code cloud") {
				t.Errorf("argo is told %v, want the one message of the ship that was not crewed", w.fleet.toldArgo)
			}
		})
	}
}

func TestAnOwnerTheFleetLetsItNotReachIsToldToArgoWithWhy(t *testing.T) {
	w := aWorld(t)
	w.fleet.ownerRefusal = &fleet.Refusal{Code: "NOT_REACHABLE", Message: "no rule lets cloud-trierarch reach orchestrator"}
	w.assign(aRequest("shp_1"))
	w.run()
	w.after(10 * time.Minute)
	w.run()

	if len(w.fleet.toldArgo) != 1 {
		t.Fatalf("argo is told %d messages, want 1", len(w.fleet.toldArgo))
	}
	text := w.fleet.toldArgo[0].Text
	if !strings.HasPrefix(text, "cloud-trierarch: ship-1 was not crewed on Claude Code cloud") || !strings.Contains(text, "Its owner orchestrator could not be reached: NOT_REACHABLE: no rule lets cloud-trierarch reach orchestrator.") {
		t.Errorf("argo is told %q, want the message and why it came to argo", text)
	}
}

func TestTheThirdStartInARowTheClaudeProgramRefusesGivesTheRequestBackWithItsReason(t *testing.T) {
	w := aWorld(t)
	refused := &cloudsession.Refusal{Reason: "You've hit your session limit"}
	w.sessions.startFailures = []error{refused, refused, refused}
	w.assign(aRequest("shp_1"))

	w.run()
	w.run()
	equal(t, "given back after two refusals", len(w.fleet.givenBack), 0)
	equal(t, "the entry's status between refusals", w.entry("shp_1").Status, StatusCrewing)

	w.run()
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "Claude Code cloud refused the start 3 times: You've hit your session limit"}})
	equal(t, "whether it holds the ship", w.holds("shp_1"), false)
}

func TestARefusalThenAStartIsNoThirdRefusalInARow(t *testing.T) {
	w := aWorld(t)
	refused := &cloudsession.Refusal{Reason: "overloaded"}
	w.sessions.startFailures = []error{refused, refused, nil}
	w.assign(aRequest("shp_1"))

	w.run()
	w.run()
	w.run()
	w.registers("shp_1", "cse_1")
	w.run()

	equal(t, "given back", len(w.fleet.givenBack), 0)
	equal(t, "the entry's status", w.entry("shp_1").Status, StatusRunning)
	equal(t, "the refusals it still counts", w.entry("shp_1").StartRefusals, 0)
}

func TestAReasonOnAGiveBackIsAtMost200Characters(t *testing.T) {
	w := aWorld(t)
	refused := &cloudsession.Refusal{Reason: strings.Repeat("x", 300)}
	w.sessions.startFailures = []error{refused, refused, refused}
	w.assign(aRequest("shp_1"))

	w.run()
	w.run()
	w.run()

	if len(w.fleet.givenBack) != 1 || len(w.fleet.givenBack[0].Reason) != 200 {
		t.Errorf("given back %v, want one reason of 200 characters", w.fleet.givenBack)
	}
}

func TestACloneThatCannotBeCheckedOutThreeTimesInARowGivesTheRequestBack(t *testing.T) {
	w := aWorld(t)
	w.repositories.failure = errors.New("git checkout of website at feature/gone failed: no such branch on origin")
	w.assign(aRequest("shp_1"))

	w.run()
	w.run()
	equal(t, "given back after two failures", len(w.fleet.givenBack), 0)

	w.run()
	equal(t, "given back", w.fleet.givenBack, []givenBack{{"shp_1", 1, "crew failed 3 times: git checkout of website at feature/gone failed: no such branch on origin"}})
}

func TestOnceTheStartsOfThreeShipsFailedInARowItOffersNothingForTenMinutesAndArgoIsToldOnce(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))
	w.assign(aRequest("shp_2"))
	w.assign(aRequest("shp_3"))
	w.run()

	w.after(10 * time.Minute)
	w.run()

	equal(t, "given back", len(w.fleet.givenBack), 3)
	details := w.lastReport().Details.(map[string]any)
	equal(t, "the harnesses it offers", details["harnesses"], []map[string]any{})
	notOffered := details["notOffered"].([]reconciler.NotOfferedHarness)
	if len(notOffered) != 1 || notOffered[0].Harness != "claude-code-cloud" || !strings.HasPrefix(notOffered[0].Reason, "the starts of 3 ships failed in a row; first: the cloud session did not register within 10 minutes; it offers itself again at ") {
		t.Errorf("what it does not offer = %v, want claude-code-cloud with the failed starts", notOffered)
	}
	if len(w.fleet.toldArgo) != 1 || !strings.Contains(w.fleet.toldArgo[0].Text, "the starts of 3 ships") {
		t.Errorf("argo is told %v, want the one message that it stopped offering itself", w.fleet.toldArgo)
	}

	w.runs(10 * time.Minute)

	details = w.lastReport().Details.(map[string]any)
	equal(t, "the harnesses it offers ten minutes after its last failed start", len(details["harnesses"].([]map[string]any)), 1)
	equal(t, "its room, for one start until a start decides", details["caps"], map[string]int{"ships": 1, "running": 1})
	equal(t, "what argo is told in all", len(w.fleet.toldArgo), 1)
}

func TestItReportsWhatPlacementReadsAndNothingItCannotKnow(t *testing.T) {
	w := aWorld(t)

	w.run()

	equal(t, "the first report", w.fleet.reports, []selfReport{{
		State: "idle",
		Note:  "0 of 10 running",
		Details: map[string]any{
			"harnesses": []map[string]any{{
				"harness": "claude-code-cloud",
				"options": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
				"flags":   []string{},
				"version": "2.1.358",
			}},
			"workspaces": map[string]any{"repositories": []string{"website", "worker"}, "folders": []string{}},
			"caps":       map[string]int{"ships": 10, "running": 10},
			"kept":       []any{},
			"orphans":    []any{},
			"version":    "0.52.0",
		},
	}})

	w.crewed("shp_1")
	equal(t, "its state with a ship running", w.lastReport().State, "working")
	equal(t, "its note with a ship running", w.lastReport().Note, "1 of 10 running")
}

func TestItReportsOnlyWhenTheReportDiffers(t *testing.T) {
	w := aWorld(t)

	w.run()
	w.runs(time.Minute)

	equal(t, "the reports sent while nothing changed", len(w.fleet.reports), 1)
}

func TestAHarnessWhoseVersionIsNotKnownNamesNone(t *testing.T) {
	w := aWorld(t)
	w.pass.ClaudeVersion = ""

	w.run()

	harnesses := w.lastReport().Details.(map[string]any)["harnesses"].([]map[string]any)
	if _, isNamed := harnesses[0]["version"]; isNamed {
		t.Errorf("the harness names a version: %v", harnesses[0])
	}
}

func TestARequestTheFleetDoesNotTakeBackIsToldOnceAndNotGivenBackAgain(t *testing.T) {
	w := aWorld(t)
	w.fleet.giveBackRefusal = &fleet.Refusal{Code: "CREW_REQUEST_FINAL", Message: "no other trierarch fits"}
	w.assign(aRequest("shp_1", func(r *reconciler.Request) { r.Settings.Harness = "codex" }))

	w.run()
	w.runs(time.Minute)

	equal(t, "the give backs asked", len(w.fleet.givenBack), 1)
	if len(w.fleet.toldOwner) != 1 || !strings.Contains(w.fleet.toldOwner[0].Text, "a cloud session is crewed only for a request that names harness claude-code-cloud") {
		t.Errorf("the owner is told %v, want the one message with why it is not crewed", w.fleet.toldOwner)
	}
}

func TestAPassThatCannotReadItsRequestsCrewsNothing(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1"))
	w.fleet.failRequests = &fleet.Refusal{Code: "LEASE_ENDED", Message: "the ship was released"}

	err := w.pass.Run(t.Context())

	var refusal *fleet.Refusal
	if !errors.As(err, &refusal) || refusal.Code != "LEASE_ENDED" {
		t.Errorf("the pass answered %v, want the fleet's refusal", err)
	}
	equal(t, "the starts asked", len(w.sessions.starts), 0)
	equal(t, "the reports sent", len(w.fleet.reports), 0)
}

func TestARequestBeingReleasedThatItNeverCrewedIsConfirmed(t *testing.T) {
	w := aWorld(t)
	releasing := "releasing"
	w.assign(aRequest("shp_1", func(r *reconciler.Request) { r.Status = &releasing }))

	w.run()

	equal(t, "the releases confirmed", w.fleet.confirmed, []confirmedRelease{{"shp_1", nil}})
	equal(t, "the starts asked", len(w.sessions.starts), 0)
}
