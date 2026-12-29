package runner

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/vaayne/dex/internal/db/sqlc"
)

var (
	// ErrNotFound means no Runner matched the requested ID or name.
	ErrNotFound = errors.New("runner not found")
	// ErrAmbiguous means more than one Runner matched the requested name.
	ErrAmbiguous = errors.New("ambiguous runner name")
)

// Resolved identifies a Runner after resolving an ID, unique name, or LocalID.
type Resolved struct {
	ID   string
	Name string
	Kind Kind
	Row  sqlc.Runner
}

// ResolveRunner resolves ref to its canonical Runner identity.
// An empty or whitespace-only ref returns a zero Resolved with nil error so callers
// keep their own empty-string semantics (local for bots/providers, follow-bot for
// sessions/automations).
// "local" (case-insensitive) resolves directly to LocalID / KindLocal.
// Otherwise ref matches an exact Runner ID first, then a unique case-insensitive
// Runner name.
func ResolveRunner(ctx context.Context, q *sqlc.Queries, ref string) (Resolved, error) {
	ref = strings.TrimSpace(ref)
	if strings.EqualFold(ref, LocalID) {
		ref = LocalID
	}
	res, lookupErr := ResolveID(ctx, q, ref)
	if !errors.Is(lookupErr, ErrNotFound) || q == nil {
		return res, lookupErr
	}
	rows, err := q.ListRunners(ctx)
	if err != nil {
		return Resolved{}, err
	}
	var matched []sqlc.Runner
	for _, r := range rows {
		if strings.EqualFold(r.Name, ref) {
			matched = append(matched, r)
		}
	}
	switch len(matched) {
	case 0:
		return Resolved{}, lookupErr
	case 1:
		r := matched[0]
		return Resolved{ID: r.ID, Name: r.Name, Kind: Kind(r.Kind), Row: r}, nil
	default:
		candidates := make([]string, len(matched))
		for i, r := range matched {
			candidates[i] = fmt.Sprintf("%s (%s)", r.Name, r.ID)
		}
		return Resolved{}, fmt.Errorf(
			"%w: %d runners are named %q (%s); use one of the IDs from runner_list",
			ErrAmbiguous, len(matched), ref, strings.Join(candidates, ", "),
		)
	}
}

// ResolveID reads a saved binding. A name can outlive or replace a deleted ID.
func ResolveID(ctx context.Context, q *sqlc.Queries, ref string) (Resolved, error) {
	if ref == "" {
		return Resolved{}, nil
	}
	if ref == LocalID {
		return Resolved{ID: LocalID, Name: LocalID, Kind: KindLocal}, nil
	}
	if q != nil {
		row, err := q.GetRunner(ctx, ref)
		if err == nil {
			return Resolved{ID: row.ID, Name: row.Name, Kind: Kind(row.Kind), Row: row}, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return Resolved{}, err
		}
	}
	return Resolved{}, fmt.Errorf("%w: %q does not exist; call runner_list", ErrNotFound, ref)
}
