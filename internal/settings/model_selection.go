package settings

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// ModelChoice is a model in the selection catalog. Provider is the first
// member of a group. ResolveModel maps a choice to a real account before save.
type ModelChoice struct {
	engine.ModelInfo
	Runtime string
	Members []string
}

func (s *Service) ModelChoices(ctx context.Context, exclude string) ([]ModelChoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	groups, err := db.ReadProviderGroups(ctx, s.q)
	if err != nil {
		return nil, err
	}
	models, err := s.Models(ctx)
	if err != nil {
		return nil, err
	}
	return modelChoices(groups, models, exclude), nil
}

// ProjectModelChoices merges grouped CLI providers and filters out exclude.
func ProjectModelChoices(groups []db.ProviderGroup, models []engine.ModelInfo, exclude string) []ModelChoice {
	return modelChoices(groups, models, exclude)
}

func modelChoices(groups []db.ProviderGroup, models []engine.ModelInfo, exclude string) []ModelChoice {
	byProvider := make(map[string][]engine.ModelInfo)
	for _, m := range models {
		if m.Provider != exclude {
			byProvider[m.Provider] = append(byProvider[m.Provider], m)
		}
	}
	out := make([]ModelChoice, 0, len(models))
	for _, group := range groups {
		members := slices.DeleteFunc(slices.Clone(group.Members), func(id string) bool { return id == exclude })
		if len(members) < 2 {
			continue
		}
		index := make(map[string]int)
		for _, id := range members {
			for _, m := range byProvider[id] {
				i, found := index[m.ID]
				if !found {
					m.Provider = members[0]
					index[m.ID] = len(out)
					out = append(out, ModelChoice{ModelInfo: m, Runtime: group.Runtime, Members: members})
					continue
				}
				choice := &out[i]
				choice.Reasoning = choice.Reasoning || m.Reasoning
				if slices.Contains(m.Input, ai.ModelInputImage) && !slices.Contains(choice.Input, ai.ModelInputImage) {
					choice.Input = append(slices.Clone(choice.Input), ai.ModelInputImage)
				}
				var levels []ai.ModelThinkingLevel
				for _, level := range thinkingLevels {
					l := ai.ModelThinkingLevel(level)
					if slices.Contains(choice.ThinkingLevels, l) || slices.Contains(m.ThinkingLevels, l) {
						levels = append(levels, l)
					}
				}
				choice.ThinkingLevels = levels
			}
			delete(byProvider, id)
		}
	}
	for _, m := range models {
		if _, ok := byProvider[m.Provider]; ok {
			out = append(out, ModelChoice{ModelInfo: m})
		}
	}
	return out
}

// ResolveModel finds the first configured group member that supports the
// complete selection. Quota and Runner availability are checked on each turn.
func (s *Service) ResolveModel(ctx context.Context, provider, modelID, effort string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	groups, err := db.ReadProviderGroups(ctx, s.q)
	if err != nil {
		return "", err
	}
	members := []string{provider}
	grouped := false
	for _, group := range groups {
		if slices.Contains(group.Members, provider) {
			members, grouped = group.Members, true
			break
		}
	}
	if !grouped {
		if err := s.catalog.ModelReady(provider); err != nil {
			return "", err
		}
	}
	models, err := s.Models(ctx)
	if err != nil {
		return "", err
	}
	var pending error
	for _, id := range members {
		if err := s.catalog.ModelReady(id); err != nil {
			pending = err
			continue
		}
		if slices.ContainsFunc(models, func(m engine.ModelInfo) bool {
			return m.Provider == id && m.ID == modelID &&
				(!grouped || effort == "" || slices.Contains(m.ThinkingLevels, ai.ModelThinkingLevel(effort)))
		}) {
			return id, nil
		}
	}
	if pending != nil {
		return "", pending
	}
	if grouped && effort != "" {
		return "", fmt.Errorf("%w: no model %s/%s with credentials and thinking level %q", ErrInvalid, provider, modelID, effort)
	}
	return "", fmt.Errorf("%w: no model %s/%s with credentials", ErrInvalid, provider, modelID)
}

// ReadAccountProviderGroups returns the account's saved OAR provider groups.
func ReadAccountProviderGroups(ctx context.Context, q *sqlc.Queries, user string) ([]db.ProviderGroup, error) {
	prefs, err := q.GetAccountPreferences(ctx, user)
	if errors.Is(err, sql.ErrNoRows) || prefs.ProviderGroups == "" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var groups []db.ProviderGroup
	if err := json.Unmarshal([]byte(prefs.ProviderGroups), &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

// ResolveModelChoice maps a provider/model/effort choice (which may name an OAR
// provider group) to the first configured member that supports the selection.
func ResolveModelChoice(groups []db.ProviderGroup, models []engine.ModelInfo, provider, modelID, effort string) (string, error) {
	members := []string{provider}
	grouped := false
	for _, group := range groups {
		if slices.Contains(group.Members, provider) {
			members, grouped = group.Members, true
			break
		}
	}
	for _, id := range members {
		if slices.ContainsFunc(models, func(m engine.ModelInfo) bool {
			return m.Provider == id && m.ID == modelID &&
				(!grouped || effort == "" || slices.Contains(m.ThinkingLevels, ai.ModelThinkingLevel(effort)))
		}) {
			return id, nil
		}
	}
	if grouped && effort != "" {
		return "", fmt.Errorf("%w: no model %s/%s with credentials and thinking level %q", ErrInvalid, provider, modelID, effort)
	}
	return "", fmt.Errorf("%w: no model %s/%s with credentials", ErrInvalid, provider, modelID)
}
