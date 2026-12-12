package runpass

import (
	"context"
	"fmt"
	"time"

	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/ended"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/mask"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/reconciler"
	"github.com/ThomasHendrickx/aeolus-fleet-trierarch/go/internal/shipview"
)

// keepEnd runs while the exited hold's credential files still exist.
func (p Pass) keepEnd(entry reconciler.Entry, reason string) {
	if p.Paths.Home == "" {
		return
	}
	if err := p.writeEnd(entry, reason); err != nil {
		p.Log(fmt.Sprintf("%s (%s): could not keep last end: %v; restart continues", nameOf(entry), entry.ShipID, err))
	}
}

func (p Pass) writeEnd(entry reconciler.Entry, reason string) error {
	end, err := p.endOf(entry, reason)
	if err != nil {
		return err
	}
	return ended.Write(p.Paths.Home, entry.ShipID, end)
}

// keepGivenBackEnd keeps the masked end of a session given back before its hold's files go (#728), and says where, or why not, for the give-back's log line; nothing without a home. A give-back goes on either way.
func (p Pass) keepGivenBackEnd(entry reconciler.Entry, reason string) string {
	if p.Paths.Home == "" {
		return ""
	}
	end, err := p.endOf(entry, reason)
	if err == nil {
		err = ended.WriteGivenBack(p.Paths.Home, entry.ShipID, end)
	}
	if err != nil {
		return "; its session's end could not be kept: " + err.Error()
	}
	return "; its session's end is kept in " + ended.GivenBackPath(p.Paths.Home, entry.ShipID)
}

// endOf is the session's end as it is now, masked: the reason, its facts and its last lines.
func (p Pass) endOf(entry reconciler.Entry, reason string) (ended.End, error) {
	now := p.Now()
	if entry.LaunchedAt == "" {
		entry.LaunchedAt = entry.Since
	}
	end := ended.End{EndedAt: now.Format(time.RFC3339Nano), StartedAt: entry.LaunchedAt, Harness: entry.Harness, Lines: []ended.Line{}}
	// Failure to load any known secret suppresses content, including the reason.
	masker, err := mask.Load(context.Background(), p.Paths)
	if err != nil {
		end.ExitReason = "not shown: cannot load known secrets to mask the exit reason"
		end.LinesError = err.Error()
	} else {
		end.ExitReason = masker.Line(reason)
		view, err := shipview.Ship(p.Paths, entry.ShipID, now)
		if err != nil {
			return ended.End{}, fmt.Errorf("read ship view for last end: %w", err)
		}
		end.SessionID = view.Session.SessionID
		end.Activity = view.Session.Activity
		end.Lines = view.Lines
		for _, failure := range view.Unreadable {
			if failure.Fact == "masking" || failure.Fact == "activity" {
				end.LinesError = fmt.Sprintf("%s: %s", failure.Path, failure.Error)
			}
		}
	}
	return end, nil
}

// removeEnd belongs to the same cleanup as the ship's folder.
func (p Pass) removeEnd(shipID string) error {
	if p.Paths.Home == "" {
		return nil
	}
	return ended.Remove(p.Paths.Home, shipID)
}
