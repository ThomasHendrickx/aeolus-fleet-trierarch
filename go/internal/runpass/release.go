package runpass

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/fleet"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/secrets"
)

// confirmRelease confirms the release with the report listed before the worktree went. A report core refuses is kept on the
// machine, in refused-release-reports, and the release confirmed again with the report not listed, naming the field core refused
// (docs/design/guard, section 8.3.6).
func (p Pass) confirmRelease(entry reconciler.Entry) error {
	report := entry.ReleaseReport
	err := p.Fleet.ConfirmRelease(entry.ShipID, report)
	var refused *fleet.ReleaseReportRefusal
	if report == nil || !errors.As(err, &refused) {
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
		State: "notListed", Reason: "report refused: " + refused.Field,
	})
}
