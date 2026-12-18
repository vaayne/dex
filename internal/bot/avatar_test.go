package bot_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/recally-io/dex/internal/bot"
	"github.com/recally-io/dex/internal/db"
	"github.com/recally-io/dex/internal/db/sqlc"
)

// A 1x1 transparent PNG.
var pngImage = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

func TestUserSeesOnlyUsableAvatarImages(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"png":  {pngImage, "image/png"},
		"jpeg": {append([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}, make([]byte, 32)...), "image/jpeg"},
		"webp": {append(append([]byte("RIFF"), 0, 0, 0, 0), append([]byte("WEBPVP8 "), make([]byte, 16)...)...), "image/webp"},
	} {
		kind, err := bot.AvatarImageType(tc.data)
		if err != nil || kind != tc.want {
			t.Fatalf("%s: kind=%q err=%v", name, kind, err)
		}
	}
	if _, err := bot.AvatarImageType([]byte("not an image")); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("text bytes: %v", err)
	}
	if _, err := bot.AvatarImageType(nil); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("empty: %v", err)
	}
	big := bytes.Repeat(pngImage, bot.AvatarMaxSize/len(pngImage)+1)
	if _, err := bot.AvatarImageType(big); !errors.Is(err, bot.ErrAvatarTooLarge) {
		t.Fatalf("oversized: %v", err)
	}
}

func TestUserKeepsAvatarChoiceUntilReset(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := sqlc.New(conn)
	s := bot.New(q, conn, new(sync.Mutex), nil)
	fox := "mascot:fox"
	novel := "mascot:nope"
	created, err := s.CreateBot(ctx, bot.Patch{Name: new("Writer"), Avatar: &fox})
	if err != nil {
		t.Fatal(err)
	}
	if created.Avatar != "mascot:fox" {
		t.Fatalf("created avatar: %q", created.Avatar)
	}
	if _, err := s.CreateBot(ctx, bot.Patch{Name: new("Bad"), Avatar: &novel}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("unknown mascot: %v", err)
	}
	// An upload cannot be selected before an image is stored.
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer", Avatar: "upload"}, bot.SaveOptions{SetAvatar: true}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("upload without image: %v", err)
	}
	// Storing an image selects it, and a later save that omits the avatar keeps it.
	if err := s.SetAvatarImage(ctx, created.ID, pngImage); err != nil {
		t.Fatal(err)
	}
	got, err := s.Bot(ctx, created.ID)
	if err != nil || got.Avatar != "upload" {
		t.Fatalf("after upload: %+v %v", got, err)
	}
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer"}, bot.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Bot(ctx, created.ID); got.Avatar != "upload" {
		t.Fatalf("omitted avatar changed the choice: %q", got.Avatar)
	}
	data, kind, err := s.AvatarImage(ctx, created.ID)
	if err != nil || kind != "image/png" || !bytes.Equal(data, pngImage) {
		t.Fatalf("stored image: kind=%q len=%d err=%v", kind, len(data), err)
	}
	// Choosing a mascot drops the stored upload, and the empty choice restores the default.
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer", Avatar: "mascot:cat"}, bot.SaveOptions{SetAvatar: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AvatarImage(ctx, created.ID); !errors.Is(err, bot.ErrNotFound) {
		t.Fatalf("upload kept after mascot choice: %v", err)
	}
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer"}, bot.SaveOptions{SetAvatar: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Bot(ctx, created.ID); got.Avatar != "" {
		t.Fatalf("reset avatar: %q", got.Avatar)
	}
	if _, _, err := s.AvatarImage(ctx, "default"); !errors.Is(err, bot.ErrNotFound) {
		t.Fatalf("default bot image: %v", err)
	}
	t.Logf("artifact: bot %s avatar flow mascot -> upload -> mascot -> default", created.ID)
}
