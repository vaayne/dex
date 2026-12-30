package settings

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"uuid"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
)

var errToolUnavailable = fmt.Errorf("%w: tool model unavailable", ErrInvalid)

var toolOperations = map[string][]string{
	"decision":                        {"decision"},
	string(ai.ImageGeneration):        {"image.generate"},
	string(ai.ImageEdit):              {"image.edit"},
	string(ai.ImageGenerationAndEdit): {"image.generate", "image.edit"},
	string(ai.Transcription):          {"audio.transcribe"},
	string(ai.SpeechSynthesis):        {"audio.synthesize"},
}

func slotFor(op string) string {
	switch op {
	case "decision":
		return "decision"
	case "image.generate", "image.edit":
		return "image"
	case "audio.transcribe":
		return "transcription"
	case "audio.synthesize":
		return "synthesis"
	}
	return ""
}

// The directory has no decision capability. Limit choices to routes tested by ai.Decide.
func decisionModel(p ai.ProviderConfig) string {
	switch p.DirectoryID {
	case "openai":
		if p.API == ai.APIOpenAICompletions || p.API == ai.APIOpenAIResponses {
			return "gpt-6-luna"
		}
	case "google":
		if p.API == ai.APIGoogleGenerativeAI {
			return "gemini-decision-2"
		}
	case "typesafe":
		if p.API == ai.APIOpenAICompletions {
			return "jev-latest"
		}
	}
	return ""
}

func (s *Service) toolChoices(row sqlc.Provider) (ai.ProviderConfig, map[string]string) {
	c := decodeConnection(row.Connection)
	p := ai.ProviderConfig{ID: row.ID, API: ai.API(row.Api), DirectoryID: row.DirectoryID, BaseURL: row.BaseUrl, APIKey: row.ApiKey, APIMode: c.APIMode, Connection: c.ProviderConnection, SessionToken: row.SessionToken}
	u, err := url.Parse(p.BaseURL)
	if row.LegacyRoute != "" || p.DirectoryID == "" || err != nil || ai.ValidateBaseURL(p.BaseURL) != nil || p.ValidateCredentials() != nil ||
		(u.Scheme != "https" && !slices.Contains([]string{"localhost", "127.0.0.1", "::1"}, u.Hostname())) {
		return ai.ProviderConfig{}, nil
	}
	choices := map[string]string{}
	if p.SupportsSpeech() {
		for id, cfg := range s.catalog.MediaModels(p.DirectoryID) {
			choices[id] = string(cfg.Operation)
		}
	}
	if id := decisionModel(p); id != "" {
		choices[id] = "decision"
	}
	return p, choices
}

var toolSlots = []string{"decision", "image", "transcription", "synthesis"}

func (s *Service) ToolModels(ctx context.Context, botID string) ([]api.ToolModel, error) {
	if botID == "" {
		return nil, ErrInvalid
	}
	return s.toolModels(ctx, botID)
}

func (s *Service) GlobalToolModels(ctx context.Context) ([]api.ToolModel, error) {
	return s.toolModels(ctx, "")
}

func (s *Service) toolModels(ctx context.Context, botID string) ([]api.ToolModel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if botID != "" {
		ok, err := s.q.BotExists(ctx, botID)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, ErrInvalid
		}
	}
	saved, err := s.q.ListToolModels(ctx, botID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := []api.ToolModel{}
	available := map[string]map[string]string{}
	for _, row := range rows {
		_, choices := s.toolChoices(row)
		available[row.ID] = choices
		for _, id := range slices.Sorted(maps.Keys(choices)) {
			ops := toolOperations[choices[id]]
			if len(ops) == 0 {
				continue
			}
			out = append(out, api.ToolModel{Slot: slotFor(ops[0]), Provider: row.ID, ModelId: id, Operations: ops})
		}
	}
	for _, b := range saved {
		if b.Provider == "" {
			continue
		}
		selected := api.ToolModel{Slot: b.Slot, Provider: b.Provider, ModelId: b.ModelID, Selected: true, Operations: []string{}}
		i := slices.IndexFunc(out, func(m api.ToolModel) bool {
			return m.Slot == b.Slot && m.Provider == b.Provider && m.ModelId == b.ModelID
		})
		if i < 0 {
			out = append(out, selected)
			continue
		}
		selected.Operations = allowedOps(b.Capability, available[b.Provider][b.ModelID])
		out[i] = selected
	}
	if botID != "" {
		global, err := s.q.ListToolModels(ctx, "")
		if err != nil {
			return nil, err
		}
		for _, slot := range toolSlots {
			inherit := api.ToolModel{Slot: slot, Inherited: true, Operations: []string{}, Selected: !slices.ContainsFunc(saved, func(b sqlc.BotToolModel) bool { return b.Slot == slot && b.Capability != "inherit" })}
			for _, g := range global {
				if g.Slot == slot && g.Provider != "" {
					inherit.Provider, inherit.ModelId = g.Provider, g.ModelID
					if ops := allowedOps(g.Capability, available[g.Provider][g.ModelID]); len(ops) > 0 {
						inherit.Operations = ops
					}
				}
			}
			out = append(out, inherit)
		}
	}
	return out, nil
}

func allowedOps(saved, current string) []string {
	return slices.DeleteFunc(slices.Clone(toolOperations[current]), func(op string) bool { return !slices.Contains(toolOperations[saved], op) })
}

