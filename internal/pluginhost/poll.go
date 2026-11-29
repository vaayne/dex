package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"time"

	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/vmbudget"
)

const (
	// maxPollPages bounds one run. The cursor of the last page lets the next run continue.
	maxPollPages = 10
	maxCursor    = 64 << 10
	// PollCheck is the time between two checks for due polls. Each Source keeps its own interval.
	PollCheck = 15 * time.Second
)

type pollRequest struct {
	Config  api.PluginConfig  `json:"config"`
	Secrets map[string]string `json:"secrets"`
	Cursor  jsontext.Value    `json:"cursor"`
}

type pollEffect struct {
	Events []triggerEvent `json:"events"`
	// Cursor replaces the saved cursor. Omit it to keep the saved cursor. Null clears it.
	Cursor jsontext.Value `json:"cursor"`
	Again  bool           `json:"again"`
}

// PollDue runs each due poll once. It polls one Source at a time, so a Source never has two
// polls at once. A Source that changes during a poll keeps nothing from that poll.
func (s *Service) PollDue(ctx context.Context) {
	if !s.available() {
		return
	}
	ids, err := s.q.ListPollSources(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("list plugin polls", "error", err)
		}
		return
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		if err := s.poll(ctx, id); err != nil && ctx.Err() == nil {
			slog.Warn("plugin poll", "source", id, "error", err)
		}
	}
}

func (s *Service) poll(ctx context.Context, id string) error {
	state, err := s.q.GetSourceState(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	manifest, err := parseManifest([]byte(state.Manifest))
	if err != nil || manifest.Trigger.Poll == nil {
		return err
	}
	// With a full budget the poll stays due for the next check.
	if !vmbudget.Available() {
		return nil
	}
	now := s.now()
	interval := time.Duration(manifest.Trigger.Poll.IntervalSeconds) * time.Second
	claimed, err := s.q.ClaimPluginPoll(ctx, sqlc.ClaimPluginPollParams{
		Now: sql.NullInt64{Int64: now.UnixMilli(), Valid: true}, ID: id, Generation: state.PluginSource.Generation,
		DueBefore: sql.NullInt64{Int64: now.Add(-interval).UnixMilli(), Valid: true},
	})
	if err != nil || claimed == 0 {
		return err
	}
	cursor := state.PluginSource.PollCursor
	for range maxPollPages {
		var again bool
		cursor, again, err = s.pollPage(ctx, state, manifest, cursor)
		if err != nil || !again {
			return err
		}
	}
	return nil
}

// pollPage runs the handler once and commits its Events and next cursor in one transaction.
func (s *Service) pollPage(ctx context.Context, state sqlc.GetSourceStateRow, manifest api.PluginManifest, cursor sql.NullString) (sql.NullString, bool, error) {
	fail := func(message string, cause error) (sql.NullString, bool, error) {
		if ctx.Err() != nil {
			return cursor, false, ctx.Err()
		}
		if err := s.finishDelivery(ctx, s.q, state, message); err != nil && !errors.Is(err, errStale) {
			slog.Error("record plugin error", "source", state.PluginSource.ID, "error", err)
		}
		return cursor, false, cmp.Or(cause, errors.New(message))
	}
	in, err := s.prepare(ctx, state, manifest)
	if errors.Is(err, errStale) {
		return cursor, false, nil
	}
	if err != nil {
		return fail("Cannot prepare Source input", err)
	}
	data, err := json.Marshal(pollRequest{Config: in.config, Secrets: in.secrets, Cursor: jsontext.Value(cmp.Or(cursor.String, "null"))})
	if err != nil {
		return fail("Cannot encode Source input", err)
	}
	origins := []string{}
	if manifest.Fetch != nil {
		origins = manifest.Fetch.Origins
	}
	result, err := s.execute(callContext(ctx, manifest.Name, in.secrets, origins), in.script, callPoll, data, pollTimeout)
	if isBudgetError(err) {
		return cursor, false, nil
	}
	if err != nil {
		return fail(err.Error(), nil)
	}
	var effect pollEffect
	if len(result) > maxResult || json.Unmarshal(result, &effect, json.RejectUnknownMembers(true)) != nil ||
		effect.Events == nil || len(effect.Events) > maxEvents || len(effect.Cursor) > maxCursor {
		return fail("Invalid poll result", nil)
	}
	next := cursor
	if len(effect.Cursor) != 0 {
		if err := effect.Cursor.Compact(); err != nil {
			return fail("Invalid poll cursor", nil)
		}
		next = sql.NullString{String: string(effect.Cursor), Valid: string(effect.Cursor) != "null"}
	}
	entries, err := normalizeAll(effect.Events, state.PluginSource, manifest)
	if err != nil {
		return fail(err.Error(), nil)
	}
	_, err = s.events.AcceptBatch(ctx, entries, func(ctx context.Context, q *sqlc.Queries) error {
		n, err := q.FinishPluginPoll(ctx, sqlc.FinishPluginPollParams{
			PollCursor: next, LastRun: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, ID: state.PluginSource.ID,
			SourceGeneration: state.PluginSource.Generation, PluginGeneration: state.PluginGeneration,
		})
		if err == nil && n == 0 {
			return errStale
		}
		return err
	})
	if errors.Is(err, errStale) {
		return cursor, false, nil
	}
	if err != nil {
		return fail("Cannot commit poll result", err)
	}
	return next, effect.Again, nil
}
