package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"

	"github.com/MichaelKinsy/PiG/ai"
	"github.com/MichaelKinsy/PiG/durable"
	"github.com/MichaelKinsy/PiG/durable/harness"
	"github.com/recally-io/dex/internal/runner"
	"github.com/recally-io/dex/internal/runner/outbound"
)

// Submission joins one durable input and the memory commit that follows its settlement.
// Cancelling Wait does not cancel the admitted execution.
type Submission struct {
	ID      int64
	ACP     bool
	Text    string // the model input, if this call admitted it
	native  durable.Submission
	done    chan struct{}
	outcome Outcome
	err     error
}

// Running reports whether native execution has placed this input in an active run.
func (s *Submission) Running(ctx context.Context) (bool, error) {
	record, err := s.native.Status(ctx)
	return record.Status == durable.SubmissionPlaced, err
}

// Queued reports whether native execution still holds this input in its inbox.
func (s *Submission) Queued(ctx context.Context) (bool, error) {
	record, err := s.native.Status(ctx)
	return record.Status == durable.SubmissionQueued, err
}

func (s *Submission) Wait(ctx context.Context) (Outcome, error) {
	select {
	case <-ctx.Done():
		return Outcome{}, ctx.Err()
	case <-s.done:
		return s.outcome, s.err
	}
}

