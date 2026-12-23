package pluginhost

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

var errPluginArtifactDenied = errors.New("plugin Artifact write is unavailable or unauthorized")

type artifactCall struct {
	botID string
	check func(context.Context) error
}

type artifactRequest struct {
	Title, Filename, ContentType, ArtifactID string
	Content, ContentBase64                   *string
}

// ConfigureArtifacts runs during app startup before the host accepts calls.
func (s *Service) ConfigureArtifacts(store *artifact.Service) { s.artifacts = store }

func artifactContext(ctx context.Context, call artifactCall) context.Context {
	info, _ := ctx.Value(callContextKey{}).(callInfo)
	info.artifact = call
	return context.WithValue(ctx, callContextKey{}, info)
}

func (s *Service) sourceArtifactCall(state sqlc.GetSourceStateRow, manifest api.PluginManifest) artifactCall {
	if manifest.Sources == nil || !artifactWrite(manifest.Sources.Artifacts) {
		return artifactCall{}
	}
	return artifactCall{botID: state.Source.BotID, check: func(ctx context.Context) error {
		current, err := s.q.GetSourceState(ctx, state.Source.ID)
		if err != nil || current.Source.Generation != state.Source.Generation || current.PluginGeneration != state.PluginGeneration {
			return errStale
		}
		return nil
	}}
}

func (s *Service) toolArtifactCall(botID string, grant toolGrant) artifactCall {
	return artifactCall{botID: botID, check: func(ctx context.Context) error {
		state, err := grant.current(ctx, s.q, botID, false)
		if err != nil {
			return err
		}
		m, err := parseManifest([]byte(state.Manifest))
		if err != nil || m.Tools == nil || !artifactWrite(m.Tools.Artifacts) {
			return errPluginArtifactDenied
		}
		return nil
	}}
}

func (s *Service) publishArtifact(ctx context.Context, a artifactRequest) (artifact.PluginPublication, error) {
	info, _ := ctx.Value(callContextKey{}).(callInfo)
	if s.artifacts == nil || info.artifact.check == nil {
		return artifact.PluginPublication{}, errPluginArtifactDenied
	}
	var data []byte
	switch {
	case a.Content != nil && a.ContentBase64 == nil:
		if len(*a.Content) > artifact.MaxPluginFileSize {
			return artifact.PluginPublication{}, errors.New("plugin Artifact exceeds 10 MiB")
		}
		data = []byte(*a.Content)
	case a.Content == nil && a.ContentBase64 != nil:
		var err error
		data, err = decodeBase64(*a.ContentBase64, artifact.MaxPluginFileSize)
		if err != nil {
			return artifact.PluginPublication{}, err
		}
	default:
		return artifact.PluginPublication{}, errors.New("provide exactly one of content and contentBase64")
	}
	if slices.ContainsFunc([]string{a.Title, a.Filename, a.ContentType, a.ArtifactID, string(data)}, info.containsCredential) {
		return artifact.PluginPublication{}, errors.New("plugin Artifact contains a credential")
	}
	// Order the write against permission changes. The VM holds no management lock.
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := info.artifact.check(ctx); err != nil {
		return artifact.PluginPublication{}, errPluginArtifactDenied
	}
	owner, err := s.q.GetPluginArtifactOwner(ctx, info.plugin)
	if err != nil {
		return artifact.PluginPublication{}, errPluginArtifactDenied
	}
	return s.artifacts.PublishPlugin(ctx, info.plugin, owner, info.artifact.botID, artifact.PluginPublishArgs{
		Title: a.Title, Filename: a.Filename, ContentType: a.ContentType, ArtifactID: a.ArtifactID, Content: data,
	})
}

func (s *Service) checkEventArtifacts(ctx context.Context, m api.PluginManifest, entries []event.Event) error {
	var owner string
	for _, entry := range entries {
		if len(entry.Artifacts) > event.MaxArtifactReferences {
			return errors.New("too many plugin Event Artifact references")
		}
		if len(entry.Artifacts) == 0 {
			continue
		}
		if s.artifacts == nil || m.Sources == nil || !artifactWrite(m.Sources.Artifacts) {
			return errPluginArtifactDenied
		}
		if owner == "" {
			var err error
			owner, err = s.q.GetPluginArtifactOwner(ctx, m.Name)
			if err != nil {
				return errPluginArtifactDenied
			}
		}
		for _, ref := range entry.Artifacts {
			if len(ref.ID) != 36 || ref.Version < 1 || ref.Version > int64(^uint(0)>>1) ||
				strings.TrimSpace(ref.Title) == "" || utf8.RuneCountInString(ref.Title) > 200 ||
				strings.ContainsFunc(ref.Title, unicode.IsControl) ||
				s.artifacts.CheckPluginVersion(owner, ref.ID, int(ref.Version)) != nil {
				return errors.New("invalid plugin Event Artifact reference")
			}
		}
	}
	return nil
}
