package settings

import (
	"context"

	"github.com/vaayne/dex/internal/engine"
)

func (s *Service) OARRuntimes(ctx context.Context, runnerID string) ([]engine.OARRuntime, error) {
	return s.catalog.OARRuntimes(ctx, runnerID)
}

func (s *Service) SetupOAR(ctx context.Context, runnerID, action, runtimeID, line, target string, emit func(engine.OAREvent) error) error {
	return s.catalog.SetupOAR(ctx, runnerID, action, runtimeID, line, target, emit)
}
