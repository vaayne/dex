package account

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/settings"
	"github.com/vaayne/dex/internal/task"
)

type cliAuthorization struct {
	Model           engine.ModelRef
	ProviderVersion int64
	BotVersion      string
	Runner          runnerGrant
	CLIRunner       runnerGrant
	Cwd             string
}

func (a cliAuthorization) cliRunner() runnerGrant {
	if a.CLIRunner.ID != "" {
		return a.CLIRunner
	}
	return a.Runner
}

func (a cliAuthorization) provider(ctx context.Context, q *sqlc.Queries, user, runtime string) (sqlc.Provider, error) {
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: user, RuntimeID: runtime})
	if err != nil {
		return sqlc.Provider{}, cliScopeError(err)
	}
	if access != a.BotVersion {
		return sqlc.Provider{}, ErrDenied
	}
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: a.Model.Provider})
	if err != nil {
		return sqlc.Provider{}, cliScopeError(err)
	}
	cliGrant := a.cliRunner()
	if p.Api != "oar" || p.CreatedAt != a.ProviderVersion ||
		cmp.Or(p.RunnerID, runner.LocalID) != cliGrant.ID || (p.Models != "" && !slices.Contains(strings.Split(p.Models, ","), a.Model.ModelID)) {
		return sqlc.Provider{}, ErrDenied
	}
	if cliGrant.ID == a.Runner.ID && a.Runner.ID != runner.LocalID && (a.Runner.Enrollment == "" || a.Cwd == "") {
		return sqlc.Provider{}, ErrDenied
	}
	if cliGrant.ID != a.Runner.ID {
		if _, err := accountAdminEpoch(ctx, q, user); err != nil {
			return sqlc.Provider{}, ErrDenied
		}
		if err := cliGrant.check(ctx, q, user); err != nil {
			return sqlc.Provider{}, err
		}
	}
	return p, a.Runner.check(ctx, q, user)
}

func (c *Chat) cliLocation(ctx context.Context, q *sqlc.Queries, s sqlc.Session, runtime, cliRunner string) (runnerGrant, runnerGrant, string, error) {
	binding, err := sessionRunnerGrant(ctx, q, s)
	if err != nil {
		return runnerGrant{}, runnerGrant{}, "", err
	}
	cwd := s.Cwd
	if binding.ID == "" {
		binding, err = c.defaultHostRunner(ctx, q, s)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
		bot, err := q.GetBot(ctx, s.BotID)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
		cwd = cmp.Or(cwd, bot.Cwd)
	}
	if binding.ID == runner.LocalID {
		cwd, err = c.resolveLocalProject(ctx, runtime, cwd)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
	} else if binding.Enrollment != "" && cwd == "" {
		cwd, err = q.AccountRunnerWorkspace(ctx, workspaceKey(s, binding))
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", err
		}
	}
	if binding.ID == cliRunner {
		if cliRunner != runner.LocalID && binding.Enrollment == "" {
			return runnerGrant{}, runnerGrant{}, "", ErrDenied
		}
		return binding, binding, cwd, nil
	}
	// Cross-runner CLI turns (workspace on one Runner, CLI provider on another) are admin-only.
	epoch, err := accountAdminEpoch(ctx, q, c.user)
	if err != nil {
		return runnerGrant{}, runnerGrant{}, "", ErrDenied
	}
	var cliGrant runnerGrant
	if cliRunner == runner.LocalID {
		cliGrant = runnerGrant{ID: runner.LocalID, HostEpoch: fmt.Sprint(epoch)}
	} else {
		enrollment, err := runner.PersonalEnrollment(ctx, q, c.user, cliRunner)
		if err != nil {
			return runnerGrant{}, runnerGrant{}, "", cliScopeError(err)
		}
		cliGrant = runnerGrant{ID: cliRunner, Enrollment: enrollment}
	}
	return binding, cliGrant, cwd, nil
}

func (c *Chat) pinCLI(ctx context.Context, q *sqlc.Queries, s sqlc.Session, ref engine.Ref, input *engine.Input) error {
	p, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: input.Model.Provider})
	if err != nil {
		return cliScopeError(err)
	}
	if p.Api != "oar" || c.machines == nil {
		return ErrDenied
	}
	binding, cliGrant, cwd, err := c.cliLocation(ctx, q, s, ref.BotID, cmp.Or(p.RunnerID, runner.LocalID))
	if err != nil {
		return err
	}
	access, err := q.AccountBotAccess(ctx, sqlc.AccountBotAccessParams{UserID: c.user, RuntimeID: ref.BotID})
	if err != nil {
		return err
	}
	auth := cliAuthorization{Model: input.Model, ProviderVersion: p.CreatedAt, BotVersion: access, Runner: binding, CLIRunner: cliGrant, Cwd: cwd}
	if _, err := auth.provider(ctx, q, c.user, ref.BotID); err != nil {
		return err
	}
	receipt, err := json.Marshal(chatAuthorization{CLI: &auth})
	if err != nil {
		return err
	}
	input.CLI, input.RunnerID, input.Cwd = true, binding.ID, cwd
	input.CLIRunnerID = cliGrant.ID
	input.ChatGrant = string(receipt)
	return nil
}

