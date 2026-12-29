package account

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vaayne/dex/internal/artifact"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/session"
	"github.com/vaayne/dex/internal/upload"
)

// Artifacts returns the store of this account, including its read-only history.
func (c *Chat) Artifacts() *artifact.Service { return c.artifacts }

// Hold the writer until the filesystem operation returns, even if the request
// is canceled. SQL authorization still uses the caller's context.
func (c *Chat) writeArtifact(ctx context.Context, write func(*sqlc.Queries) error) error {
	return c.writeControl(context.WithoutCancel(ctx), func(q *sqlc.Queries) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return write(q)
	})
}

// WriteArtifact checks current authorization for the published Version before changing it.
func (c *Chat) WriteArtifact(ctx context.Context, id string, write func(*artifact.Service) error) error {
	return c.writeArtifact(ctx, func(q *sqlc.Queries) error {
		if err := c.authorizeArtifact(ctx, q, id); err != nil {
			return err
		}
		return write(c.artifacts)
	})
}

func (c *Chat) authorizeArtifact(ctx context.Context, q *sqlc.Queries, id string) error {
	a, err := c.artifacts.Get(id)
	if err != nil {
		return err
	}
	v := a.Latest()
	if v.SessionID != 0 {
		row, err := q.AccountTranscriptSession(ctx, sqlc.AccountTranscriptSessionParams{
			SessionID: v.SessionID, UserID: c.user, BotID: v.BotID,
		})
		if err != nil {
			return err
		}
		personal, err := q.IsPersonalAccountSession(ctx, sqlc.IsPersonalAccountSessionParams{SessionID: row.ID, UserID: c.user})
		if err != nil {
			return err
		}
		if personal {
			_, _, err := c.actionInput(ctx, q, row)
			return err
		}
	}
	_, err = PinTaskDelivery(ctx, q, sqlc.Session{UserID: c.user, BotID: v.BotID})
	return err
}

func (c *Chat) readArtifactUpload(ctx context.Context, caller engine.TaskContext, source string, maxSize int64) ([]byte, error) {
	parts := strings.Split(source, "/")
	isUpload := len(parts) == 3 && parts[0] == "uploads"
	if _, err := accountAdminEpoch(ctx, c.q, c.user); err == nil {
		handle, cwd, err := c.openHostTool(ctx, caller)
		if err != nil {
			if !isUpload {
				return nil, err
			}
		} else {
			defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
			remoteOrProject := handle.Kind() != runner.KindLocal || (cwd != "" && cwd != handle.Workspace())
			if !isUpload || remoteOrProject {
				if cwd != "" && handle.Kind() == runner.KindLocal {
					visible, err := runner.HostDirectoryPolicy(c.root)
					if err != nil {
						return nil, err
					}
					if !visible(filepath.Join(cwd, source)) {
						return nil, ErrDenied
					}
				}
				data, readErr := runner.ReadFileIn(ctx, handle, cmp.Or(cwd, handle.Workspace()), source, maxSize)
				if readErr == nil || !isUpload || !errors.Is(readErr, os.ErrNotExist) {
					return data, readErr
				}
			}
		}
	} else if !isUpload {
		return nil, errors.New("use the path of a file uploaded to this Bot")
	}
	store := upload.New(filepath.Join(c.dir, "agents", caller.BotID))
	f, att, err := store.Open(parts[1])
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	if att.Path != source {
		return nil, upload.ErrNotFound
	}
	return io.ReadAll(io.LimitReader(f, maxSize+1))
}

func (c *Chat) artifactCaller(ctx context.Context, q *sqlc.Queries, call engine.TaskContext) (sqlc.Session, error) {
	if call.AccountOrigin == "automation" {
		conv, source, err := session.ToolSource(ctx, q, call)
		if err != nil {
			return conv, err
		}
		if conv.UserID != c.user || source.UserID != c.user {
			return conv, ErrDenied
		}
		if err := session.CheckToolWrite(ctx, q, conv, source); err != nil {
			return conv, err
		}
		grant, err := CheckAutomationRun(ctx, q, conv, source.ID)
		if err != nil {
			return conv, err
		}
		if grant != call.AccountGrant {
			return conv, ErrDenied
		}
		return conv, authorizeChatModel(ctx, q, c.user, call.BotID, call.AccountModel, grant)
	}
	conv, _, err := TaskToolSource(ctx, q, call)
	if err == nil && conv.UserID != c.user {
		err = ErrDenied
	}
	return conv, err
}

func (c *Chat) artifactTools() session.ArtifactTools {
	return session.ArtifactTools{Publish: c.publishArtifact, List: c.listArtifacts, Get: c.copyArtifact}
}

func (c *Chat) publishArtifact(ctx context.Context, call engine.TaskContext, args session.ArtifactPublishArgs) (out artifact.Published, err error) {
	err = c.writeArtifact(ctx, func(q *sqlc.Queries) error {
		conv, err := c.artifactCaller(ctx, q, call)
		if err != nil {
			return err
		}
		if args.ArtifactID != "" {
			if err := c.authorizeArtifact(ctx, q, args.ArtifactID); err != nil {
				return err
			}
		}
		out, err = c.artifacts.PublishForBot(ctx, call, conv.BotID, conv.ID, artifact.PublishArgs(args))
		return err
	})
	return out, err
}

func (c *Chat) listArtifacts(ctx context.Context, call engine.TaskContext, args session.ArtifactListArgs) ([]session.ArtifactSummary, error) {
	if _, err := c.artifactCaller(ctx, c.q, call); err != nil {
		return nil, err
	}
	return session.ListArtifactSummaries(c.artifacts, args)
}

func (c *Chat) copyArtifact(ctx context.Context, call engine.TaskContext, args session.ArtifactGetArgs) (session.ArtifactGetResult, error) {
	if _, err := c.artifactCaller(ctx, c.q, call); err != nil {
		return session.ArtifactGetResult{}, err
	}
	att, err := c.artifacts.CopyToUploads(args.ID, args.Version, call.BotID, func(att engine.Attachment) error {
		if handle, _, hErr := c.openHostTool(ctx, call); hErr == nil {
			defer func() { _ = handle.Close(context.WithoutCancel(ctx)) }()
			if handle.Kind() != runner.KindLocal {
				return c.bots.StageAttachmentToHandle(ctx, call.BotID, handle, att)
			}
		}
		return c.bots.StageAttachment(ctx, call, att)
	})
	if err != nil {
		return session.ArtifactGetResult{}, err
	}
	return session.ArtifactGetResult{
		Path: att.Upload.Path, ID: args.ID, Version: att.Version, Name: att.Name, URL: artifact.VersionURL(args.ID, att.Version),
		Note: "Use this upload path to publish the file again.",
	}, nil
}
