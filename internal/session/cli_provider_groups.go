package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type cliProviderGroup struct {
	db.ProviderGroup
	providers []sqlc.Provider
}

// Keep new inputs in control storage until the workdir and at least one
// provider Runner are online. The turn still owns model and quota selection.
func (s *Service) checkCLIRunners(ctx context.Context, botID string, options engine.Options) error {
	if s.engine.RunnerOffline(ctx, botID, options.RunnerID) {
		return outbound.ErrOffline
	}
	if options.CLIRunnerID == options.RunnerID || !s.engine.RunnerOffline(ctx, botID, options.CLIRunnerID) {
		return nil
	}
	_, group, err := s.cliSelection(ctx, engine.CLITarget{Model: options.Model, CliRunnerID: options.CLIRunnerID})
	if err != nil {
		return err
	}
	if group != nil {
		for _, member := range group.providers {
			if !s.engine.RunnerOffline(ctx, botID, cliRunnerID(member)) {
				return nil
			}
		}
	}
	return outbound.ErrOffline
}

func (s *Service) cliSelection(ctx context.Context, target engine.CLITarget) (sqlc.Provider, *cliProviderGroup, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return sqlc.Provider{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	selected, err := q.GetProvider(ctx, target.Model.Provider)
	if err != nil || !engine.IsCLIAPI(selected.Api) || cliRunnerID(selected) != cmp.Or(target.CliRunnerID, target.RunnerID) {
		return selected, nil, errCLINotRun
	}
	groups, err := db.ReadProviderGroups(ctx, q)
	if err != nil {
		return selected, nil, err
	}
	i := providerGroupIndex(groups, selected)
	if i < 0 {
		return selected, nil, nil
	}
	group := &cliProviderGroup{ProviderGroup: groups[i]}
	for _, id := range group.Members {
		member, err := q.GetProvider(ctx, id)
		if err != nil {
			return selected, nil, err
		}
		group.providers = append(group.providers, member)
	}
	return selected, group, nil
}

func (g *cliProviderGroup) validate(ctx context.Context, q *sqlc.Queries) error {
	groups, err := db.ReadProviderGroups(ctx, q)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(groups, func(current db.ProviderGroup) bool {
		return current.Runtime == g.Runtime && current.Threshold == g.Threshold && slices.Equal(current.Members, g.Members)
	}) {
		return errors.New("the OAR provider group changed before the turn")
	}
	for _, expected := range g.providers {
		current, err := q.GetProvider(ctx, expected.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || current != expected {
			return errors.New("the OAR provider group changed before the turn")
		}
	}
	return nil
}

func (s *Service) promptCLITurn(ctx context.Context, request engine.CLIRequest, turn cliTurn, stream engine.CLIStream, anchor *string) (string, string) {
	target := *request.Target
	selected, group, err := s.cliSelection(ctx, target)
	if errors.Is(err, errCLINotRun) {
		return "", cliNotRun
	}
	if err != nil {
		receiptTrace(turn.session.ID, request.RequestID).WarnContext(ctx, "read OAR provider selection", "err", err)
		return "", "Could not read the OAR provider selection."
	}
	if group == nil {
		if s.engine.Catalog.Models.GetModel(selected.ID, target.Model.ModelID) == nil {
			return "", cliNotRun
		}
		pin, err := s.engine.PinCLITurn(ctx, cliRunnerID(selected), request.Ref.BotID, turn.session.ID, target)
		if err != nil {
			return "", err.Error()
		}
		bound, err := s.bindCLIMember(ctx, request, turn, selected, pin, nil)
		if err != nil {
			return "", err.Error()
		}
		answer, failure, _ := s.promptCLIMember(ctx, request, bound, stream, anchor)
		return answer, failure
	}

	reasons := make([]string, 0, len(group.providers))
	seen := make(map[string]bool, len(group.providers))
	for _, member := range group.providers {
		if ctx.Err() != nil {
			return "", engine.CLIUnknownOutcome
		}
		id := member.ID
		if seen[id] {
			continue
		}
		seen[id] = true
		if reason := s.cliMemberUnavailable(ctx, member, group.ProviderGroup, target); reason != "" {
			reasons = append(reasons, id+": "+reason)
			continue
		}

		candidate := target
		candidate.Model.Provider = id
		candidate.CliRunnerID = cliRunnerID(member)
		request.Target = &candidate
		pin, err := s.engine.PinCLITurn(ctx, candidate.CliRunnerID, request.Ref.BotID, turn.session.ID, candidate)
		if err != nil {
			reasons = append(reasons, id+": "+err.Error())
			continue
		}
		bound, err := s.bindCLIMember(ctx, request, turn, member, pin, group)
		if err != nil {
			return "", id + ": " + err.Error()
		}
		*anchor = ""
		answer, failure, rejected := s.promptCLIMember(ctx, request, bound, stream, anchor)
		if !rejected || ctx.Err() != nil {
			if failure != "" {
				failure = id + ": " + failure
			}
			return answer, failure
		}
		reasons = append(reasons, id+": "+failure)
	}
	if ctx.Err() != nil {
		return "", engine.CLIUnknownOutcome
	}
	return "", "No OAR provider in the group is available. " + strings.Join(reasons, "; ")
}

func providerGroupIndex(groups []db.ProviderGroup, selected sqlc.Provider) int {
	return slices.IndexFunc(groups, func(g db.ProviderGroup) bool {
		return g.Runtime == selected.Args && slices.Contains(g.Members, selected.ID)
	})
}

// cliBindingProvider resolves controls for the existing CLI session. Group
// selection applies only to new inputs.
func (s *Service) cliBindingProvider(ctx context.Context, selected sqlc.Provider, binding sqlc.CliBinding) sqlc.Provider {
	if binding.ProviderID == "" || binding.ProviderID == selected.ID || binding.Runtime != selected.Args {
		return selected
	}
	groups, err := db.ReadProviderGroups(ctx, s.q)
	if err != nil {
		return selected
	}
	i := providerGroupIndex(groups, selected)
	if i < 0 || !slices.Contains(groups[i].Members, binding.ProviderID) {
		return selected
	}
	member, err := s.q.GetProvider(ctx, binding.ProviderID)
	if err == nil && member.Api == "oar" && member.Args == selected.Args {
		return member
	}
	return selected
}

func (s *Service) cliMemberUnavailable(ctx context.Context, p sqlc.Provider, group db.ProviderGroup, target engine.CLITarget) string {
	catalog := s.engine.Catalog
	if p.Api != "oar" || p.Args != group.Runtime || !catalog.IsCLI(p.ID) {
		return "provider does not use the group runtime"
	}
	if err := catalog.ModelReady(p.ID); err != nil {
		// Discovery can still be in progress on a cold start.
		if err := catalog.WaitProvider(ctx, p.ID); err != nil {
			return err.Error()
		}
	}
	if reason := catalog.Failure(p.ID); reason != "" {
		return reason
	}
	model := catalog.Models.GetModel(p.ID, target.Model.ModelID)
	if model == nil {
		return "selected model is unavailable"
	}
	if effort := target.ThinkingLevel; effort != "" && !slices.Contains(ai.GetSupportedThinkingLevels(model), ai.ModelThinkingLevel(effort)) {
		return "selected thinking level is unavailable"
	}
	quota, _ := catalog.ReadQuota(ctx, p.ID, "", "current")
	return quota.Blocked(time.Now(), group.Threshold)
}