func (c *Chat) cliDispatchScope(ctx context.Context, q *sqlc.Queries, request engine.CLIRequest, a cliAuthorization, checkCwd bool) (sqlc.Session, sqlc.Provider, error) {
	target := request.Target
	if target == nil || target.Model != a.Model || target.RunnerID != a.Runner.ID ||
		(a.Cwd != "" && target.Cwd != a.Cwd) || len(request.Attachments) != 0 {
		return sqlc.Session{}, sqlc.Provider{}, ErrDenied
	}
	s, err := q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: request.Ref.BotID, ExecutionID: sql.NullInt64{Int64: request.Ref.ID, Valid: true},
	})
	if err != nil {
		return s, sqlc.Provider{}, cliScopeError(err)
	}
	if s.UserID != c.user || s.AbortPending != 0 {
		return s, sqlc.Provider{}, ErrDenied
	}
	switch request.Origin {
	case "web":
		if !isWebSource(request.Ref.BotID, s, request.Source) {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "dream":
		if request.Source != "dex:"+request.Ref.BotID+"/dream/"+request.RequestID {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "":
		if request.EntryKind != "dex.task_wake" {
			return s, sqlc.Provider{}, ErrDenied
		}
	case "automation", "task", "event", "parent", "child", "telegram", "feishu", "wechat":
	default:
		if !strings.HasPrefix(request.Origin, "telegram:") && !strings.HasPrefix(request.Origin, "feishu:") && !strings.HasPrefix(request.Origin, "wechat:") {
			return s, sqlc.Provider{}, ErrDenied
		}
	}
	binding, cliGrant, cwd, err := c.cliLocation(ctx, q, s, request.Ref.BotID, a.cliRunner().ID)
	if err != nil {
		return s, sqlc.Provider{}, err
	}
	if binding != a.Runner || cliGrant != a.cliRunner() {
		return s, sqlc.Provider{}, ErrDenied
	}
	if checkCwd {
		if a.Cwd != "" && cwd != a.Cwd {
			return s, sqlc.Provider{}, ErrDenied
		}
		if a.Cwd == "" && target.Cwd != cwd {
			return s, sqlc.Provider{}, ErrDenied
		}
	}
	switch request.Origin {
	case "dream":
		if err := checkDreamReceipt(ctx, q, s, request.RequestID, request.AccountGrant); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "automation":
		if _, err := CheckAutomationRun(ctx, q, s, request.RequestID); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "event":
		if err := CheckEventGrant(ctx, q, s.UserID, s.BotID, request.AccountGrant); err != nil {
			return s, sqlc.Provider{}, err
		}
	case "task", "":
		grant, err := CheckTaskDelivery(ctx, q, s, request.RequestID)
		if err != nil {
			return s, sqlc.Provider{}, err
		}
		if request.Origin == "" && grant != request.AccountGrant {
			return s, sqlc.Provider{}, ErrDenied
		}
	default:
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: s.ID, UserID: c.user})
		if err != nil {
			return s, sqlc.Provider{}, err
		}
		if !personal {
			if _, taskErr := CheckTaskDelivery(ctx, q, s, request.RequestID); taskErr != nil {
				return s, sqlc.Provider{}, ErrDenied
			}
		}
	}
	p, err := a.provider(ctx, q, c.user, request.Ref.BotID)
	return s, p, err
}

func (c *Chat) setTurnOffline(id int64, waiting bool) {
	if c.turnOffline != nil {
		c.turnOffline(id, waiting)
	}
}

func (c *Chat) runnerOnlineWait() <-chan struct{} {
	if c.runnerOnlineCh != nil {
		return c.runnerOnlineCh()
	}
	return nil
}

type accountCLIProviderGroup struct {
	db.ProviderGroup
	providers []sqlc.Provider
}

func cliRunnerID(p sqlc.Provider) string {
	return cmp.Or(p.RunnerID, runner.LocalID)
}

func runnerSetupOffline(err error) bool {
	return errors.Is(err, outbound.ErrOffline) || errors.Is(err, outbound.ErrUnknown)
}

var errAccountRunnerPairingChanged = fmt.Errorf("%w: Runner pairing changed. Check the Runner before sending a new message", engine.ErrInvalidInput)

func checkAccountRunnerPairing(ctx context.Context, q *sqlc.Queries, workdir, provider string, createdAt int64) error {
	if workdir == runner.LocalID && provider == runner.LocalID {
		return nil
	}
	stale, err := q.HasStaleRunnerPairing(ctx, sqlc.HasStaleRunnerPairingParams{
		Workdir: workdir, Provider: provider, CreatedAt: createdAt,
	})
	if stale {
		return errAccountRunnerPairingChanged
	}
	return err
}

