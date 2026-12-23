package pluginhost

import (
	"context"

	"github.com/vaayne/dex/internal/api"
)

func (s *Service) ReadPluginSource(ctx context.Context, req api.ReadPluginSourceRequestObject) (api.ReadPluginSourceResponseObject, error) {
	file, err := s.ReadSourceFile(ctx, req.Params.Path)
	return api.ReadPluginSource200JSONResponse(file), err
}

func (s *Service) WritePluginSource(ctx context.Context, req api.WritePluginSourceRequestObject) (api.WritePluginSourceResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("source content is required")
	}
	state, err := s.WriteSourceFile(ctx, req.Params.Path, req.Body.Content)
	return api.WritePluginSource200JSONResponse(state), err
}

func (s *Service) WritePluginSources(ctx context.Context, req api.WritePluginSourcesRequestObject) (api.WritePluginSourcesResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("source files are required")
	}
	state, err := s.writeSourceDirectory(ctx, req.Name, req.Body.Files)
	return api.WritePluginSources200JSONResponse(state), err
}

func (s *Service) DeletePluginSource(ctx context.Context, req api.DeletePluginSourceRequestObject) (api.DeletePluginSourceResponseObject, error) {
	state, err := s.DeleteSourceFile(ctx, req.Params.Path)
	return api.DeletePluginSource200JSONResponse(state), err
}

func (s *Service) ApprovePluginDraft(ctx context.Context, req api.ApprovePluginDraftRequestObject) (api.ApprovePluginDraftResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	if req.Body == nil || req.Body.Digest == "" || !pluginName.MatchString(req.Name) {
		return nil, invalid("plugin name and candidate digest are required")
	}
	s.draftMu.Lock()
	defer s.draftMu.Unlock()
	if s.sourceRoot == nil {
		return nil, ErrUnavailable
	}
	state, err := s.reloadDraft(ctx, req.Name, req.Body.Digest, nil)
	return api.ApprovePluginDraft200JSONResponse(state), err
}
