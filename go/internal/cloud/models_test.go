package cloud

import (
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

const confirmedAt = "2026-12-28T11:00:00.000Z"

// twoModels are models detection confirmed for this login.
func twoModels() Models {
	at := confirmedAt
	return Models{Names: []string{"claude-opus-5-6", "claude-sonnet-5-6"}, ConfirmedAt: &at}
}

// onModel is a request that names the model.
func onModel(model string) func(*reconciler.Request) {
	return func(request *reconciler.Request) { request.Settings.Options = map[string]string{"model": model} }
}

func TestItReportsTheConfirmedModelsWithoutADefaultAsAMachineReportsClaudeCodes(t *testing.T) {
	w := aWorld(t)
	w.models = twoModels()

	w.run()

	harness := w.lastReport().Details.(map[string]any)["harnesses"].([]map[string]any)[0]
	equal(t, "its options", harness["options"], map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"model": map[string]any{"enum": []string{"claude-opus-5-6", "claude-sonnet-5-6"}}},
		"additionalProperties": false,
	})
	at := confirmedAt
	equal(t, "when its models were confirmed", harness["modelsConfirmedAt"], &at)
}

func TestTheSessionStartsOnTheModelTheRequestNames(t *testing.T) {
	w := aWorld(t)
	w.models = twoModels()
	w.assign(aRequest("shp_1", onModel("claude-sonnet-5-6")))

	w.run()

	equal(t, "the model of the start", w.sessions.starts[0].Model, "claude-sonnet-5-6")
}

func TestARequestWithoutAModelStartsOnTheLoginsDefault(t *testing.T) {
	w := aWorld(t)
	w.models = twoModels()
	w.assign(aRequest("shp_1"))

	w.run()

	equal(t, "the model of the start", w.sessions.starts[0].Model, "")
}

func TestAModelNamedBeforeAnyIsConfirmedReachesTheSession(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1", onModel("claude-sonnet-5-6")))

	w.run()

	equal(t, "the model of the start", w.sessions.starts[0].Model, "claude-sonnet-5-6")
}

func TestARequestForAModelItDoesNotOfferIsGivenBackWithTheOnesItOffers(t *testing.T) {
	w := aWorld(t)
	w.models = twoModels()
	w.assign(aRequest("shp_1", onModel("claude-haiku-5-5")))

	w.run()

	equal(t, "the sessions started", len(w.sessions.starts), 0)
	equal(t, "the reason", w.fleet.givenBack[0].Reason, "options.model: model must be one of claude-opus-5-6, claude-sonnet-5-6")
}

func TestARequestWhoseModelIsNoModelIDIsGivenBackAlsoBeforeAnyIsConfirmed(t *testing.T) {
	w := aWorld(t)
	w.assign(aRequest("shp_1", onModel("--dangerously-skip-permissions")))

	w.run()

	equal(t, "the sessions started", len(w.sessions.starts), 0)
	equal(t, "the reason", w.fleet.givenBack[0].Reason, "options.model: --dangerously-skip-permissions is no model id")
}

func TestModelsAreConfirmedOnlyWhileItIsEnabledAndSignedIn(t *testing.T) {
	w := aWorld(t)
	w.sessions.isSignedIn = false
	w.run()
	equal(t, "asked to confirm while not signed in", w.confirms, 0)

	w.sessions.isSignedIn = true
	w.runs(time.Minute)
	if w.confirms == 0 {
		t.Error("no pass asked to confirm the models once signed in")
	}

	w = aWorld(t)
	w.configuration.Enabled = false
	w.startProcess()
	w.run()
	equal(t, "asked to confirm while switched off", w.confirms, 0)
}
