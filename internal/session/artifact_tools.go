package session

import (
	"context"
	"errors"
	"io"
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
	Name       string `json:"name,omitempty"`
}

// ArtifactListArgs is the input of artifact_list.
type ArtifactListArgs struct {
	SessionID int64  `json:"sessionId,omitzero"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitzero"`
}

// ArtifactGetArgs is the input of artifact_get.
type ArtifactGetArgs struct {
	Ref     string `json:"ref"`
	Version int    `json:"version,omitzero"`
}

// ArtifactSummary is one Artifact with its latest Version.
type ArtifactSummary struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	FileName  string    `json:"fileName"`
	MimeType  string    `json:"mimeType"`
	Size      int64     `json:"size"`
	SessionID int64     `json:"sessionId"`
	URL       string    `json:"url"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// ArtifactGetResult tells the Bot where the copy is in its Workspace.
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

// Tools returns the Artifact tool handlers of this service.
func (s *Service) ArtifactTools() ArtifactTools {
	return ArtifactTools{Publish: s.ToolArtifactPublish, List: s.ToolArtifactList, Get: s.ToolArtifactGet}
}

// ConfigureArtifacts binds the Artifact store before recovery.
func (s *Service) ConfigureArtifacts(store *artifact.Service) {
	s.artifacts = store
}

// artifactCaller applies the source rules of a file hand-off. A Dream has no Artifact tools.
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

// ToolArtifactList finds the Artifacts of the calling Bot.
func (s *Service) ToolArtifactList(ctx context.Context, r engine.TaskContext, a ArtifactListArgs) ([]ArtifactSummary, error) {
	if _, err := s.artifactCaller(ctx, r); err != nil {
		return nil, err
	}
	limit := a.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	rows, err := s.artifacts.List(r.BotID, artifact.Filter{SessionID: a.SessionID, Query: a.Query, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]ArtifactSummary, 0, len(rows))
	for _, row := range rows {
		v := row.Latest()
		out = append(out, ArtifactSummary{
			ID: row.ID, Name: row.Name, Version: v.Number, FileName: v.FileName, MimeType: v.MimeType, Size: v.Size,
			SessionID: v.SessionID, URL: artifact.VersionURL(r.BotID, row.ID, v.Number), UpdatedAt: v.CreatedAt,
		})
	}
	return out, nil
}

// ToolArtifactGet copies a Version into the Workspace of the calling Session. The ref is an ID of the
// calling Bot, or a Version URL. A URL of another Bot works only for a Version that a direct child
// Session published, and only while that Bot is active. The URL is a locator, not a credential.
func (s *Service) ToolArtifactGet(ctx context.Context, r engine.TaskContext, a ArtifactGetArgs) (ArtifactGetResult, error) {
	conv, err := s.artifactCaller(ctx, r)
	if err != nil {
		return ArtifactGetResult{}, err
	}
	botID, id, number, err := artifact.ParseRef(a.Ref)
	if err != nil {
		return ArtifactGetResult{}, err
	}
	if botID == "" {
		botID, number = r.BotID, a.Version
	} else if a.Version != 0 && a.Version != number {
		return ArtifactGetResult{}, errors.New("use an Artifact ID or an exact Version URL")
	}
	if botID != r.BotID {
		if err := s.checkChildVersion(ctx, conv, botID, id, number); err != nil {
			return ArtifactGetResult{}, err
		}
	}
	attached, err := s.artifacts.Attach(botID, id, number, r.BotID, func(att engine.Attachment) error {
		return s.engine.StageAttachment(ctx, r, att)
	})
	if err != nil {
		return ArtifactGetResult{}, err
	}
	note := "Edit this copy, then publish it with artifactId set to " + id + " to add the next Version."
	if botID != r.BotID {
		note = "This Artifact belongs to another Bot. Publishing this copy makes a new Artifact in your Bot."
	}
	return ArtifactGetResult{Path: attached.Upload.Path, ID: id, Version: attached.Version, Name: attached.Name, URL: artifact.VersionURL(botID, id, attached.Version), Note: note}, nil
}

// checkChildVersion lets a parent read a Version that its direct child published in another Bot.
func (s *Service) checkChildVersion(ctx context.Context, parent sqlc.Session, botID, id string, number int) error {
	if archived, err := s.q.BotArchived(ctx, botID); err != nil || archived != 0 {
		return artifact.ErrNotFound
	}
	_, v, err := s.artifacts.Version(botID, id, number)
	if err != nil {
		return err
	}
	child, err := childByID(ctx, s.q, parent.ID, v.SessionID)
	if err != nil || child.BotID != botID {
		return artifact.ErrNotFound
	}
	return nil
}

// notifyFile prepares the file of a notice: it publishes a path, or reads the Version that the call names.
func (s *Service) notifyFile(ctx context.Context, r engine.TaskContext, sessionID int64, a NotifyUserArgs) (*notify.Attachment, *ArtifactRef, error) {
	if s.artifacts == nil {
		return nil, nil, errors.New("artifact service is unavailable")
	}
	if a.Path != "" {
		published, err := s.artifacts.Publish(ctx, r, sessionID, artifact.PublishArgs{Path: a.Path})
		if err != nil {
			return nil, nil, err
		}
		return &notify.Attachment{Name: published.FileName, URL: published.URL, Body: published.Body, OperationKey: r.Key},
			&ArtifactRef{ID: published.ID, Version: published.Version, URL: published.URL}, nil
	}
	_, v, f, err := s.artifacts.Open(r.BotID, a.ArtifactID, a.Version)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	if v.Size > artifact.MaxSize {
		return nil, nil, errors.New("send a Version of at most 20 MiB")
	}
	body, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	url := artifact.VersionURL(r.BotID, a.ArtifactID, v.Number)
	return &notify.Attachment{Name: v.FileName, URL: url, Body: body, OperationKey: r.Key},
		&ArtifactRef{ID: a.ArtifactID, Version: v.Number, URL: url}, nil
}

const artifactPublishDescription = "Copy a workspace file (max 20 MiB) into this Bot's Artifacts as a new Version. artifactId adds it to an existing Artifact. Share the returned url."

// ArtifactExtension exposes the Artifact tools to a Session that can hand over files.
func ArtifactExtension(botID string, acp engine.AcpTools, tools ArtifactTools) *engine.Extension {
	ref := map[string]any{"type": "string", "minLength": 1}
	return &engine.Extension{Name: "artifact-tools", Tools: []*durable.ToolRegistration{
		engine.NewContextJSONTool("artifact_publish", artifactPublishDescription,
			engine.ObjectSchema([]string{"path"}, map[string]any{
				"path":       map[string]any{"type": "string", "minLength": 1, "description": "Workspace-relative path."},
				"artifactId": map[string]any{"type": "string", "description": "Artifact of this Bot to add a Version to."},
				"name":       map[string]any{"type": "string", "description": "Name of a new Artifact."},
			}), tools.Publish != nil, tools.Publish).AcpNative(botID, acp, false),
		engine.NewContextJSONTool("artifact_list", "List this Bot's Artifacts, newest first, with the latest Version.",
			engine.ObjectSchema(nil, map[string]any{
				"sessionId": map[string]any{"type": "integer", "minimum": 1, "description": "Only Artifacts this Session published."},
				"query":     map[string]any{"type": "string", "description": "Text in the name."},
				"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
			}), tools.List != nil, tools.List).AcpNative(botID, acp, true),
		engine.NewContextJSONTool("artifact_get", "Copy a Version into your Workspace and return its path. ref is an Artifact ID of this Bot, or a Version URL (another Bot: only a Version of your direct child). Default: the latest Version.",
			engine.ObjectSchema([]string{"ref"}, map[string]any{
				"ref":     ref,
				"version": map[string]any{"type": "integer", "minimum": 1},
			}), tools.Get != nil, tools.Get).AcpNative(botID, acp, false),
	}}
}
