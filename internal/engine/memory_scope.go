package engine

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/vault"
)

// MemoryContext comes from the execution's persisted Session, never tool arguments.
type MemoryContext struct {
	ProjectID    string
	PrivateOwner string
	BotReadOnly  bool
}

func (m *memoryRepo) access(ctx context.Context, botID string, id int64) (MemoryContext, error) {
	if m.lookup == nil {
		return MemoryContext{}, nil
	}
	return m.lookup(ctx, Ref{BotID: botID, ID: id})
}

func memoryScopeSchema() map[string]any {
	return map[string]any{"type": "string", "enum": []string{"global", "bot", "project", "global_summary", "bot_summary"}, "description": "Use bot for ordinary notes, project in Projects. Omit for legacy paths. For SUMMARY.md select global_summary (Owner preferences) or bot_summary (this Bot's experience). Share only stable, non-sensitive guidance reusable across Projects. Read first. Projects have read-only access to summaries."}
}

var errMemoryScope = errors.New("memory scope and path must match this session")

type memoryTarget struct {
	owner, rel      string
	global, summary bool
}

func (a MemoryContext) resolve(botID, scope, raw string, search, write bool) (memoryTarget, error) {
	var t memoryTarget
	if write && scope == "bot_summary" && a.BotReadOnly {
		return t, db.ErrCoordinatorReadOnly
	}
	if scope == "global_summary" || scope == "bot_summary" {
		validPath := raw == "SUMMARY.md" || search && raw == ""
		if write && a.ProjectID != "" || !validPath {
			return t, errMemoryScope
		}
		if scope == "global_summary" {
			botID = ""
		}
		return memoryTarget{rel: summaryPath(botID), summary: true}, nil
	}
	t.owner = botID
	if a.ProjectID != "" {
		if scope != "" && scope != "project" {
			return t, errMemoryScope
		}
		t.owner = "project-" + a.ProjectID
	} else if scope != "" && scope != "global" && scope != "bot" {
		return t, errMemoryScope
	}
	raw = strings.TrimSpace(raw)
	if scope != "" {
		if raw == "" && !search || raw != "" && !filepath.IsLocal(raw) || strings.Contains(raw, `\`) || strings.Contains("/"+raw+"/", "/../") {
			return t, errMemoryScope
		}
		clean := path.Clean(raw)
		owner, scoped := memoryAgentOwner(clean)
		if scoped && (scope == "global" || owner != t.owner) {
			return t, errMemoryScope
		}
		raw = clean
		if scope == "bot" && !scoped {
			raw = path.Join("agents", botID, clean)
		}
		t.global = scope == "global"
	}
	rel, err := resolveMemoryRelPath(t.owner, raw, search)
	if err == nil && a.ProjectID != "" && a.PrivateOwner != "" {
		// Validate under the stricter Project rules before selecting the original private directory.
		prefix := "agents/" + t.owner
		if rel != prefix && !strings.HasPrefix(rel, prefix+"/") {
			return memoryTarget{}, errMemoryScope
		}
		t.owner = a.PrivateOwner
		rel = "agents/" + t.owner + strings.TrimPrefix(rel, prefix)
	}
	if _, scoped := memoryAgentOwner(rel); write && scoped && a.BotReadOnly {
		return t, db.ErrCoordinatorReadOnly
	}
	t.rel = rel
	return t, err
}

// This namespace is outside all legacy Bot and Project roots.
func summaryPath(botID string) string {
	if botID == "" {
		return "agents/.project-shared/global.md"
	}
	return "agents/.project-shared/bot-" + botID + ".md"
}

var unsafeSummary = regexp.MustCompile(`(?i)(\[|\]|[/\\]|@|://|\b(?:dex|file|mailto|data):|(?:\b|_)(?:password|passwd|secret|token|api[_ -]?key|authorization|bearer|private key)(?:\b|_)|(?:sk-|gh[pousr]_|github_pat_|AKIA)[a-z0-9_-]+|[a-z0-9_-]{32,}|[[:alnum:]]\.[[:alpha:]]{2,}\b|密码|密钥|令牌)`)

func validateSummary(text string, secrets vault.Snapshot) error {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) || unsafeSummary.MatchString(text) || secrets.ContainsValue(text) {
		return errors.New("shared summaries require plain text without secrets, paths or links")
	}
	return nil
}

// Validate the final text after the edit tool has applied all replacements.
type summaryEnv struct {
	durableenv.ExecutionEnv
	secrets vault.Snapshot
}

func (e summaryEnv) WriteFile(ctx context.Context, p string, data any) error {
	text, ok := data.(string)
	if !ok {
		return errMemoryScope
	}
	if err := validateSummary(text, e.secrets); err != nil {
		return err
	}
	return e.ExecutionEnv.WriteFile(ctx, p, data)
}

func (m *memoryRepo) readSummary(rel string, secrets vault.Snapshot) (string, error) {
	if _, err := confineRegularFile(m.Dir, rel, "memory", false); err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(m.Dir, filepath.FromSlash(rel))) //nolint:gosec // Fixed summary path checked above.
	if err != nil {
		return "", err
	}
	text := string(data)
	if err := validateSummary(text, secrets); err != nil {
		return "", err
	}
	return text, nil
}

func (m *memoryRepo) projectSummaries(botID string, secrets vault.Snapshot) *string {
	var parts []string
	for _, s := range []struct{ label, id string }{{"Bot", botID}, {"Global", ""}} {
		text, err := m.readSummary(summaryPath(s.id), secrets)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			// A render error would restore the previous prompt, including invalid text.
			slog.Warn("skip shared memory summary", "scope", s.label, "bot", botID, "error", err)
			continue
		}
		if text = strings.TrimSpace(text); text != "" {
			const notice = "\n[Truncated to 1 KiB.]"
			if len(text) > 1024 {
				text = cliPrefix(text, 1024-len(notice)) + notice
			}
			parts = append(parts, s.label+" summary (read-only)\n"+text)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return new(strings.Join(parts, "\n\n"))
}