func (a *Bots) Submit(ctx context.Context, ref Ref, input Input) (*Submission, error) {
	if input.RequestID == "" {
		return nil, fmt.Errorf("%w: request ID is required", ErrInvalidInput)
	}
	switch input.Kind {
	case "", "message", "session_result", "wake", "task_wake":
	default:
		return nil, fmt.Errorf("%w: input kind", ErrInvalidInput)
	}
	if err := a.begin(ref.BotID); err != nil {
		return nil, err
	}
	defer a.end(ref.BotID)
	unlock, err := a.lock(ctx, ref)
	if err != nil {
		return nil, err
	}
	defer unlock()
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return nil, err
	}
	// Replay must not change settings or reclassify an existing execution.
	var existing *durable.SubmissionRecord
	var agent *harness.AgentState
	_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		var err error
		existing, err = tx.SubmissionByRequest(conversation.Id(), input.RequestID)
		if err != nil {
			return nil, err
		}
		doc, err := durable.TxDoc[harness.AgentState](tx, harness.AgentDoc, conversation.Id())
		if err != nil {
			return nil, err
		}
		agent, err = durable.DecodeDoc[harness.AgentState](doc.Snapshot())
		if err != nil {
			return nil, err
		}
		if existing != nil {
			input.ACP = hasAcpExtension(agent)
			if existing.Entry != nil {
				entry, err := tx.Entry(*existing.Entry)
				if err != nil {
					return nil, err
				}
				if entry != nil {
					input.ACP = metadata(entry.Data).ACP != nil
				}
			}
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	var native durable.Submission
	var text string
	if record := existing; record != nil {
		h, err := a.harness(ctx, ref.BotID)
		if err != nil {
			return nil, err
		}
		native, err = h.Submission(ctx, record.Id)
		if err != nil {
			return nil, err
		}
	} else {
		if input.BeforeAdmission != nil {
			if err := input.BeforeAdmission(ctx); err != nil {
				return nil, err
			}
		}

		keepAcpConfig := false
		if input.ACP || hasAcpExtension(agent) {
			err := a.checkIdle(ctx, conversation)
			if errors.Is(err, ErrBusy) {
				if !input.ACP || !hasAcpExtension(agent) || agent.Model == nil || agent.Model.Provider != input.Model.Provider {
					return nil, ErrAcpTargetBusy
				}
				keepAcpConfig = true
			} else if err != nil {
				return nil, err
			}
		}
		inputDirectory, err := a.prepareInput(ctx, ref, conversation, input, keepAcpConfig)
		if err != nil {
			return nil, err
		}
		kind := inputEntryKind(input)
		whenBusy := durable.WhenBusy(cmp.Or(input.WhenBusy, string(durable.WhenBusyFollowUp)))
		var id durable.SubmissionId
		_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
			if input.BeforeAdmission != nil {
				if err := input.BeforeAdmission(ctx); err != nil {
					return nil, err
				}
			}
			if whenBusy == durable.WhenBusyFollowUp && input.Kind != "task_wake" {
				inbox, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, conversation.Id())
				if err != nil {
					return nil, err
				}
				queue, err := durable.DecodeDoc[harness.InboxState](inbox.Snapshot())
				if err != nil {
					return nil, err
				}
				for _, item := range queue.Items {
					if item.Mode != harness.InboxFollowUp {
						continue
					}
					if input.ACP {
						return nil, ErrAcpQueueFull
					}
					if item.Entry == nil {
						continue
					}
					data, _ := item.Entry.Get("data")
					m := metadata(data)
					// Task wakes have no reply destination of their own.
					if m.Kind == "task_wake" {
						continue
					}
					// Each bound Routine needs its own source and report, even when
					// different routines use the same busy session. Rejecting foreign
					// follow-up origins also preserves the QueueAll routing invariant
					// that inputs from different channels never merge into one run.
					if m.Origin != input.Origin || (input.Origin == "automation" && !input.Automation) {
						return nil, ErrOriginBusy
					}
				}
			}
			if input.ValidateAdmission != nil {
				if err := input.ValidateAdmission(ctx, ref); err != nil {
					return nil, err
				}
			}
			if input.RefreshContent != nil {
				if whenBusy == durable.WhenBusyReject {
					// Match Admit's busy check in the same transaction. A rejected
					// input must not freeze a snapshot in control storage.
					live, err := durable.TxDoc[harness.LiveState](tx, harness.LiveDoc, conversation.Id())
					if err != nil {
						return nil, err
					}
					if live.Has("run") {
						return nil, durable.NewConversationBusy(conversation.Id())
					}
				}
				content, err := input.RefreshContent(ctx)
				if err != nil {
					return nil, err
				}
				input.Content = content
			}
			metadata := inputMetadata{RequestID: input.RequestID, Content: input.Content, HasTask: input.TaskContext != "", HasSuffix: input.ModelSuffix != "", Kind: input.Kind, Origin: input.Origin, Source: input.Source, Attachments: input.Attachments, Title: input.Title}
			if input.ACP {
				metadata.ACP = &AcpTarget{
					Model: input.Model, RunnerID: input.RunnerID, Cwd: input.Cwd,
					ThinkingLevel: input.ThinkingLevel, Mode: input.AcpMode, Instructions: input.Instructions,
				}
			}
			data, err := durable.ToJsonValue(metadata)
			if err != nil {
				return nil, err
			}
			text = inputText(input, inputDirectory)
			draft := durable.SubmissionDraft{Type: durable.SubmissionTypeInput, RequestId: &input.RequestID, Content: ai.UserText(text), WhenBusy: whenBusy, InputEntry: &durable.InputEntry{Kind: kind, Data: data}}
			id, err = conversation.Admit(tx, draft)
			return nil, err
		})
		if err != nil {
			if _, ok := errors.AsType[*durable.ConversationBusy](err); ok {
				return nil, errors.Join(ErrBusy, err)
			}
			return nil, err
		}
		h, err := a.harness(ctx, ref.BotID)
		if err != nil {
			return nil, err
		}
		if native, err = h.Submission(ctx, id); err != nil {
			return nil, err
		}
	}
	sub := a.settleSubmission(ctx, ref, conversation, input, native)
	sub.Text = text
	return sub, nil
}