func (c *Chat) cliSelection(ctx context.Context, q *sqlc.Queries, providerID, cliRunner, workdirRunner string) (sqlc.Provider, *accountCLIProviderGroup, error) {
	selected, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: providerID})
	if err != nil || !engine.IsCLIAPI(selected.Api) || cliRunnerID(selected) != cmp.Or(cliRunner, workdirRunner) {
		return selected, nil, ErrDenied
	}
	groups, err := settings.ReadAccountProviderGroups(ctx, q, c.user)
	if err != nil {
		return selected, nil, err
	}
	i := slices.IndexFunc(groups, func(g db.ProviderGroup) bool {
		return g.Runtime == selected.Args && slices.Contains(g.Members, selected.ID)
	})
	if i < 0 {
		return selected, nil, nil
	}
	group := &accountCLIProviderGroup{ProviderGroup: groups[i]}
	for _, id := range group.Members {
		member, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: id})
		if err != nil {
			return selected, nil, err
		}
		group.providers = append(group.providers, member)
	}
	return selected, group, nil
}

func (g *accountCLIProviderGroup) validate(ctx context.Context, q *sqlc.Queries, user string) error {
	groups, err := settings.ReadAccountProviderGroups(ctx, q, user)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(groups, func(current db.ProviderGroup) bool {
		return current.Runtime == g.Runtime && current.Threshold == g.Threshold && slices.Equal(current.Members, g.Members)
	}) {
		return errors.New("the OAR provider group changed before the turn")
	}
	for _, expected := range g.providers {
		current, err := q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: user, ID: expected.ID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || current != expected {
			return errors.New("the OAR provider group changed before the turn")
		}
	}
	return nil
}

