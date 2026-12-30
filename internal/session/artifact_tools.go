package session

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"time"
	"uuid"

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
	ProjectID string    `json:"projectId,omitempty"`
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
	var out artifact.Published
	if err != nil {
		err = artifact.PublishCallerError(err)
	} else {
		out, err = s.artifacts.Publish(ctx, r, conv.ID, artifact.PublishArgs{Path: a.Path, ArtifactID: a.ArtifactID, ProjectID: conv.ProjectID.String})
	}
	// The handler observes the commit, not delivery of the serialized response.
	stage, result := publishOutcome(err)
	slog.InfoContext(ctx, "artifact_publish", "call_id", publishCallID(r.Key), "stage", stage, "result", result,
		"directory", artifact.PublishDirectory(ctx), "path_kind", publishPathKind(a.Path))
	return out, err
}

func publishOutcome(err error) (stage, result string) {
	if err == nil {
		return "commit", "committed"
	}
	failure, ok := errors.AsType[*artifact.PublishError](err)
	if !ok {
		return "publish", "unknown"
	}
	if failure.Unknown {
		return failure.Stage, "unknown"
	}
	return failure.Stage, "not_committed"
}

func publishCallID(key string) string {
	if key == "" {
		return uuid.NewV4().String()
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func publishPathKind(path string) string {
	switch {
	case filepath.IsAbs(path):
		return "absolute"
	case !filepath.IsLocal(path) || path == ".":
		return "invalid"
	default:
		return "relative"
	}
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
			ProjectID: row.ProjectID, ID: row.ID, Name: row.Name, Version: v.Number, FileName: v.FileName, MimeType: v.MimeType, Size: v.Size,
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
func (s *Service) notifyArtifact(id string, version int, operationKey string) (*notify.Attachment, *ArtifactRef, error) {
	if s.artifacts == nil {
		return nil, nil, errors.New("artifact service is unavailable")
	}
	v, f, err := s.artifacts.Open(id, version)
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
	const publishRoot = "Native Sessions always publish from the Bot workspace, even when runner_read uses a custom cwd. " +
		"Only in Connected CLI can you use runner_read without runnerId to check the source (Session CLI cwd or default Bot workspace). " +
		"Ignore the temporary CLI host directory on remote calls. "
	return &engine.Extension{
		Name: "artifact-tools",
		Tools: []*durable.ToolRegistration{
			engine.NewContextJSONTool("artifact_publish", "Publish from the source Session on its current Runner. "+publishRoot+"Use a relative path such as studio/mobile.html for a regular file up to 20 MiB. All Bots share Artifacts. Each publish adds a Version, even for identical bytes. Use artifactId in the same Project. If the response is lost, commit status is unknown. Check artifact_list in the source Session first. Do not retry while uncertain. Respect local-only requests. Never auto-publish source changes, temporary files, or sensitive content. Reuse artifactId and link the version and url. HTML runs sandboxed (connect-src 'none'): inline CSS/JS, no fetches.",
				engine.ObjectSchema([]string{"path"}, map[string]any{
					"path":       map[string]any{"type": "string", "minLength": 1, "description": "Relative path to a regular file up to 20 MiB, e.g. studio/mobile.html. Use the source Session on its current Runner. " + publishRoot + "After a timeout, check artifact_list before retrying."},
					"artifactId": map[string]any{"type": "string"},
				}), tools.Publish != nil, tools.Publish).CLINative(botID, cli, false),
			engine.NewContextJSONTool("artifact_list", "List the latest Version of each matching Artifact (default 20, maximum 50). Filters match any Version. Another Session may have published the latest. A missing row does not rule out a commit.",
				engine.ObjectSchema(nil, map[string]any{
					"botId":     map[string]any{"type": "string"},
					"sessionId": map[string]any{"type": "integer", "minimum": 1},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
				}), tools.List != nil, tools.List).CLINative(botID, cli, true),
			engine.NewContextJSONTool("artifact_get", "Copy an Artifact Version into your working directory. Returns a path to edit and publish again.",
				engine.ObjectSchema([]string{"id"}, map[string]any{
					"id":      map[string]any{"type": "string", "minLength": 1},
					"version": map[string]any{"type": "integer", "minimum": 1},
				}), tools.Get != nil, tools.Get).CLINative(botID, cli, false),
		}}
}