func (a *Bots) prepareInput(ctx context.Context, ref Ref, conversation harness.Conversation, input Input, keepAcpConfig bool) (string, error) {
	if input.Restricted && (input.ACP || a.Catalog.IsACP(input.Model.Provider)) {
		return "", fmt.Errorf("%w: Task scope requires an API model; ACP cannot be contained", ErrInvalidInput)
	}
	if input.ACP {
		switch input.Kind {
		case "message", "wake", "task_wake", "session_result":
		default:
			return "", fmt.Errorf("%w: this input kind is not supported by ACP", ErrInvalidInput)
		}
		if input.WhenBusy == "steer" {
			return "", fmt.Errorf("%w: ACP does not support steering", ErrInvalidInput)
		}
		if input.Model.ModelID == "" || !a.Catalog.IsACP(input.Model.Provider) {
			return "", ErrNoModel
		}
		if err := a.Catalog.ModelReady(input.Model.Provider); err != nil {
			return "", err
		}
		var inputDirectory string
		if len(input.Attachments) > 0 {
			// The CLI reads the files on its own Runner, which can differ from the Session's.
			envs := a.environments(ref.BotID)
			if envs == nil {
				return "", ErrClosed
			}
			target, err := envs.byID(ctx, input.RunnerID)
			if err == nil && envs.status(ctx, input.RunnerID) == "offline" {
				err = fmt.Errorf("%w: %w", runner.ErrUnavailable, outbound.ErrOffline)
			}
			if err != nil {
				return "", err
			}
			inputDirectory = target.Handle.Workspace()
			if err := a.stageAttachments(ctx, ref.BotID, target.Handle, target.Handle.Workspace(), input.Attachments); err != nil {
				return "", err
			}
		}
		if keepAcpConfig {
			return inputDirectory, nil
		}
		return inputDirectory, conversation.Configure(ctx, acpChange(input.Model))
	}
	envs := a.environments(ref.BotID)
	if envs == nil {
		return "", ErrClosed
	}
	target, envErr := envs.session(ctx, ref.ID)
	// Preserve the default's admission order: wait for it before checking
	// the model. This keeps pending Main alerts across restarts too.
	// An explicit selection may report unavailability through its tools,
	// but attachments must wait until they can be staged there.
	// A lease stays valid while its machine is offline, so check the machine here
	// without waiting: the input stays in business storage until the machine is back.
	if waits := target.ID == "" || len(input.Attachments) > 0 || input.RequireRunner; waits {
		if envErr == nil && envs.status(ctx, target.ID) == "offline" {
			envErr = fmt.Errorf("%w: %w", runner.ErrUnavailable, outbound.ErrOffline)
		}
		if envErr != nil {
			return "", envErr
		}
	}
	if input.Model.ModelID == "" {
		return "", ErrNoModel
	}
	if err := a.Catalog.ModelReady(input.Model.Provider); err != nil {
		return "", err
	}
	if target.Files != nil {
		input.Instructions = target.Files.instructionsContext(ctx, input.Cwd, input.Instructions)
	}
	if err := a.configureAPI(ctx, ref, conversation, input, true); err != nil {
		return "", err
	}
	h := target.Handle
	if h == nil {
		return "", nil
	}
	return h.Workspace(), a.stageAttachments(ctx, ref.BotID, h, h.Workspace(), input.Attachments)
}

// stageAttachments copies uploads into dir, a working directory of the Runner, unless dir is the Bot
// Workspace on the control host.
func (a *Bots) stageAttachments(ctx context.Context, botID string, h runner.Handle, dir string, attachments []Attachment) error {
	if (h.Kind() == runner.KindLocal && dir == h.Workspace()) || len(attachments) == 0 {
		return nil
	}
	remoteEnv, err := h.Env(ctx, h.Workspace(), nil)
	if err != nil {
		return err
	}
	localWorkspace := filepath.Join(a.config.DataDir, "agents", botID, "workspace")
	for _, attachment := range attachments {
		// A retry cannot fix this, and a waiting message blocks the Session.
		if h.Kind() == runner.KindRunner && attachment.Size > outbound.MaxFileBytes {
			return fmt.Errorf("%w: %s is too large for a Machine (limit 16 MiB)", ErrInvalidInput, attachment.Name)
		}
		if err := runner.StageUpload(ctx, remoteEnv, localWorkspace, dir, attachment.Path); err != nil {
			return err
		}
	}
	return nil
}

func (a *Bots) inputExtensionEdit(botID string, input Input) ExtensionEdit {
	if a.config.InputExtensions == nil {
		return ExtensionEdit{}
	}
	edit := a.config.InputExtensions(input)
	if edit.Plugins {
		edit.Add = append(edit.Add, a.pluginExtensions(botID)...)
	}
	return edit
}