func (s *Service) SetToolModel(ctx context.Context, botID, slot, provider, model string) error {
	if botID == "" {
		return ErrInvalid
	}
	return s.setToolModel(ctx, botID, slot, provider, model, false)
}

func (s *Service) SetGlobalToolModel(ctx context.Context, slot, provider, model string) error {
	return s.setToolModel(ctx, "", slot, provider, model, false)
}

func (s *Service) InheritToolModel(ctx context.Context, botID, slot string) error {
	if botID == "" {
		return ErrInvalid
	}
	return s.setToolModel(ctx, botID, slot, "", "", true)
}

func (s *Service) setToolModel(ctx context.Context, botID, slot, provider, model string, inherit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !slices.Contains(toolSlots, slot) {
		return ErrInvalid
	}
	affected := []string{botID}
	if botID != "" {
		ok, err := s.q.BotExists(ctx, botID)
		if err != nil {
			return err
		}
		if !ok {
			return ErrInvalid
		}
	} else {
		var err error
		affected, err = s.q.ListInheritingBots(ctx, slot)
		if err != nil {
			return err
		}
	}
	capability := "off"
	if inherit {
		capability = "inherit"
	} else if provider != "" || model != "" {
		row, err := s.q.GetProvider(ctx, provider)
		if errors.Is(err, sql.ErrNoRows) {
			return errToolUnavailable
		}
		if err != nil {
			return err
		}
		_, choices := s.toolChoices(row)
		capability = choices[model]
		ops := toolOperations[capability]
		if model == "" || len(ops) == 0 || slotFor(ops[0]) != slot {
			return errToolUnavailable
		}
	}
	err := s.q.SetToolModel(ctx, sqlc.SetToolModelParams{BotID: botID, Slot: slot, Provider: provider, ModelID: model, Capability: capability, Revision: uuid.NewV7().String()})
	if err == nil {
		for _, id := range affected {
			s.markToolModelsStale(id)
		}
		s.Changes.Publish(change.TopicSettings)
	}
	return err
}

// Open harnesses pin the revision at registration. Reload when the Bot is idle.
func (s *Service) markToolModelsStale(botID string) {
	if s.bots != nil {
		s.bots.MarkStale(botID, "tool models changed")
	}
}

func (s *Service) binding(ctx context.Context, botID, operation string) (sqlc.BotToolModel, ai.ProviderConfig, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot := slotFor(operation)
	ok, err := s.q.BotExists(ctx, botID)
	if botID == "" || slot == "" || err != nil || !ok {
		return sqlc.BotToolModel{}, ai.ProviderConfig{}, errToolUnavailable
	}
	b, err := s.q.GetToolModel(ctx, sqlc.GetToolModelParams{BotID: botID, Slot: slot})
	if errors.Is(err, sql.ErrNoRows) || (err == nil && b.Capability == "inherit") {
		localRevision := b.Revision
		b, err = s.q.GetToolModel(ctx, sqlc.GetToolModelParams{BotID: "", Slot: slot})
		if err == nil && b.Revision != "" {
			b.Revision = "global/" + botID + "/" + localRevision + "/" + b.Revision
		}
	}
	if err != nil || b.Revision == "" || b.Provider == "" || b.ModelID == "" {
		return sqlc.BotToolModel{}, ai.ProviderConfig{}, errToolUnavailable
	}
	row, err := s.q.GetProvider(ctx, b.Provider)
	if err != nil {
		return sqlc.BotToolModel{}, ai.ProviderConfig{}, errToolUnavailable
	}
	p, choices := s.toolChoices(row)
	if !slices.Contains(allowedOps(b.Capability, choices[b.ModelID]), operation) {
		return sqlc.BotToolModel{}, ai.ProviderConfig{}, errToolUnavailable
	}
	p.Models = []string{b.ModelID}
	if operation != "decision" {
		op := map[string]ai.Operation{"image.generate": ai.ImageGeneration, "image.edit": ai.ImageEdit, "audio.transcribe": ai.Transcription, "audio.synthesize": ai.SpeechSynthesis}[operation]
		p.ModelConfigs = map[string]ai.ModelConfig{b.ModelID: {Operation: op}}
	}
	return b, p, nil
}

func (s *Service) ResolveToolModel(ctx context.Context, botID, operation string) (string, string, string, error) {
	b, _, err := s.binding(ctx, botID, operation)
	return b.Provider, b.ModelID, b.Revision, err
}

func (s *Service) ToolProvider(ctx context.Context, botID, operation, revision string) (ai.ProviderConfig, error) {
	b, p, err := s.binding(ctx, botID, operation)
	if err != nil || revision == "" || b.Revision != revision {
		return ai.ProviderConfig{}, errToolUnavailable
	}
	if strings.HasPrefix(p.APIKey, "op://") {
		if s.bots == nil {
			return ai.ProviderConfig{}, errToolUnavailable
		}
		p.APIKey, err = s.bots.ResolveProviderAPIKey(ctx, p.APIKey)
		if err != nil || p.APIKey == "" {
			return ai.ProviderConfig{}, errToolUnavailable
		}
		if _, _, v, e := s.ResolveToolModel(ctx, botID, operation); e != nil || v != revision {
			return ai.ProviderConfig{}, errToolUnavailable
		}
	}
	return p, nil
}
