package settings

import (
	"context"
	"fmt"
	"slices"

	"github.com/Pi-in-Go/PiG/ai"
	"github.com/vaayne/dex/internal/db"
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
	return s.resolveModel(ctx, provider, modelID, effort, false)
}

func (s *Service) CheckDeliveryModel(ctx context.Context, provider, modelID, effort string) error {
	_, err := s.resolveModel(ctx, provider, modelID, effort, true)
	return err
}

func (s *Service) resolveModel(ctx context.Context, provider, modelID, effort string, strict bool) (string, error) {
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
				(!strict && !grouped || effort == "" || slices.Contains(m.ThinkingLevels, ai.ModelThinkingLevel(effort)))
		}) {
			return id, nil
		}
	}
	if pending != nil {
		return "", pending
	}
	if (strict || grouped) && effort != "" {
		return "", fmt.Errorf("%w: no model %s/%s with credentials and thinking level %q", ErrInvalid, provider, modelID, effort)
	}
	return "", fmt.Errorf("%w: no model %s/%s with credentials", ErrInvalid, provider, modelID)
}