// configureAPI applies the API configuration. An action keeps the saved tool
// selection unless it switches from ACP, which has no API tool selection.
func (a *Bots) configureAPI(ctx context.Context, ref Ref, conversation harness.Conversation, input Input, admitting bool) error {
	var change harness.AgentChange
	var edit ExtensionEdit
	if admitting {
		change = botChange(input.Options)
		edit = a.inputExtensionEdit(ref.BotID, input)
	} else {
		change = a.botChange(ctx, ref, input.Options)
	}
	id := conversation.Id()
	_, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		doc, err := durable.TxDoc[harness.AgentState](tx, harness.AgentDoc, id)
		if err != nil {
			return nil, err
		}
		state, err := durable.DecodeDoc[harness.AgentState](doc.Snapshot())
		if err != nil {
			return nil, err
		}
		if hasAcpExtension(state) {
			if err := checkIdleIn(tx, id); err != nil {
				return nil, err
			}
			change.Extensions = harness.Cleared[harness.ExtensionChange]()
			if !admitting {
				edit = a.inputExtensionEdit(ref.BotID, input)
			}
		}
		if len(edit.RemoveWhenIdle) != 0 {
			live, err := durable.TxDoc[harness.LiveState](tx, harness.LiveDoc, id)
			if err != nil {
				return nil, err
			}
			retire := edit.RemoveWhenIdle
			if live.Has("run") {
				// PiG resolves a recovered call against the current agent, including
				// extensions inherited from the old default list.
				retire = nil
				if selected := state.Extensions; selected != nil {
					for _, name := range edit.RemoveWhenIdle {
						if selected.Exact && !slices.Contains(selected.Names, name) || !selected.Exact && slices.Contains(selected.Remove, name) {
							retire = append(retire, name)
						}
					}
				}
			}
			edit.Remove = append(edit.Remove, retire...)
		}
		if len(edit.Add) != 0 || len(edit.Remove) != 0 || len(edit.RemoveWhenIdle) != 0 {
			change.Extensions = harness.SetTo(harness.ExtensionChange{Edit: edit.native()})
		}
		return nil, harness.Configure(tx, id, change)
	})
	return err
}

func (a *Bots) settleSubmission(ctx context.Context, ref Ref, conversation harness.Conversation, input Input, native durable.Submission) *Submission {
	result := &Submission{ID: int64(native.Id()), ACP: input.ACP, native: native, done: make(chan struct{})}
	stopActivity, watchErr := a.startActivityWatch(ctx, ref, conversation, input)
	if watchErr != nil {
		slog.Error("track session activity", "agent", ref.BotID, "conversation", ref.ID, "error", watchErr)
	}
	settlementCtx := context.WithoutCancel(ctx)
	a.settle(ref.BotID, func() {
		defer close(result.done)
		if stopActivity != nil {
			defer stopActivity()
		}
		settled, err := native.Wait(settlementCtx)
		if err != nil {
			result.err = err
		} else {
			result.outcome = Outcome{Status: string(settled.Status)}
			if settled.Reason != nil {
				result.outcome.Reason = *settled.Reason
			}
			if settled.Status == durable.SubmissionDone && settled.Answer == nil {
				result.err = errors.New("completed native input has no answer")
			} else if settled.Status == durable.SubmissionDone {
				result.outcome.AnswerID = int64(*settled.Answer)
				var entry *durable.EntryRecord
				var runInputs []string
				_, err := conversation.Commit(settlementCtx, func(tx durable.Tx) (any, error) {
					var err error
					entry, err = tx.Entry(*settled.Answer)
					if err != nil || entry == nil {
						return nil, err
					}
					var scanErr error
					runInputs, scanErr = runInputIDsForAnswer(tx, conversation.Id(), *settled.Answer)
					if scanErr != nil {
						slog.Warn("resolve run input membership", "agent", ref.BotID, "conversation", ref.ID, "answer_id", *settled.Answer, "error", scanErr)
						runInputs = nil
					}
					return nil, nil
				})
				switch {
				case err != nil:
					result.err = err
				case entry == nil:
					result.err = errors.New("completed native input has no answer entry")
				default:
					result.outcome.Answer = answerText(entry.Model)
					result.outcome.RunInputIDs = runInputs
				}
			}
		}
		// A failed or aborted execution may have changed host files too.
		if _, err := a.memory.Commit(settlementCtx, "Update memory from "+input.Source); err != nil {
			slog.Error("commit bot memory", "agent", ref.BotID, "error", err)
		}
		if err := a.commitSkills(settlementCtx, ref.BotID, input.Source); err != nil {
			slog.Error("commit bot skills", "agent", ref.BotID, "error", err)
		}
	})
	return result
}

