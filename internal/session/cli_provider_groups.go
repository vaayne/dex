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
)

func (s *Service) promptCLITurn(ctx context.Context, request engine.CLIRequest, turn cliTurn, stream engine.CLIStream, anchor *string) (string, string) {
	target := *request.Target
	selected, err := s.q.GetProvider(ctx, target.Model.Provider)
	if err != nil || !engine.IsCLIAPI(selected.Api) || cliRunnerID(selected) != cmp.Or(target.CliRunnerID, target.RunnerID) {
		return "", cliNotRun
	}
	groups, err := db.ReadProviderGroups(ctx, s.q)
	if err != nil {
		receiptTrace(turn.session.ID, request.RequestID).WarnContext(ctx, "read OAR provider groups", "err", err)
		return "", "Could not read OAR provider groups."
	}
	groupIndex := providerGroupIndex(groups, selected)
	if groupIndex < 0 {
		if s.engine.Catalog.Models.GetModel(selected.ID, target.Model.ModelID) == nil {
			return "", cliNotRun
		}
		pin, err := s.engine.PinCLITurn(ctx, cliRunnerID(selected), request.Ref.BotID, turn.session.ID, target)
		if err != nil {
			return "", err.Error()
		}
		bound, err := s.bindCLIMember(ctx, request, turn, selected, pin)
		if err != nil {
			return "", err.Error()
		}
		answer, failure, _ := s.promptCLIMember(ctx, request, bound, stream, anchor)
		return answer, failure
	}

	group := groups[groupIndex]
	reasons := make([]string, 0, len(group.Members))
	seen := make(map[string]bool, len(group.Members))
	for _, id := range group.Members {
		if ctx.Err() != nil {
			return "", engine.CLIUnknownOutcome
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		member, err := s.q.GetProvider(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			reasons = append(reasons, id+": provider was removed")
			continue
		}
		if err != nil {
			receiptTrace(turn.session.ID, request.RequestID).WarnContext(ctx, "read OAR provider", "err", err)
			return "", "Could not read an OAR provider."
		}
		if reason := s.cliMemberUnavailable(ctx, member, group, target); reason != "" {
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
		bound, err := s.bindCLIMember(ctx, request, turn, member, pin)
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
