package session

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
)

type cliProviderGroup struct {
	db.ProviderGroup
	providers []sqlc.Provider
}

// Only probe quotas before admission when a disconnect can change the decision.
// If no member can ever serve this input, let normal selection report the error.
func (s *Service) checkCLIProviders(ctx context.Context, botID string, options engine.Options, createdAt int64) error {
	target := engine.CLITarget{Model: options.Model, RunnerID: options.RunnerID, CliRunnerID: options.CLIRunnerID, ThinkingLevel: options.ThinkingLevel}
	selected, group, err := s.cliSelection(ctx, target)
	if errors.Is(err, errCLINotRun) {
		return fmt.Errorf("%w: %s", engine.ErrInvalidInput, cliNotRun)
	}
	if err != nil {
		return err
	}
	if group == nil {
		if err := runner.CheckRunnerAccess(ctx, s.q, botID, cliRunnerID(selected)); err != nil {
			return err
		}
		if err := runner.CheckCLIHost(ctx, s.q, cliRunnerID(selected)); err != nil {
			return err
		}
		if s.engine.RunnerOffline(ctx, botID, options.CLIRunnerID) {
			return outbound.ErrOffline
		}
		return nil
	}
	if !slices.ContainsFunc(group.providers, func(p sqlc.Provider) bool {
		return s.engine.RunnerOffline(ctx, botID, cliRunnerID(p))
	}) {
		return nil
	}
	var waiting bool
	for _, member := range group.providers {
		reason, offline := s.cliMemberStatus(ctx, botID, member, group.ProviderGroup, target, createdAt)
		if !offline && reason == "" {
			return nil
		}
		waiting = waiting || offline
	}
	if waiting {
		return outbound.ErrOffline
	}
	return nil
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

func (s *Service) promptCLITurn(ctx context.Context, request engine.CLIRequest, turn cliTurn, stream engine.CLIStream, anchor *string) (string, string, bool) {
	target := *request.Target
	selected, group, err := s.cliSelection(ctx, target)
	if errors.Is(err, errCLINotRun) {
		return "", cliNotRun, false
	}
	if err != nil {
		receiptTrace(turn.session.ID, request.RequestID).WarnContext(ctx, "read OAR provider selection", "err", err)
		return "", "Could not read the OAR provider selection.", false
	}
	if group == nil {
		if err := s.engine.Catalog.WaitProvider(ctx, selected.ID); err != nil {
			return "", cliNotRun, errors.Is(err, outbound.ErrOffline)
		}
		if s.engine.Catalog.Models.GetModel(selected.ID, target.Model.ModelID) == nil {
			return "", cliNotRun, false
		}
		pin, err := s.engine.PinCLITurn(ctx, cliRunnerID(selected), request.Ref.BotID, turn.session.ID, target)
		if err != nil {
			return "", err.Error(), runnerSetupOffline(err)
		}
		bound, err := s.bindCLIMember(ctx, request, turn, selected, pin, nil)
		if err != nil {
			return "", err.Error(), false
		}
		answer, failure, _, offline := s.promptCLIMember(ctx, request, bound, stream, anchor)
		return answer, failure, offline
	}

	var disconnected bool
	reasons := make([]string, 0, len(group.providers))
	seen := make(map[string]bool, len(group.providers))
	for _, member := range group.providers {
		if ctx.Err() != nil {
			return "", engine.CLIUnknownOutcome, false
		}
		if err := runner.CheckRunnerAccess(ctx, s.q, request.Ref.BotID, target.RunnerID); err != nil {
			return "", err.Error(), false
		}
		id := member.ID
		if seen[id] {
			continue
		}
		seen[id] = true
		reason, waiting := s.cliMemberStatus(ctx, request.Ref.BotID, member, group.ProviderGroup, target, turn.source.CreatedAt)
		if waiting {
			disconnected = true
			continue
		}
		if reason != "" {
			reasons = append(reasons, id+": "+reason)
			continue
		}

		candidate := target
		candidate.Model.Provider = id
		candidate.CliRunnerID = cliRunnerID(member)
		request.Target = &candidate
		pin, err := s.engine.PinCLITurn(ctx, candidate.CliRunnerID, request.Ref.BotID, turn.session.ID, candidate)
		if err != nil {
			disconnected = disconnected || runnerSetupOffline(err)
			reasons = append(reasons, id+": "+err.Error())
			continue
		}
		bound, err := s.bindCLIMember(ctx, request, turn, member, pin, group)
		if err != nil {
			return "", id + ": " + err.Error(), false
		}
		*anchor = ""
		answer, failure, rejected, offline := s.promptCLIMember(ctx, request, bound, stream, anchor)
		if offline {
			disconnected = true
			continue
		}
		if !rejected || ctx.Err() != nil {
			if failure != "" {
				failure = id + ": " + failure
			}
			return answer, failure, offline
		}
		reasons = append(reasons, id+": "+failure)
	}
	if ctx.Err() != nil {
		return "", engine.CLIUnknownOutcome, false
	}
	return "", "No OAR provider in the group is available. " + strings.Join(reasons, "; "), disconnected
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

// An offline member can justify waiting only if its known configuration
// supports this turn. A cold Runner can still have no discovery result.
func (s *Service) cliMemberStatus(ctx context.Context, botID string, p sqlc.Provider, group db.ProviderGroup, target engine.CLITarget, createdAt int64) (reason string, offline bool) {
	catalog := s.engine.Catalog
	if p.Api != "oar" || p.Args != group.Runtime || !catalog.IsCLI(p.ID) {
		return "provider does not use the group runtime", false
	}
	// The selected Machine was checked with the workdir. A different group
	// member can lose its enrollment while the turn waits for its Runner.
	machine := cliRunnerID(p)
	if err := runner.CheckRunnerAccess(ctx, s.q, botID, machine); err != nil {
		return err.Error(), false
	}
	if err := runner.CheckCLIHost(ctx, s.q, machine); err != nil {
		return err.Error(), false
	}
	if machine != target.CliRunnerID {
		if err := checkRunnerPairing(ctx, s.q, machine, machine, createdAt); err != nil {
			if errors.Is(err, errRunnerPairingChanged) {
				return err.Error(), false
			}
			return "could not check Runner pairing", false
		}
	}
	offline = s.engine.RunnerOffline(ctx, botID, machine)
	if offline {
		if catalog.AwaitingRunnerDiscovery(p.ID) {
			return "", true
		}
	} else if err := catalog.WaitProvider(ctx, p.ID); err != nil {
		return err.Error(), errors.Is(err, outbound.ErrOffline)
	}
	if reason := catalog.Failure(p.ID); reason != "" {
		return reason, false
	}
	model := catalog.Models.GetModel(p.ID, target.Model.ModelID)
	if model == nil {
		return "selected model is unavailable", false
	}
	if effort := target.ThinkingLevel; effort != "" && !slices.Contains(ai.GetSupportedThinkingLevels(model), ai.ModelThinkingLevel(effort)) {
		return "selected thinking level is unavailable", false
	}
	if offline {
		return "", true
	}
	quota, _ := catalog.ReadQuota(ctx, p.ID, "", "current")
	return quota.Blocked(time.Now(), group.Threshold), false
}
