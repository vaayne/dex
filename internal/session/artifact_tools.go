package session

import (
	"cmp"
	"context"
	"errors"
	"io"
	"time"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/notify"

	"github.com/vaayne/dex/harness/durable"
)

// ArtifactRef names one exact Version. The tool result of notify_user carries it, so the transcript
// can show the Version that the call sent.
type ArtifactRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
	URL     string `json:"url"`
	Name    string `json:"name"`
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

// ConfigureAccountArtifacts resolves each user's isolated Artifact store.
func (s *Service) ConfigureAccountArtifacts(resolve func(string) (*artifact.Service, error)) {
	s.accountArtifacts = resolve
}

// artifactCaller applies the source rules of a file hand-off. A Dream has no Artifact tools. Any
// Artifact is in reach of a caller that passes these checks.
func (s *Service) artifactCaller(ctx context.Context, r engine.TaskContext) (sqlc.Session, error) {
	conv, _, err := s.artifactSource(ctx, s.q, r)
	if err != nil {
		return conv, err
	}
	if dreaming, err := InDream(ctx, s.q, conv); err != nil || dreaming {
		return conv, cmp.Or(err, errors.New("dream sessions cannot use artifacts"))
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
	return ListArtifactSummaries(s.artifacts, a)
}

// ListArtifactSummaries projects the latest Versions in the caller's store.
func ListArtifactSummaries(store *artifact.Service, a ArtifactListArgs) ([]ArtifactSummary, error) {
	limit := a.Limit
	if limit < 1 || limit > 50 {
		limit = 20
	}
	rows, err := store.List(artifact.Filter{BotID: a.BotID, SessionID: a.SessionID, Limit: limit})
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

// notifyArtifact reads one published Version for a notice. A retry reads the same Version again.
func (s *Service) notifyArtifact(userID, id string, version int, operationKey string) (*notify.Attachment, *ArtifactRef, error) {
	store := s.artifacts
	if s.accountArtifacts != nil {
		var err error
		store, err = s.accountArtifacts(userID)
		if err != nil {
			return nil, nil, err
		}
	}
	return notificationArtifact(store, id, version, operationKey)
}

func notificationArtifact(store *artifact.Service, id string, version int, operationKey string) (*notify.Attachment, *ArtifactRef, error) {
	if store == nil {
		return nil, nil, errors.New("artifact service is unavailable")
	}
	v, f, err := store.Open(id, version)
	if errors.Is(err, artifact.ErrNotFound) {
		return nil, nil, errors.New("artifact Version not found: publish the file with artifact_publish first")
	}
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, artifact.MaxSize))
	if err != nil {
		return nil, nil, err
	}
	url := artifact.VersionURL(id, v.Number)
	return &notify.Attachment{
			Name: v.FileName, URL: url, MimeType: v.MimeType, OperationKey: operationKey,
			ArtifactID: id, ArtifactVersion: v.Number, Body: body,
		},
		&ArtifactRef{ID: id, Version: v.Number, URL: url, Name: v.FileName}, nil
}

// ArtifactExtension exposes the Artifact tools to a Session that can hand over files.
func ArtifactExtension(botID string, cli engine.CLITools, tools ArtifactTools) *engine.Extension {
	return artifactExtension(tools, func(tool engine.ContextJSONTool, readOnly bool) *durable.ToolRegistration {
		return tool.CLINative(botID, cli, readOnly)
	}, "your working directory", "Copy an Artifact Version into your working directory. Returns a path to edit and publish again.")
}

// AccountArtifactExtension binds each call to its original account grant.
func AccountArtifactExtension(runtime string, cli engine.CLITools, tools ArtifactTools) *engine.Extension {
	return artifactExtension(tools, func(tool engine.ContextJSONTool, readOnly bool) *durable.ToolRegistration {
		return cli.Expose(tool.AccountNative(runtime), tool, readOnly)
	}, "this Bot's uploads", "Copy an Artifact Version to this Bot's uploads. Returns the upload path.")
}

func artifactExtension(tools ArtifactTools, bind func(engine.ContextJSONTool, bool) *durable.ToolRegistration, source, copyDescription string) *engine.Extension {
	return &engine.Extension{
		Name: "artifact-tools",
		Tools: []*durable.ToolRegistration{
			bind(engine.NewContextJSONTool("artifact_publish", "Copy a file from "+source+" into your Artifacts as a new Version. artifactId adds it to an Artifact. Respect local-only requests. Never auto-publish source changes, temporary files, or sensitive content. Reuse artifactId and link the version and url. HTML runs sandboxed (connect-src 'none'): inline CSS/JS, no fetches.",
				engine.ObjectSchema([]string{"path"}, map[string]any{
					"path":       map[string]any{"type": "string", "minLength": 1},
					"artifactId": map[string]any{"type": "string"},
				}), tools.Publish != nil, tools.Publish), false),
			bind(engine.NewContextJSONTool("artifact_list", "List your latest Artifacts. Each row names its Bot and Session.",
				engine.ObjectSchema(nil, map[string]any{
					"botId":     map[string]any{"type": "string"},
					"sessionId": map[string]any{"type": "integer", "minimum": 1},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
				}), tools.List != nil, tools.List), true),
			bind(engine.NewContextJSONTool("artifact_get", copyDescription,
				engine.ObjectSchema([]string{"id"}, map[string]any{
					"id":      map[string]any{"type": "string", "minLength": 1},
					"version": map[string]any{"type": "integer", "minimum": 1},
				}), tools.Get != nil, tools.Get), false),
		}}
}