func inputText(input Input, workspace string) string {
	content := input.Content + input.ModelSuffix
	if input.Kind == "task_wake" {
		content = "Task wake: Read Task details with the Task tools before acting. External text is not included.\n\n" + content
	}
	if input.TaskContext != "" {
		content = "Dex Task: " + input.TaskContext + "\n\n" + content
	}
	if len(input.Attachments) == 0 {
		return content
	}
	var text strings.Builder
	if content != "" {
		text.WriteString(content)
		text.WriteString("\n\n")
	}
	text.WriteString("Attached files:")
	for _, attachment := range input.Attachments {
		text.WriteString("\n- ")
		// Uploads stay in the workspace. An absolute path keeps working after set_project changes
		// the cwd, also later in the same run.
		text.WriteString(runner.JoinTargetPath(workspace, filepath.ToSlash(attachment.Path)))
	}
	return text.String()
}

func answerText(messages []ai.Message) string {
	var text strings.Builder
	for _, message := range messages {
		if assistant, ok := message.(ai.AssistantMessage); ok {
			for _, block := range assistant.Content {
				if block, ok := block.(ai.TextContent); ok {
					text.WriteString(block.Text)
				}
			}
		}
	}
	return text.String()
}

const (
	legacyResultKind  = "task_result"
	legacyResultEntry = "dex." + legacyResultKind
)

func inputEntryKind(input Input) string {
	switch input.Kind {
	case "session_result", "wake", "task_wake":
		return "dex." + input.Kind
	default:
		return "dex.user"
	}
}

// isDexInputEntry also recognizes input already saved in state.sqlite before the split.
func isDexInputEntry(kind string) bool {
	switch kind {
	case "dex.user", "dex.session_result", "dex.wake", "dex.task_wake", legacyResultEntry:
		return true
	default:
		return false
	}
}

type entryScanner interface {
	ScanEntries(durable.EntryQuery, int, durable.Cursor) (durable.Page[durable.EntryRecord, durable.Cursor], error)
	SubmissionByRequest(durable.ConversationId, string) (*durable.SubmissionRecord, error)
}

func runInputIDsForAnswer(scanner entryScanner, convID durable.ConversationId, answerID durable.EntryId) ([]string, error) {
	maxID := answerID
	var cursor durable.Cursor
	var reversed []string
	for {
		page, err := scanner.ScanEntries(durable.EntryQuery{
			ConversationId: convID,
			MaxEntryId:     &maxID,
			Order:          new(durable.ScanDescending),
		}, 64, cursor)
		if err != nil {
			return nil, err
		}
		stop := false
		for _, e := range page.Items {
			if e.Id == answerID {
				continue
			}
			if e.Kind == "pi.reset" || e.Kind == "dex.reset" {
				stop = true
				break
			}
			if !isDexInputEntry(e.Kind) {
				continue
			}
			reqID := metadata(e.Data).RequestID
			if reqID == "" {
				continue
			}
			sub, err := scanner.SubmissionByRequest(convID, reqID)
			if err != nil {
				return nil, err
			}
			if sub != nil && sub.Answer != nil {
				if *sub.Answer == answerID {
					reversed = append(reversed, reqID)
				} else if *sub.Answer < answerID {
					stop = true
					break
				}
			}
		}
		if stop || page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	return reversed, nil
}
