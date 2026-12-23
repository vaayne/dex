package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/vmbudget"
)

const (
	maxPollPages = 10
	maxCursor    = 64 << 10
	// PollCheck is the interval for finding due polls. Each Source has its own poll interval.
	PollCheck = 15 * time.Second
)

type pollRequest struct {
	Config      api.PluginConfig  `json:"config"`
	Credentials map[string]string `json:"credentials"`
	Cursor      jsontext.Value    `json:"cursor"`
}

type pollEffect struct {
	authorizedGitHubRead bool
	Events               []triggerEvent `json:"events"`
	Cursor               jsontext.Value `json:"cursor"`
	Again                bool           `json:"again"`
}

// PollDue runs due polls serially. A full leaf pool leaves a poll due.
func (s *Service) PollDue(ctx context.Context) {
	if !s.available() || !s.pollMu.TryLock() {
		return
	}
	defer s.pollMu.Unlock()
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
	if err != nil || manifest.Sources == nil || manifest.Sources.Poll == nil {
		return err
	}
	now := s.now()
	interval := time.Duration(manifest.Sources.Poll.IntervalSeconds) * time.Second
	dueBefore := now.Add(-interval).UnixMilli()
	if state.Source.PolledAt.Valid && state.Source.PolledAt.Int64 > dueBefore || !vmbudget.PluginAvailable() {
		return nil
	}

	claim := &sqlc.ClaimPluginPollParams{
		Now: sql.NullInt64{Int64: now.UnixMilli(), Valid: true}, ID: id, SourceGeneration: state.Source.Generation,
		PluginGeneration: state.PluginGeneration, DueBefore: dueBefore,
	}
	pollCtx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	cursor := state.Source.PollCursor
	for range maxPollPages {
		var again bool
		cursor, again, err = s.pollPage(pollCtx, ctx, state, manifest, cursor, claim)
		if err != nil || !again {
			return err
		}
		claim = nil
	}
	return nil
}

func (s *Service) runPoll(ctx context.Context, state sqlc.GetSourceStateRow, manifest api.PluginManifest, cursor sql.NullString, preview bool) (pollEffect, error) {
	in, err := s.prepare(ctx, state, manifest)
	if err != nil {
		if errors.Is(err, errStale) {
			return pollEffect{}, err
		}
		return pollEffect{}, errors.New("cannot prepare Source input")
	}
	data, err := json.Marshal(pollRequest{
		Config: in.config, Credentials: credentialHandles(in.secrets), Cursor: jsontext.Value(cmp.Or(cursor.String, "null")),
	})
	if err != nil {
		return pollEffect{}, errors.New("cannot encode Source input")
	}
	targets := []fetchTarget{}
	fetchCredentials := manifest.Sources.Config.Secrets
	builtinGitHub := s.isBuiltin(state, "github")
	var authorizedGitHubRead atomic.Bool
	if builtinGitHub {
		fetchCredentials = []string{"token"}
	}
	if fetch := sourceFetch(manifest.Sources.Fetch); fetch != nil {
		for _, approved := range fetch.Origins {
			target := fetchTarget{
				origin: approved.Origin, credentials: fetchCredentials, allowPrivateNetwork: privateNetwork(fetch.AllowPrivateNetwork),
			}
			for _, method := range approved.Methods {
				if !preview || method == http.MethodGet || method == http.MethodHead {
					target.methods = append(target.methods, string(method))
				}
			}
			if builtinGitHub && approved.Origin == githubReviewOrigin {
				repository, _ := in.config["repository"].(string)
				target.onAuthorizedRead = func(u *url.URL) {
					if repository != "" && strings.HasPrefix(u.Path, "/repos/"+repository+"/pulls/") && strings.HasSuffix(u.Path, "/reviews") {
						authorizedGitHubRead.Store(true)
					}
				}
			}
			targets = append(targets, target)
		}
	}
	if s.isBuiltin(state, "rss") {
		feedURL, err := configuredFeedURL(in.config)
		if err != nil {
			return pollEffect{}, err
		}
		targets = append(targets, fetchTarget{
			url: feedURL.String(), origin: origin(feedURL), methods: []string{http.MethodGet, http.MethodHead},
		})
	}
	info := newCallInfo(manifest.Name, in.secrets, targets)
	info.preview = preview
	vmCtx := context.WithValue(ctx, callContextKey{}, info)
	if !preview {
		vmCtx = artifactContext(vmCtx, s.sourceArtifactCall(state, manifest))
	}
	result, err := s.execute(vmCtx, in.script, callPoll, data, pollTimeout)
	if err != nil {
		return pollEffect{}, err
	}
	var effect pollEffect
	if json.Unmarshal(result, &effect, json.RejectUnknownMembers(true)) != nil ||
		effect.Events == nil || len(effect.Events) > maxEvents || len(effect.Cursor) > maxCursor {
		return pollEffect{}, errors.New("invalid poll result")
	}
	effect.authorizedGitHubRead = authorizedGitHubRead.Load()
	return effect, nil
}

// pollPage commits the poll attempt, Events, and next cursor in one transaction.
func (s *Service) pollPage(vmCtx, ctx context.Context, state sqlc.GetSourceStateRow, manifest api.PluginManifest, cursor sql.NullString, claim *sqlc.ClaimPluginPollParams) (sql.NullString, bool, error) {
	claimPoll := func(q *sqlc.Queries) error {
		if claim == nil {
			return nil
		}
		n, err := q.ClaimPluginPoll(ctx, *claim)
		if err == nil && n == 0 {
			return errStale
		}
		return err
	}
	fail := func(message string) (sql.NullString, bool, error) {
		if ctx.Err() != nil {
			return cursor, false, ctx.Err()
		}
		err := s.commitWithCredentials(ctx, nil, func(q *sqlc.Queries) error {
			if err := claimPoll(q); err != nil {
				return err
			}
			return s.finishDelivery(ctx, q, state, message)
		})
		if errors.Is(err, errStale) {
			return cursor, false, nil
		}
		if err != nil {
			return cursor, false, err
		}
		return cursor, false, errors.New(message)
	}
	effect, err := s.runPoll(vmCtx, state, manifest, cursor, false)
	if isBudgetError(err) || errors.Is(err, errStale) {
		return cursor, false, nil
	}
	if err != nil {
		return fail(err.Error())
	}
	next := cursor
	if len(effect.Cursor) != 0 {
		if err := effect.Cursor.Compact(); err != nil {
			return fail("Invalid poll cursor")
		}
		next = sql.NullString{String: string(effect.Cursor), Valid: string(effect.Cursor) != "null"}
	}
	entries, err := normalizeAll(effect.Events, state.Source, "")
	if err != nil {
		return fail(err.Error())
	}
	if err := s.checkEventArtifacts(ctx, manifest, entries); err != nil {
		return fail(err.Error())
	}
	if effect.authorizedGitHubRead {
		s.trustGitHub(state, entries, githubReviewRead)
	}
	_, err = s.events.AcceptBatch(ctx, entries, func(ctx context.Context, q *sqlc.Queries) error {
		if err := claimPoll(q); err != nil {
			return err
		}
		n, err := q.FinishPluginPoll(ctx, sqlc.FinishPluginPollParams{
			PollCursor: next, LastRun: sql.NullInt64{Int64: s.now().UnixMilli(), Valid: true}, ID: state.Source.ID,
			SourceGeneration: state.Source.Generation, PluginGeneration: state.PluginGeneration,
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
		return fail("Cannot commit poll result")
	}
	return next, effect.Again, nil
}
