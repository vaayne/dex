package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/vault"
)

// SummaryChange is the server's proposal. No tool accepts it as input.
type SummaryChange struct {
	Scope string `json:"scope"`
	Base  string `json:"base"`
	Text  string `json:"text"`
}

// Reuse the edit tool against a pinned snapshot. No directory or file is
// created while computing the exact replacement for the Owner to review.
type summaryEnv struct {
	env.ExecutionEnv
	original string
	secrets  vault.Snapshot
	result   *string
}

func (*summaryEnv) CreateDir(context.Context, string, *env.CreateDirOptions) error { return nil }

func (e *summaryEnv) ReadTextFile(context.Context, string) (string, error) {
	return e.original, nil
}

func (e *summaryEnv) WriteFile(_ context.Context, _ string, data any) error {
	text, ok := data.(string)
	if !ok {
		return errMemoryScope
	}
	if err := validateSummary(text, e.secrets); err != nil {
		return err
	}
	e.result = &text
	return nil
}

func (m *memoryRepo) summaryVersion(rel string) (string, string, error) {
	if _, err := confineRegularFile(m.Dir, rel, "memory", true); err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(filepath.Join(m.Dir, filepath.FromSlash(rel))) //nolint:gosec // Fixed summary path checked above.
	if errors.Is(err, os.ErrNotExist) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	// A missing file and a published empty file have different versions.
	return string(data), fmt.Sprintf("%x", sha256.Sum256(data)), nil
}

func (m *memoryRepo) proposeSummary(ctx context.Context, api durable.ToolExecutionAPI, base *durable.ToolRegistration, files env.ExecutionEnv, args map[string]any, botID, scope, rel string, secrets vault.Snapshot) (durable.ToolExecutionResult, error) {
	var result durable.ToolExecutionResult
	original, version, err := m.summaryVersion(rel)
	if err != nil {
		return result, err
	}
	if base.Name == "edit" {
		if version == "" {
			return result, os.ErrNotExist
		}
		if err := validateSummary(original, secrets); err != nil {
			return result, err
		}
	}
	stage := &summaryEnv{ExecutionEnv: files, original: original, secrets: secrets}
	if _, err := base.Execute(ctx, args, memoryToolAPI{ToolExecutionAPI: api, env: stage}); err != nil {
		return result, err
	}
	if stage.result == nil || m.requestSummary == nil {
		return result, errors.New("shared memory requires Owner approval")
	}
	var call TaskContext
	if cli, ok := api.(cliFileToolAPI); ok {
		call = cli.source
		if call.inScript {
			return result, errors.New("use call_tool directly for Owner approval")
		}
	} else {
		call, err = turnEndingCall(ctx, api, botID, "memory_"+base.Name)
		if err != nil {
			return result, err
		}
	}
	if call.BotID != botID || call.ConversationID != int64(api.ConversationID()) || call.Key == "" || call.SourceRequestID == "" {
		return result, errMemoryScope
	}
	message, err := m.requestSummary(ctx, call, SummaryChange{Scope: scope, Base: version, Text: *stage.result})
	if err != nil {
		return result, err
	}
	result.Output = []ai.ToolResultMessageContent{ai.TextContent{Text: message}}
	result.Control = &durable.ToolControl{Terminate: true}
	return result, nil
}

func (a *Bots) CheckSummary(ctx context.Context, botID, text string) error {
	snapshot, err := a.vault.Load(ctx, botID)
	if err != nil {
		return err
	}
	return validateSummary(text, snapshot)
}

// PublishSummary runs only for the answer that consumed the approval. Serialize
// the version check and rename with other publications and Bot removal.
func (a *Bots) PublishSummary(ctx context.Context, ref Ref, change SummaryChange, expires time.Time) error {
	m := a.memory
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lookup == nil || !botIDPattern.MatchString(ref.BotID) {
		return errMemoryScope
	}
	access, err := m.lookup(ctx, ref)
	if err != nil {
		return err
	}
	target, err := access.resolve(ref.BotID, change.Scope, "SUMMARY.md", false, true)
	if err != nil || !target.summary {
		return errMemoryScope
	}
	if err := a.CheckSummary(ctx, ref.BotID, change.Text); err != nil {
		return err
	}
	_, version, err := m.summaryVersion(target.rel)
	if err != nil {
		return err
	}
	if version != change.Base {
		return errors.New("shared summary changed")
	}
	if !time.Now().Before(expires) {
		return errors.New("shared memory approval expired")
	}
	root, err := os.OpenRoot(m.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	name := filepath.FromSlash(target.rel)
	if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
		return err
	}
	tmp := name + "." + uuid.NewV4().String()
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = file.WriteString(change.Text)
	if err := errors.Join(err, file.Close(), ctx.Err()); err != nil {
		return err
	}
	return root.Rename(tmp, name)
}
