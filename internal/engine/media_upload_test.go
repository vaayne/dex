package engine_test

import (
	"io"
	"path/filepath"
	"testing"

	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/upload"
)

func TestUserMediaGrants(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	engine.CheckMediaGrants(t, engine.Config{
		OpenUpload: func(bot, id string) (io.ReadCloser, engine.Attachment, error) {
			return upload.New(filepath.Join(root, bot)).Open(id)
		},
		SaveUpload: func(bot, name string, r io.Reader) (engine.Attachment, error) {
			return upload.New(filepath.Join(root, bot)).Save(name, r)
		},
	})
}