func (c *Chat) cliMemberStatus(ctx context.Context, q *sqlc.Queries, botID, runtimeID string, p sqlc.Provider, group db.ProviderGroup, target engine.CLITarget, createdAt int64) (reason string, offline bool) {
	catalog := c.bots.Catalog
	if p.Api != "oar" || p.Args != group.Runtime || !catalog.IsCLI(p.ID) {
		return "provider does not use the group runtime", false
	}
	machine := cliRunnerID(p)
	if err := runner.CheckRunnerAccess(ctx, q, botID, machine); err != nil {
		return err.Error(), false
	}
	if err := runner.CheckCLIHost(ctx, q, machine); err != nil {
		return err.Error(), false
	}
	if machine != target.CliRunnerID && createdAt > 0 {
		if err := checkAccountRunnerPairing(ctx, q, machine, machine, createdAt); err != nil {
			if errors.Is(err, errAccountRunnerPairingChanged) {
				return err.Error(), false
			}
			return "could not check Runner pairing", false
		}
	}
	offline = c.bots.RunnerOffline(ctx, runtimeID, machine)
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

// CheckCLIProviders checks whether a queued account CLI turn must wait for an offline CLI Runner.
func (c *Chat) CheckCLIProviders(ctx context.Context, conv sqlc.Session, options engine.Options, createdAt int64) error {
	runtimeID, err := c.q.ExecutionWorkspace(ctx, sqlc.ExecutionWorkspaceParams{UserID: c.user, BotID: conv.BotID})
	if err != nil {
		return err
	}
	selected, group, err := c.cliSelection(ctx, c.q, options.Model.Provider, options.CLIRunnerID, options.RunnerID)
	if err != nil {
		return err
	}
	if group == nil {
		machine := cliRunnerID(selected)
		if err := runner.CheckRunnerAccess(ctx, c.q, conv.BotID, machine); err != nil {
			return err
		}
		if err := runner.CheckCLIHost(ctx, c.q, machine); err != nil {
			return err
		}
		if err := checkAccountRunnerPairing(ctx, c.q, cmp.Or(options.RunnerID, runner.LocalID), machine, createdAt); err != nil {
			return err
		}
		if c.bots.RunnerOffline(ctx, runtimeID, machine) {
			return outbound.ErrOffline
		}
		return nil
	}
	if !slices.ContainsFunc(group.providers, func(p sqlc.Provider) bool {
		return c.bots.RunnerOffline(ctx, runtimeID, cliRunnerID(p))
	}) {
		return nil
	}
	target := engine.CLITarget{Model: options.Model, RunnerID: options.RunnerID, CliRunnerID: options.CLIRunnerID, ThinkingLevel: options.ThinkingLevel}
	var waiting bool
	for _, member := range group.providers {
		reason, offline := c.cliMemberStatus(ctx, c.q, conv.BotID, runtimeID, member, group.ProviderGroup, target, createdAt)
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

// CLIDetails reports the last active CLI binding and usage for an account Session.
func (c *Chat) CLIDetails(ctx context.Context, conv sqlc.Session, providerID, modelID string) (report *engine.CLIUsage, handoff bool, activeProvider string) {
	if providerID == "" {
		return nil, false, ""
	}
	selected, err := c.q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: providerID})
	if err != nil || !engine.IsCLIAPI(selected.Api) {
		return nil, false, ""
	}
	binding, err := c.q.GetCliBinding(ctx, conv.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, false, ""
	}
	provider := selected
	if binding.ProviderID != "" && binding.ProviderID != selected.ID && binding.Runtime == selected.Args {
		if groups, gErr := settings.ReadAccountProviderGroups(ctx, c.q, c.user); gErr == nil {
			if i := slices.IndexFunc(groups, func(g db.ProviderGroup) bool {
				return g.Runtime == selected.Args && slices.Contains(g.Members, selected.ID)
			}); i >= 0 && slices.Contains(groups[i].Members, binding.ProviderID) {
				if member, mErr := c.q.GetOwnedAccountProvider(ctx, sqlc.GetOwnedAccountProviderParams{UserID: c.user, ID: binding.ProviderID}); mErr == nil && member.Api == "oar" && member.Args == selected.Args {
					provider = member
				}
			}
		}
	}
	sameTarget := binding.ProviderID == provider.ID && binding.RunnerID == cliRunnerID(provider) &&
		binding.ModelID == modelID && binding.Command == provider.Command && binding.Runtime == provider.Args
	if sameTarget && binding.UsageJson != "" {
		_ = json.Unmarshal([]byte(binding.UsageJson), &report)
	}
	if binding.ExternalID.Valid {
		activeProvider = binding.ProviderID
	}
	if activeProvider == "" && sameTarget {
		activeProvider = provider.ID
	}
	return report, binding.ExternalID.Valid && !sameTarget, activeProvider
}

func (c *Chat) runCLITurn(ctx context.Context, request engine.CLIRequest, stream engine.CLIStream) (string, string) {
	// Older inputs can have a committed CLI result without an account grant.
	// Project that result only in its original account and Session.
	if request.AccountGrant == "" {
		receipt, err := c.dispatchedCLIReceipt(ctx, request)
		if err != nil {
			return "", engine.CLIUnknownOutcome
		}
		if receipt.ProviderID != "" && stream.OnProvider != nil {
			stream.OnProvider(receipt.ProviderID)
		}
		if receipt.Answer.Valid {
			return receipt.Answer.String, ""
		}
		return "", cmp.Or(receipt.Failure.String, engine.CLIUnknownOutcome)
	}
	var grant chatAuthorization
	if c.machines == nil || json.Unmarshal([]byte(request.AccountGrant), &grant) != nil || grant.CLI == nil {
		return "", ErrDenied.Error()
	}
	a := *grant.CLI
	s, _, err := c.cliDispatchScope(ctx, c.q, request, a, true)
	if err != nil {
		return "", ErrDenied.Error()
	}
	// The native entry also makes duplicate Web request IDs in other Sessions
	// independent. An unfinished dispatch receipt must never be replayed.
	key := fmt.Sprintf("account-cli/%d/%d/%d", s.ID, request.Ref.ID, request.InputID)
	prior, err := c.q.GetOperation(ctx, sqlc.GetOperationParams{UserID: c.user, Key: key})
	if err == nil {
		var outcome cliOutcome
		if prior.Action != "account-cli" || prior.SessionID != s.ID || json.Unmarshal([]byte(prior.Result), &outcome) != nil {
			return "", engine.CLIUnknownOutcome
		}
		return outcome.Answer, outcome.Failure
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", engine.CLIUnknownOutcome
	}

	ctx = runner.WithSession(ctx, s.ID)
	defer c.setTurnOffline(s.ID, false)

	var createdAt int64
	var submissionID string
	if request.RequestID != "" {
		subID := session.AccountWebReceiptID(c.user, s.ID, request.RequestID)
		if sub, sErr := c.q.GetSubmission(ctx, subID); sErr == nil {
			createdAt = sub.CreatedAt
			submissionID = sub.ID
		} else if sub, sErr := c.q.GetSubmission(ctx, request.RequestID); sErr == nil {
			createdAt = sub.CreatedAt
			submissionID = sub.ID
		}
	}
	if submissionID != "" {
		var existing *sqlc.CliAttempt
		var claimed bool
		claimErr := c.writeControl(ctx, func(q *sqlc.Queries) error {
			receipt, err := q.GetCliAttempt(ctx, submissionID)
			if err == nil {
				if receipt.Unsent == 0 {
					existing = &receipt
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err := q.ClaimCliAttempt(ctx, submissionID); err != nil {
				return err
			}
			claimed = true
			return nil
		})
		if claimErr != nil {
			return "", engine.CLIUnknownOutcome
		}
		if existing != nil {
			if existing.ProviderID != "" && stream.OnProvider != nil {
				stream.OnProvider(existing.ProviderID)
			}
			if existing.Answer.Valid {
				return existing.Answer.String, ""
			}
			return "", cmp.Or(existing.Failure.String, engine.CLIUnknownOutcome)
		}
		if claimed && c.cliChanges != nil {
			c.cliChanges.PublishFor(c.user, change.TopicSessions, change.TopicBoard, change.TopicAutomations)
		}
	}
	finishAttempt := func(answer, failure string) (string, string) {
		if submissionID != "" && ctx.Err() == nil && (answer != "" || failure != "") {
			write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_ = c.writeControl(write, func(q *sqlc.Queries) error {
				receipt, err := q.GetCliAttempt(write, submissionID)
				if errors.Is(err, sql.ErrNoRows) {
					return nil
				}
				if err != nil {
					return err
				}
				if receipt.Answer.Valid || receipt.Failure.Valid {
					return nil
				}
				_, err = q.FinishCliAttempt(write, sqlc.FinishCliAttemptParams{
					SubmissionID: submissionID,
					Answer:       sql.NullString{String: answer, Valid: failure == ""},
					Failure:      sql.NullString{String: failure, Valid: failure != ""},
				})
				return err
			})
		}
		return answer, failure
	}

	for delay := 50 * time.Millisecond; ctx.Err() == nil; delay = min(delay*2, 30*time.Second) {
		online := c.runnerOnlineWait()
		s, provider, err := c.cliDispatchScope(ctx, c.q, request, a, true)
		if err != nil {
			return "", ErrDenied.Error()
		}
		if createdAt > 0 {
			if pErr := checkAccountRunnerPairing(ctx, c.q, a.Runner.ID, a.cliRunner().ID, createdAt); pErr != nil {
				return "", pErr.Error()
			}
		}
		if c.bots.RunnerOffline(ctx, request.Ref.BotID, a.Runner.ID) {
			c.setTurnOffline(s.ID, true)
			select {
			case <-ctx.Done():
			case <-online:
			case <-time.After(delay):
			}
			continue
		}
		_, group, gErr := c.cliSelection(ctx, c.q, provider.ID, a.cliRunner().ID, a.Runner.ID)
		if gErr != nil {
			return "", "Could not read the OAR provider selection."
		}
		if group == nil {
			if wErr := c.bots.Catalog.WaitProvider(ctx, provider.ID); wErr != nil {
				if errors.Is(wErr, outbound.ErrOffline) {
					c.setTurnOffline(s.ID, true)
					select {
					case <-ctx.Done():
					case <-online:
					case <-time.After(delay):
					}
					continue
				}
				return "", wErr.Error()
			}
			if c.bots.Catalog.Models.GetModel(provider.ID, a.Model.ModelID) == nil {
				return "", "selected model is unavailable"
			}
			answer, failure, _, offline := c.promptAccountCLIMember(ctx, request, a, s, provider, a.cliRunner(), *request.Target, nil, key, submissionID, stream)
			if !offline {
				return finishAttempt(answer, failure)
			}
			c.setTurnOffline(s.ID, true)
			select {
			case <-ctx.Done():
			case <-online:
			case <-time.After(delay):
			}
			continue
		}

		var disconnected bool
		reasons := make([]string, 0, len(group.providers))
		seen := make(map[string]bool, len(group.providers))
		for _, member := range group.providers {
			if ctx.Err() != nil {
				return "", engine.CLIUnknownOutcome
			}
			if seen[member.ID] {
				continue
			}
			seen[member.ID] = true
			reason, waiting := c.cliMemberStatus(ctx, c.q, s.BotID, request.Ref.BotID, member, group.ProviderGroup, *request.Target, createdAt)
			if waiting {
				disconnected = true
				continue
			}
			if reason != "" {
				reasons = append(reasons, member.ID+": "+reason)
				continue
			}
			_, memberCLIGrant, _, locErr := c.cliLocation(ctx, c.q, s, request.Ref.BotID, cliRunnerID(member))
			if locErr != nil {
				reasons = append(reasons, member.ID+": "+locErr.Error())
				continue
			}
			candidate := *request.Target
			candidate.Model.Provider = member.ID
			candidate.CliRunnerID = memberCLIGrant.ID
			answer, failure, rejected, offline := c.promptAccountCLIMember(ctx, request, a, s, member, memberCLIGrant, candidate, group, key, submissionID, stream)
			if offline {
				disconnected = true
				continue
			}
			if !rejected || ctx.Err() != nil {
				if failure != "" {
					failure = member.ID + ": " + failure
				}
				return finishAttempt(answer, failure)
			}
			reasons = append(reasons, member.ID+": "+failure)
		}
		if ctx.Err() != nil {
			return "", engine.CLIUnknownOutcome
		}
		if disconnected {
			c.setTurnOffline(s.ID, true)
			select {
			case <-ctx.Done():
			case <-online:
			case <-time.After(delay):
			}
			continue
		}
		return finishAttempt("", "No OAR provider in the group is available. "+strings.Join(reasons, "; "))
	}
	return "", engine.CLIUnknownOutcome
}

func (c *Chat) promptAccountCLIMember(
	ctx context.Context,
	request engine.CLIRequest,
	a cliAuthorization,
	s sqlc.Session,
	provider sqlc.Provider,
	cliGrant runnerGrant,
	target engine.CLITarget,
	group *accountCLIProviderGroup,
	key string,
	submissionID string,
	stream engine.CLIStream,
) (answer, failure string, rejected, offline bool) {
	var dispatched atomic.Bool
	check := func(ctx context.Context) error {
		_, _, err := c.cliDispatchScope(ctx, c.q, request, a, !dispatched.Load())
		return err
	}
	var pin engine.CLIBinding
	var err error
	if cliGrant.ID == runner.LocalID || cliGrant.ID != a.Runner.ID {
		pin, err = c.bots.PinCLITurn(ctx, cliGrant.ID, request.Ref.BotID, s.ID, target)
	} else {
		client, connectErr := c.machines.PersonalConnectionAt(ctx, c.user, cliGrant.ID, cliGrant.Enrollment)
		if connectErr != nil {
			return "", "The personal Runner for this CLI input is unavailable.", false, runnerSetupOffline(connectErr)
		}
		pin, err = engine.PinAccountCLI(ctx, client, cliGrant.ID, a.Cwd)
	}
	if err != nil {
		if cliGrant.ID == runner.LocalID || cliGrant.ID != a.Runner.ID {
			return "", err.Error(), false, runnerSetupOffline(err)
		}
		return "", "The Runner or project for this CLI input is unavailable.", false, runnerSetupOffline(err)
	}
	history, err := c.bots.CLIHistory(ctx, request.Ref, request.InputID)
	if err != nil {
		return "", "Dex could not read the CLI conversation.", false, false
	}
	pin.Command, pin.Runtime = provider.Command, provider.Args
	missed, _ := history.Since(0)
	if existing, bErr := c.q.GetCliBinding(ctx, s.ID); bErr == nil {
		if existing.ExternalID.Valid &&
			existing.ProviderID == provider.ID && existing.ModelID == a.Model.ModelID &&
			existing.RunnerID == pin.RunnerID && existing.Cwd == pin.Cwd && existing.HostKey == pin.HostKey {
			if delta, resumable := history.Since(existing.SeenInput); resumable {
				missed = delta
				pin.ExternalID = existing.ExternalID.String
				pin.InstructionsHash = existing.InstructionsHash
			}
		}
	}

	var hooks engine.CLITurnHooks
	hooks.BeforeInput = func(ctx context.Context) error {
		if c.bots.RunnerOffline(ctx, request.Ref.BotID, a.Runner.ID) || c.bots.RunnerOffline(ctx, request.Ref.BotID, cliGrant.ID) {
			offline = true
			return outbound.ErrOffline
		}
		err := c.writeControl(ctx, func(q *sqlc.Queries) error {
			if _, _, err := c.cliDispatchScope(ctx, q, request, a, true); err != nil {
				return err
			}
			if group != nil {
				if err := group.validate(ctx, q, c.user); err != nil {
					return err
				}
			}
			n, err := q.CreateOperation(ctx, sqlc.CreateOperationParams{
				UserID: c.user, Key: key, BotID: s.BotID, SessionID: s.ID,
				SourceRequestID: request.RequestID, Action: "account-cli",
			})
			if err == nil && n == 0 {
				return errors.New("the CLI dispatch already has a receipt")
			}
			if err != nil {
				return err
			}
			if submissionID != "" {
				if _, err := q.SetCliAttemptProvider(ctx, sqlc.SetCliAttemptProviderParams{
					SubmissionID: submissionID, ProviderID: provider.ID,
				}); err != nil {
					return err
				}
				if _, err := q.DispatchCliAttempt(ctx, submissionID); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil {
			dispatched.Store(true)
			c.setTurnOffline(s.ID, false)
		} else if errors.Is(err, outbound.ErrOffline) {
			offline = true
		}
		return err
	}
	hooks.OnUnsent = func() { offline = true }
	hooks.OnQuotaRejection = func() { rejected = true }
	var forkAnchor string
	hooks.OnForkAnchor = func(anchor string) { forkAnchor = anchor }
	hooks.OnContextUsage = func(usage engine.CLIUsage) {
		raw, err := json.Marshal(usage)
		if err != nil {
			return
		}
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = c.writeControl(write, func(q *sqlc.Queries) error {
			_, err := q.SetCliUsage(write, sqlc.SetCliUsageParams{SessionID: s.ID, UsageJson: string(raw)})
			return err
		})
	}
	_, adminErr := accountAdminEpoch(ctx, c.q, c.user)
	isAdmin := adminErr == nil
	hooks.SetExternalID = func(ctx context.Context, externalID string) error {
		if pin.RunnerID != runner.LocalID && !isAdmin {
			return check(ctx)
		}
		return c.recordLocalCLIBinding(ctx, request, a, provider, pin, externalID)
	}
	hooks.ReplaceSession = func(ctx context.Context, externalID string) error {
		if pin.RunnerID != runner.LocalID && !isAdmin {
			return nil
		}
		return c.writeControl(ctx, func(q *sqlc.Queries) error {
			cur, err := q.GetSession(ctx, s.ID)
			if err != nil {
				return err
			}
			if cur.UserID != c.user {
				return ErrDenied
			}
			_, err = q.ReplaceCliSession(ctx, sqlc.ReplaceCliSessionParams{
				SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
			})
			return err
		})
	}
	hooks.OnInstructions = func(hash string) {
		write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_ = c.writeControl(write, func(q *sqlc.Queries) error {
			_, err := q.SetCliInstructionsHash(write, sqlc.SetCliInstructionsHashParams{
				SessionID: s.ID, InstructionsHash: hash,
			})
			return err
		})
	}
	hooks.Authorize = check
	if c.cliChanges != nil {
		hooks.OnLiveChange = func() { c.cliChanges.PublishFor(c.user, change.TopicSessions, change.TopicBoard) }
	}
	if c.cliMCP != nil {
		source := engine.TaskContext{
			BotID: request.Ref.BotID, ConversationID: request.Ref.ID, SourceRequestID: request.RequestID,
			AccountModel: a.Model, AccountGrant: request.AccountGrant, AccountOrigin: request.Origin, AccountSource: request.Source,
			RunInputIDs: []string{request.RequestID},
		}
		cliInput := engine.Input{
			Origin:       request.Origin,
			Source:       request.Source,
			Child:        s.ParentID.Valid,
			FrontDesk:    s.ChannelKey == session.MainKey && !s.ParentID.Valid,
			ReportToMain: !s.ParentID.Valid && s.ChannelKey != session.MainKey && !strings.HasPrefix(request.Origin, engine.IndependentRequestOrigin),
		}
		if request.Origin == "task" {
			cliInput.TaskDelivery = true
		} else if delivery, active, dErr := task.ActiveDeliveryTask(ctx, c.q, s.ID); dErr == nil && active && delivery.UserID == s.UserID && delivery.ResponsibleSessionID.Int64 == s.ID {
			cliInput.TaskDelivery = true
		}
		hooks.Revoke, err = c.bots.GrantAccountCLIMCP(ctx, c.cliMCP, source, &pin,
			engine.AccountCLITurn{User: c.user, Runner: cliGrant.ID, Input: cliInput, AllowHostBridge: adminErr == nil, Authorize: check, Dispatched: dispatched.Load})
		if err != nil {
			if strings.Contains(err.Error(), "Dex MCP bridge") {
				return "", err.Error(), false, false
			}
			return "", "Dex could not grant the CLI tool scope.", false, false
		}
	}

	turn, stopTurn := context.WithCancelCause(ctx)
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-turn.Done():
				return
			case <-ticker.C:
				if err := check(turn); err != nil {
					stopTurn(err)
					return
				}
			}
		}
	}()
	defer func() {
		stopTurn(nil)
		<-guardDone
	}()
	runtime := &cliRuntimeGrant{receipt: request.AccountGrant, inputID: request.InputID, check: check}
	c.cliRuntime.Store(request.Ref, runtime)
	defer c.cliRuntime.CompareAndDelete(request.Ref, runtime)
	if stream.OnProvider != nil {
		stream.OnProvider(provider.ID)
	}
	reqCopy := request
	reqCopy.Target = &target
	prompt := engine.CLIPrompt{Request: reqCopy, History: history, Missed: missed}
	session.ApplyAccountCLIPrompt(s, request.Source, request.Origin, &pin, &prompt)
	answer, failure = c.bots.PromptCLI(turn, pin, prompt, stream, hooks)
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	canceled := ctx.Err() != nil
	if dispatched.Load() && (offline || rejected) {
		resetErr := c.writeControl(write, func(q *sqlc.Queries) error {
			if _, err := q.ResetUnsentAccountCLIInput(write, sqlc.ResetUnsentAccountCLIInputParams{
				UserID: c.user, Key: key, SessionID: s.ID,
			}); err != nil {
				return err
			}
			if submissionID != "" {
				if _, err := q.ResetUnsentCliAttempt(write, submissionID); err != nil {
					return err
				}
			}
			return nil
		})
		if resetErr != nil {
			return "", engine.CLIUnknownOutcome, false, false
		}
		return answer, failure, rejected, offline
	}
	if !dispatched.Load() && (offline || rejected) {
		return answer, failure, rejected, offline
	}
	err = c.writeControl(write, func(q *sqlc.Queries) error {
		if canceled {
			return nil
		}
		if _, _, err := c.cliDispatchScope(write, q, request, a, !dispatched.Load()); err != nil {
			answer, failure = "", ErrDenied.Error()
		}
		if !dispatched.Load() {
			return nil
		}
		result, err := json.Marshal(cliOutcome{Answer: answer, Failure: failure})
		if err != nil {
			return err
		}
		count, err := q.FinishAccountCLIInput(write, sqlc.FinishAccountCLIInputParams{
			UserID: c.user, Key: key, SessionID: s.ID, Result: string(result),
		})
		if err == nil && count != 1 {
			return errors.New("the CLI dispatch has no unfinished receipt")
		}
		if err != nil {
			return err
		}
		if submissionID != "" {
			if _, err := q.FinishCliAttempt(write, sqlc.FinishCliAttemptParams{
				SubmissionID: submissionID,
				Answer:       sql.NullString{String: answer, Valid: failure == ""},
				Failure:      sql.NullString{String: failure, Valid: failure != ""},
			}); err != nil {
				return err
			}
			if failure == "" && forkAnchor != "" {
				if _, err := q.SetCliForkAnchor(write, sqlc.SetCliForkAnchorParams{
					SubmissionID: submissionID,
					ForkAnchor:   forkAnchor,
				}); err != nil {
					return err
				}
			}
		}
		if failure == "" {
			_, err = q.SetCliSeenInput(write, sqlc.SetCliSeenInputParams{SessionID: s.ID, SeenInput: request.InputID})
			return err
		}
		return nil
	})
	if canceled {
		return "", engine.CLIUnknownOutcome, false, false
	}
	if err != nil {
		return "", engine.CLIUnknownOutcome, false, false
	}
	return answer, failure, false, false
}

func (c *Chat) recordLocalCLIBinding(ctx context.Context, request engine.CLIRequest, a cliAuthorization, p sqlc.Provider, pin engine.CLIBinding, externalID string) error {
	return c.writeControl(ctx, func(q *sqlc.Queries) error {
		s, _, err := c.cliDispatchScope(ctx, q, request, a, false)
		if err != nil {
			return err
		}
		previous, err := q.GetCliBinding(ctx, s.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// An older process still needs its host and process group for cleanup.
		if previous.ProcessGroup != 0 {
			return nil
		}
		if err == nil && previous.ProviderID == p.ID && previous.ModelID == a.Model.ModelID &&
			previous.Command == p.Command && previous.Runtime == p.Args &&
			previous.RunnerID == pin.RunnerID && previous.Cwd == pin.Cwd && previous.HostKey == pin.HostKey {
			_, err = q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
				SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
			})
			return err
		}
		if err := q.DeleteCliBinding(ctx, s.ID); err != nil {
			return err
		}
		if err := q.CreateCliBinding(ctx, sqlc.CreateCliBindingParams{
			SessionID: s.ID, ProviderID: p.ID, ModelID: a.Model.ModelID, Command: p.Command, Runtime: p.Args,
			RunnerID: pin.RunnerID, Cwd: pin.Cwd, HostKey: pin.HostKey,
		}); err != nil {
			return err
		}
		_, err = q.SetCliExternalID(ctx, sqlc.SetCliExternalIDParams{
			SessionID: s.ID, ExternalID: sql.NullString{String: externalID, Valid: externalID != ""},
		})
		return err
	})
}

func (c *Chat) dispatchedCLIReceipt(ctx context.Context, request engine.CLIRequest) (sqlc.CliAttempt, error) {
	conv, err := c.q.RuntimeSession(ctx, sqlc.RuntimeSessionParams{
		RuntimeID: request.Ref.BotID, ExecutionID: sql.NullInt64{Int64: request.Ref.ID, Valid: true},
	})
	if err != nil {
		return sqlc.CliAttempt{}, err
	}
	sub, err := c.q.GetSubmission(ctx, request.RequestID)
	if err != nil {
		return sqlc.CliAttempt{}, err
	}
	if conv.UserID != c.user || sub.UserID != c.user || sub.SessionID != conv.ID || conv.AbortPending != 0 {
		return sqlc.CliAttempt{}, ErrDenied
	}
	receipt, err := c.q.GetCliAttempt(ctx, sub.ID)
	if err == nil && receipt.Unsent != 0 {
		return sqlc.CliAttempt{}, ErrDenied
	}
	return receipt, err
}

// FollowDispatchedCLI reads the outcome of an existing native input.
func (c *Chat) FollowDispatchedCLI(ctx context.Context, conv sqlc.Session, id string) (*engine.Submission, error) {
	if conv.UserID != c.user || !conv.ExecutionID.Valid {
		return nil, engine.ErrNotFound
	}
	runtime, err := c.q.StoredTaskRuntime(ctx, sqlc.StoredTaskRuntimeParams{UserID: conv.UserID, BotID: conv.BotID})
	if err != nil {
		return nil, err
	}
	return c.bots.Submit(ctx, engine.Ref{BotID: runtime, ID: conv.ExecutionID.Int64}, engine.Input{
		RequestID:       id,
		BeforeAdmission: func(context.Context) error { return engine.ErrNotFound },
	})
}

func cliScopeError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return ErrDenied
	}
	return err
}

type cliOutcome struct {
	Answer  string
	Failure string
}
