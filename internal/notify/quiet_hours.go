package notify

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	_ "time/tzdata" // Provide IANA zones on hosts without zoneinfo files.

	"github.com/vaayne/dex/internal/db/sqlc"
)

// QuietHours is a daily window in an IANA time zone. Empty times disable it.
type QuietHours struct {
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

// ReadQuietHours reads the global setting through q, including uncommitted changes.
func ReadQuietHours(ctx context.Context, q *sqlc.Queries) (QuietHours, error) {
	row, err := q.GetQuietHours(ctx)
	return QuietHours{Start: row.QuietHoursStart, End: row.QuietHoursEnd, Timezone: row.QuietHoursTimezone}, err
}

func readSessionQuietHours(ctx context.Context, q *sqlc.Queries, sessionID int64) (QuietHours, error) {
	if sessionID > 0 {
		if conv, err := q.GetSession(ctx, sessionID); err == nil && conv.UserID != "" {
			prefs, err := q.GetAccountPreferences(ctx, conv.UserID)
			if err == nil {
				if prefs.QuietHoursStart != "" || prefs.QuietHoursEnd != "" || conv.UserID != "owner" {
					return QuietHours{Start: prefs.QuietHoursStart, End: prefs.QuietHoursEnd, Timezone: prefs.QuietHoursTimezone}, nil
				}
			} else if !errors.Is(err, sql.ErrNoRows) {
				return QuietHours{}, err
			}
		}
	}
	return ReadQuietHours(ctx, q)
}

// ValidateQuietHours checks the times and the time zone of an enabled window.
func ValidateQuietHours(cfg QuietHours) error {
	_, _, _, err := quietHoursWindow(cfg)
	return err
}

func quietHoursWindow(cfg QuietHours) (start, end int, loc *time.Location, err error) {
	if cfg.Start == "" && cfg.End == "" {
		return 0, 0, nil, nil
	}
	parseClock := func(s string) (int, bool) {
		t, err := time.Parse("15:04", s)
		return t.Hour()*60 + t.Minute(), len(s) == 5 && err == nil
	}
	start, startOK := parseClock(cfg.Start)
	end, endOK := parseClock(cfg.End)
	if !startOK || !endOK {
		return 0, 0, nil, errors.New("quiet hours start and end must use HH:MM")
	}
	if start == end {
		return 0, 0, nil, errors.New("quiet hours start and end must differ")
	}
	if cfg.Timezone == "" || cfg.Timezone == "Local" {
		return 0, 0, nil, errors.New("quiet hours need an IANA time zone")
	}
	loc, err = time.LoadLocation(cfg.Timezone)
	if err != nil {
		return 0, 0, nil, fmt.Errorf("load quiet hours time zone: %w", err)
	}
	return start, end, loc, nil
}

// NextQuietHoursEnd returns the end in Unix milliseconds if now is in the window.
// The start is inclusive and the end is exclusive.
func NextQuietHoursEnd(now time.Time, cfg QuietHours) (int64, bool) {
	start, end, loc, err := quietHoursWindow(cfg)
	if err != nil || loc == nil {
		return 0, false
	}
	local := now.In(loc)
	minute := local.Hour()*60 + local.Minute()
	year, month, day := local.Date()
	switch {
	case start < end:
		if minute < start || minute >= end {
			return 0, false
		}
	case minute >= start:
		day++
	case minute >= end:
		return 0, false
	}

	// Express the local calendar end without an offset. Then resolve it in each
	// zone period from now. This uses the next occurrence of a repeated end and
	// the first valid instant after an end that the clock skips.
	wallEnd := time.Date(year, month, day, end/60, end%60, 0, 0, time.UTC)
	for cursor := local; ; {
		_, offset := cursor.Zone()
		candidate := wallEnd.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(cursor) {
			return cursor.UnixMilli(), true
		}
		_, next := cursor.ZoneBounds()
		if next.IsZero() || candidate.Before(next) {
			return candidate.UnixMilli(), true
		}
		cursor = next
	}
}
