package runpass

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/secrets"
)

var refusedReportPath = regexp.MustCompile(`(?m)^  → at (releaseReport(?:\.[a-zA-Z]+|\[[0-9]+\])*)$`)

// confirmRelease keeps a refused report beside the trierarch's state for
// debugging and completes the release with the field Core refused.
func (p Pass) confirmRelease(entry reconciler.Entry) error {
	report := entry.ReleaseReport
	err := p.Fleet.ConfirmRelease(entry.ShipID, report)
	field := refusedReleaseField(err)
	if report == nil || field == "" {
		return err
	}
	text, err := json.Marshal(report)
	if err != nil {
		return err
	}
	path := filepath.Join(p.Paths.Home, "refused-release-reports", entry.ShipID+".json")
	if err := secrets.WritePrivate(path, text); err != nil {
		return fmt.Errorf("keep refused release report: %w", err)
	}
	return p.Fleet.ConfirmRelease(entry.ShipID, &reconciler.ReleaseReport{
		State: "notListed", Reason: "report refused: " + field,
	})
}

func refusedReleaseField(err error) string {
	var refusal *fleet.Refusal
	if !errors.As(err, &refusal) {
		return ""
	}
	switch refusal.Code {
	case "PAYLOAD_TOO_LARGE":
		return "releaseReport"
	case "BAD_REQUEST":
		if match := refusedReportPath.FindStringSubmatch(refusal.Message); match != nil {
			return strings.ReplaceAll(strings.ReplaceAll(match[1], "[", "."), "]", "")
		}
	}
	return ""
}
