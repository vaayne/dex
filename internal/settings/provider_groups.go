package settings

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"slices"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db"
)

func (s *Service) SetProviderGroups(ctx context.Context, groups []db.ProviderGroup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.q.ListProviders(ctx)
	if err != nil {
		return err
	}
	runtimeOf := make(map[string]string, len(rows))
	for _, p := range rows {
		if p.Api == "oar" {
			runtimeOf[p.ID] = p.Args
		}
	}
	if err := ValidateProviderGroups(groups, runtimeOf); err != nil {
		return err
	}
	raw, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	if err := s.q.SetProviderGroups(ctx, string(raw)); err != nil {
		return err
	}
	s.Changes.Publish(change.TopicSettings)
	return nil
}

// ValidateProviderGroups checks membership against the caller's OAR providers.
func ValidateProviderGroups(groups []db.ProviderGroup, runtimeOf map[string]string) error {
	runtimes, members := map[string]bool{}, map[string]bool{}
	for i := range groups {
		group := &groups[i]
		if group.Threshold < 1 || group.Threshold > 100 {
			return fmt.Errorf("%w: quota threshold must be between 1 and 100", ErrInvalid)
		}
		if group.Runtime == "" || runtimes[group.Runtime] || len(group.Members) < 2 {
			return fmt.Errorf("%w: each runtime can have one group with at least two providers", ErrInvalid)
		}
		runtimes[group.Runtime] = true
		for _, id := range group.Members {
			if members[id] || runtimeOf[id] != group.Runtime {
				return fmt.Errorf("%w: provider %q must occur once and use runtime %q", ErrInvalid, id, group.Runtime)
			}
			members[id] = true
		}
	}
	return nil
}

// Delete the provider and its membership together, so reusing an ID cannot
// silently add the new provider to a group.
func (s *Service) deleteProvider(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := q.DeleteProvider(ctx, id); err != nil {
		return err
	}
	groups, err := db.ReadProviderGroups(ctx, q)
	if err != nil {
		return err
	}
	changed := false
	for i := range groups {
		group := &groups[i]
		if index := slices.Index(group.Members, id); index >= 0 {
			group.Members = slices.Delete(group.Members, index, index+1)
			changed = true
		}
	}
	if changed {
		groups = slices.DeleteFunc(groups, func(group db.ProviderGroup) bool { return len(group.Members) < 2 })
		raw, err := json.Marshal(groups)
		if err != nil {
			return err
		}
		if err := q.SetProviderGroups(ctx, string(raw)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
