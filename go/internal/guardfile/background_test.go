package guardfile

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guard"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/guardrules"
)

type noLinks struct{}

func (noLinks) Readlink(context.Context, string) (string, bool, error) { return "", false, nil }

type noRefusals struct{}

func (noRefusals) Append(context.Context, guard.Refusal) error { return nil }

func backgroundPayload(rules string) string {
	return strings.Replace(payload, `"rules":{"git":{"deny":["push"]}}`, `"rules":`+rules, 1)
}

func answerTo(t *testing.T, guards, command string) guard.Answer {
	t.Helper()
	now := func() time.Time { return time.Date(2026, 11, 24, 21, 0, 0, 0, time.UTC) }
	checker := guard.Checker{
		Sets: Sets{Store: Store{Guards: guards}, ShipID: shipID}, Links: noLinks{}, Refusals: noRefusals{},
		Now: now, LastFleetAnswer: now,
		Home:     "/home/crew",
		Boundary: guard.Boundary{ShipFolder: "/home/crew/ships/shp_1", Repositories: []string{"/home/crew/ships/shp_1/repositories/main"}},
	}
	call := `{"session_id":"s1","cwd":"/home/crew/ships/shp_1/repositories/main","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + command + `"}}`
	return checker.Check(context.Background(), io.NopCloser(strings.NewReader(call)))
}

func TestADeliveredBackgroundDenyIsKeptAndRefusesABackgroundStart(t *testing.T) {
	guards := filepath.Join(t.TempDir(), "guard")
	if outcome, err := aKeeper(guards).Accept(context.Background(), pluginID, backgroundPayload(`{"background":{"deny":true}}`)); err != nil || outcome != guardrules.Applied {
		t.Fatalf("Accept(background.deny) = %v, %v, want applied", outcome, err)
	}

	if got := answerTo(t, guards, "sleep 100 &"); got.ExitCode == 0 || !strings.Contains(got.Stderr+got.Stdout, "background.deny") {
		t.Fatalf("check(sleep 100 &) = %+v, want a background.deny refusal", got)
	}
	if got := answerTo(t, guards, "npm test"); got.ExitCode != 0 {
		t.Fatalf("check(npm test) = %+v, want the call to run", got)
	}
}
