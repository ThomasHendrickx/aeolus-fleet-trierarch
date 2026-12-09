package fleet

import (
	"slices"
	"testing"
)

func TestTheMinimumCoreVersionTakesACrewRequestsMcpServers(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 38, 0}) < 0 {
		t.Fatalf("the Go trierarch needs core %s, and core takes mcpServers from 0.38.0", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionSupportsSendingWithoutAModel(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 41, 0}) < 0 {
		t.Fatalf("sending without a model needs core 0.41.0, got %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionSupportsMeetingCalls(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 46, 0}) < 0 {
		t.Fatalf("meeting calls need core 0.46.0, got %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionSupportsStageOversight(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 48, 0}) < 0 {
		t.Fatalf("stage oversight needs core 0.48.0, got %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionCarriesTheOversightGrace(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 50, 0}) < 0 {
		t.Fatalf("the rules message carries the oversight grace from core 0.50.0, got minimum %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionAnswersTheOwnerRootAndKindAndTakesApprovals(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 50, 0}) < 0 {
		t.Fatalf("whoami ownerRoot and ownerKind and the approval field need core 0.50.0, got %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionTakesApprovalProblems(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 52, 0}) < 0 {
		t.Fatalf("the crew status approvals take problems from core 0.52.0, got minimum %s", MinimumCoreVersion)
	}
}

func TestTheMinimumCoreVersionPutsAndFetchesMedia(t *testing.T) {
	if slices.Compare(versionOf(MinimumCoreVersion), []int{0, 54, 0}) < 0 {
		t.Fatalf("the plugin's putMedia and media calls need core 0.54.0, got minimum %s", MinimumCoreVersion)
	}
}
