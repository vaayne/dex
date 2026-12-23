package app

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
	"github.com/vaayne/dex/internal/upload"
)

// taskAttachmentCopy stages one authorized upload with a fresh ID so it cannot overwrite another file.
func taskAttachmentCopy(dataDir string, native *engine.Bots) func(context.Context, engine.TaskContext, string, string) (string, error) {
	return func(ctx context.Context, caller engine.TaskContext, sourceBotID, id string) (string, error) {
		source := upload.New(bot.Home(dataDir, sourceBotID))
		f, file, err := source.Open(id)
		if errors.Is(err, upload.ErrNotFound) {
			return "", errors.New("the original Task upload is unavailable. Ask the Owner to upload it again")
		}
		if err != nil {
			return "", err
		}
		defer func() { _ = f.Close() }()
		if err := tasksvc.CheckAttachmentSize(file); err != nil {
			return "", err
		}
		dest := upload.New(bot.Home(dataDir, caller.BotID))
		staged, err := dest.Save(file.Name, io.LimitReader(f, tasksvc.MaxAttachmentBytes+1))
		if err != nil {
			return "", err
		}
		if err := tasksvc.CheckAttachmentSize(staged); err != nil {
			return "", errors.Join(err, dest.Remove(staged.ID))
		}
		if err := native.StageAttachment(ctx, caller, staged); err != nil {
			return "", errors.Join(fmt.Errorf("stage Task attachment on the Session Runner: %w", err), dest.Remove(staged.ID))
		}
		return staged.Path, nil
	}
}
