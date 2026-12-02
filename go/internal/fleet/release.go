package fleet

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
)

// ReleaseReportRefusal is core refusing a confirmation for its release report, whole (docs/design/guard, section 8.3.6): Field
// names the part of the report it refused, as releaseReport.repositories.0.files.0.change, or releaseReport when core names none.
type ReleaseReportRefusal struct {
	Field   string
	Refusal Refusal
}

func (r *ReleaseReportRefusal) Error() string {
	return fmt.Sprintf("the fleet refused the release report at %s: %s", r.Field, r.Refusal.Error())
}

// Unwrap is core's own refusal.
func (r *ReleaseReportRefusal) Unwrap() error { return &r.Refusal }

// refusedReportField is the line core's input refusal names a field of the release report on.
var refusedReportField = regexp.MustCompile(`(?m)^\s*→ at (releaseReport(?:\.[A-Za-z]+|\[[0-9]+\])*)\s*$`)

// ConfirmRelease confirms a removed request is ended here, with what its worktree held: the request goes. A confirmation carrying a
// report that core refuses as malformed or too large answers a ReleaseReportRefusal.
func (c Client) ConfirmRelease(shipID string, report *reconciler.ReleaseReport) error {
	body := struct {
		ShipID        string                    `json:"shipId"`
		ReleaseReport *reconciler.ReleaseReport `json:"releaseReport,omitempty"`
	}{shipID, report}
	err := c.call(request{path: "/fleet/confirmCrewRelease", crewToken: c.CrewToken, body: body}, &map[string]any{})
	var refusal *Refusal
	if report == nil || !errors.As(err, &refusal) {
		return err
	}
	switch refusal.Code {
	case "BAD_REQUEST", "PAYLOAD_TOO_LARGE":
		// The shipId is the fleet's own, so a confirmation refused as unreadable is refused for its report; core names the field only in
		// its message, so one it does not name there is the report whole, and the release still completes.
		field := "releaseReport"
		if match := refusedReportField.FindStringSubmatch(refusal.Message); match != nil {
			field = strings.ReplaceAll(strings.ReplaceAll(match[1], "[", "."), "]", "")
		}
		return &ReleaseReportRefusal{Field: field, Refusal: *refusal}
	}
	return err
}
