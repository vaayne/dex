package session

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/recally-io/dex/internal/artifact"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
	"github.com/recally-io/dex/internal/notify"

	"github.com/MichaelKinsy/PiG/durable"
)

// ArtifactRef names one exact Version. The tool result of notify_user carries it, so the transcript
// can show the Version that the call sent.
type ArtifactRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	URL     string `json:"url"`
}

// ArtifactPublishArgs is the input of artifact_publish.
type ArtifactPublishArgs struct {
	Path       string `json:"path"`
	ArtifactID string `json:"artifactId,omitempty"`
}

// ArtifactListArgs is the input of artifact_list.
type ArtifactListArgs struct {
	BotID     string `json:"botId,omitempty"`
	SessionID int64  `json:"sessionId,omitzero"`
	Limit     int    `json:"limit,omitzero"`
}

// ArtifactGetArgs is the input of artifact_get.
type ArtifactGetArgs struct {
	ID      string `json:"id"`
	Version int    `json:"version,omitzero"`
}

// ArtifactSummary is one Artifact with its latest Version and the Bot and Session that published it.
type ArtifactSummary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	FileName  string    `json:"fileName"`
	MimeType  string    `json:"mimeType"`
	Size      int64     `json:"size"`
	BotID     string    `json:"botId"`
	SessionID int64     `json:"sessionId"`
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ArtifactGetResult tells the Bot where the copy is. Path is relative to the working directory.
type ArtifactGetResult struct {
	Path    string `json:"path"`
	ID      string `json:"id"`
	Version int    `json:"version"`
	Name    string `json:"name"`
	URL     string `json:"url"`
	Note    string `json:"note"`
}

// ArtifactTools are the handlers of the Artifact tools.
type ArtifactTools struct {
	Publish func(context.Context, engine.TaskContext, ArtifactPublishArgs) (artifact.Published, error)
	List    func(context.Context, engine.TaskContext, ArtifactListArgs) ([]ArtifactSummary, error)
	Get     func(context.Context, engine.TaskContext, ArtifactGetArgs) (ArtifactGetResult, error)
}

// ArtifactTools returns the Artifact tool handlers of this service.
func (s *Service) ArtifactTools() ArtifactTools {
	return ArtifactTools{Publish: s.ToolArtifactPublish, List: s.ToolArtifactList, Get: s.ToolArtifactGet}
}

// ConfigureArtifacts binds the Artifact store before recovery.
func (s *Service) ConfigureArtifacts(store *artifact.Service) {
	s.artifacts = store
}

// artifactCaller applies the source rules of a file hand-off. A Dream has no Artifact tools. Any
// Artifact is in reach of a caller that passes these checks.
func (s *Service) artifactCaller(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, _, err := s.artifactSource(ctx, s.q, r)
	if err != nil {
		return conv, err
	}
	if strings.HasPrefix(conv.ChannelKey, dream.Channel) {
		return conv, errors.New("dream sessions cannot use artifacts")
	}
	if s.artifacts == nil {
		return conv, errors.New("artifact service is unavailable")
	}
	return conv, nil
}

// ToolArtifactPublish stores a Version without writing an Outbox message.
func (s *Service) ToolArtifactPublish(ctx context.Context, r engine.TaskContext, a ArtifactPublishArgs) (artifact.Published, error) {
	conv, err := s.artifactCaller(ctx, r)
	if err != nil {
		return artifact.Published{}, err
	}
	return s.artifacts.Publish(ctx, r, conv.ID, artifact.PublishArgs(a))
}

// ToolArtifactList finds Artifacts of all Bots, the most recent first.
func (s *Service) ToolArtifactList(ctx context.Context, r engine.TaskContext, a ArtifactListArgs) ([]ArtifactSummary, error) {
	if _, err := s.artifactCaller(ctx, r); err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	rows, err := s.artifacts.List(artifact.Filter{BotID: a.BotID, SessionID: a.SessionID, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactSummary, 0, len(rows))
	for _, row := range rows {
		v := row.Latest()
		out = append(out, ArtifactSummary{
			ID: row.ID, Name: row.Name, Version: v.Number, FileName: v.FileName, MimeType: v.MimeType, Size: v.Size,
			BotID: v.BotID, SessionID: v.SessionID, URL: artifact.VersionURL(row.ID, v.Number), UpdatedAt: v.CreatedAt,
		})
	}
	return out, nil
}

// ToolArtifactGet copies a Version into the working directory of the calling Session on its Runner.
func (s *Service) ToolArtifactGet(ctx context.Context, r engine.TaskContext, a ArtifactGetArgs) (ArtifactGetResult, error) {
	if _, err := s.artifactCaller(ctx, r); err != nil {
		return ArtifactGetResult{}, err
	}
	attached, err := s.artifacts.CopyToUploads(a.ID, a.Version, r.BotID, func(att engine.Attachment) error {
		return s.engine.StageAttachment(ctx, r, att)
	})
	if err != nil {
		return ArtifactGetResult{}, err
	}
	note := "Edit this copy, then publish it with artifactId set to " + a.ID + " to add the next Version."
	return ArtifactGetResult{Path: attached.Upload.Path, ID: a.ID, Version: attached.Version, Name: attached.Name, URL: artifact.VersionURL(a.ID, attached.Version), Note: note}, nil
}

// notifyFile publishes the file of a notice as a new Version.
func (s *Service) notifyFile(ctx context.Context, r engine.TaskContext, sessionID int64, path string) (*notify.Attachment, *ArtifactRef, error) {
	if s.artifacts == nil {
		return nil, nil, errors.New("artifact service is unavailable")
	}
	published, err := s.artifacts.Publish(ctx, r, sessionID, artifact.PublishArgs{Path: path})
	if err != nil {
		return nil, nil, err
	}
	return &notify.Attachment{Name: published.FileName, URL: published.URL, Body: published.Body, OperationKey: r.Key},
		&ArtifactRef{ID: published.ID, Version: published.Version, URL: published.URL}, nil
}

// ArtifactExtension exposes the Artifact tools to a Session that can hand over files.
func ArtifactExtension(botID string, acp engine.AcpTools, tools ArtifactTools) *engine.Extension {
	return &engine.Extension{Name: "artifact-tools", Tools: []*durable.ToolRegistration{
		engine.NewContextJSONTool("artifact_publish", "Copy a file of your working directory into the Artifacts of all Bots as a new Version. artifactId adds it to an Artifact. Share the url. Supported HTML previews run inline scripts automatically. Use self-contained HTML, CSS, and JavaScript. The preview blocks ordinary network resources but does not guarantee offline operation.",
			engine.ObjectSchema([]string{"path"}, map[string]any{
				"path":       map[string]any{"type": "string", "minLength": 1},
				"artifactId": map[string]any{"type": "string"},
			}), tools.Publish != nil, tools.Publish).AcpNative(botID, acp, false),
		engine.NewContextJSONTool("artifact_list", "List the latest Artifacts of all Bots. Each row names its Bot and Session.",
			engine.ObjectSchema(nil, map[string]any{
				"botId":     map[string]any{"type": "string"},
				"sessionId": map[string]any{"type": "integer", "minimum": 1},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
			}), tools.List != nil, tools.List).AcpNative(botID, acp, true),
		engine.NewContextJSONTool("artifact_get", "Copy an Artifact Version into your working directory. Returns a path to edit and publish again.",
			engine.ObjectSchema([]string{"id"}, map[string]any{
				"id":      map[string]any{"type": "string", "minLength": 1},
				"version": map[string]any{"type": "integer", "minimum": 1},
			}), tools.Get != nil, tools.Get).AcpNative(botID, acp, false),
	}}
}
