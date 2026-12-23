package bot_test

import (
	"bytes"
	"errors"
	"image/png"
	"path/filepath"
	"sync"
	"testing"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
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

	plush := "bloub:plush:vita"
	flat := "bloub:flat:ghost:purple"
	customPlush := "bloub:plush:cloud:blue"
	badBloub := "bloub:plush:unknown"
	legacyNew := "mascot:fox"

	created, err := s.CreateBot(ctx, bot.Patch{Name: new("Writer"), Avatar: &plush})
	if err != nil {
		t.Fatal(err)
	}
	if created.Avatar != plush {
		t.Fatalf("created avatar: %q", created.Avatar)
	}
	if _, err := s.CreateBot(ctx, bot.Patch{Name: new("Bad"), Avatar: &badBloub}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("unknown bloub: %v", err)
	}
	if _, err := s.CreateBot(ctx, bot.Patch{Name: new("BadLegacy"), Avatar: &legacyNew}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("new legacy mascot should be rejected: %v", err)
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
	// Choosing a Bloub avatar drops the stored upload, supports plush & flat, and empty resets to default.
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer", Avatar: flat}, bot.SaveOptions{SetAvatar: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AvatarImage(ctx, created.ID); !errors.Is(err, bot.ErrNotFound) {
		t.Fatalf("upload kept after bloub choice: %v", err)
	}
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer", Avatar: customPlush}, bot.SaveOptions{SetAvatar: true}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Bot(ctx, created.ID); got.Avatar != customPlush {
		t.Fatalf("custom plush avatar: %q", got.Avatar)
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

	// Existing Bots with a stored legacy mascot:* value can still save unrelated changes
	// whether avatar is omitted or echoed back unchanged.
	if _, err := conn.ExecContext(ctx, `UPDATE bots SET avatar = 'mascot:fox' WHERE id = ?`, created.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer Renamed"}, bot.SaveOptions{}); err != nil {
		t.Fatalf("rename bot with legacy mascot (omitted avatar): %v", err)
	}
	if got, _ := s.Bot(ctx, created.ID); got.Name != "Writer Renamed" || got.Avatar != "mascot:fox" {
		t.Fatalf("after omitted-avatar rename: %+v", got)
	}
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer Echoed", Avatar: "mascot:fox"}, bot.SaveOptions{SetAvatar: true}); err != nil {
		t.Fatalf("rename bot with legacy mascot (echoed avatar): %v", err)
	}
	if got, _ := s.Bot(ctx, created.ID); got.Name != "Writer Echoed" || got.Avatar != "mascot:fox" {
		t.Fatalf("after echoed-avatar rename: %+v", got)
	}
	// Changing a legacy mascot to another legacy mascot is refused.
	if err := s.SaveBot(ctx, created.ID, bot.Bot{Name: "Writer Echoed", Avatar: "mascot:cat"}, bot.SaveOptions{SetAvatar: true}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("changing legacy mascot to another legacy mascot: %v", err)
	}
	t.Logf("artifact: bot %s avatar flow bloub -> upload -> flat -> plush -> default -> legacy preserve", created.ID)
}

func TestBloubResolutionAndStaticPNGRender(t *testing.T) {
	t.Parallel()
	if got := bot.ResolveBloubAvatar("default", "Dex", ""); got.Canonical != bot.DefaultBotBloubAvatar {
		t.Fatalf("default bot avatar = %q, want %q", got.Canonical, bot.DefaultBotBloubAvatar)
	}
	for legacy, want := range bot.LegacyMascotBloub {
		got := bot.ResolveBloubAvatar("any", "Any", "mascot:"+legacy)
		if got.Canonical != want {
			t.Fatalf("legacy mascot:%s -> %q, want %q", legacy, got.Canonical, want)
		}
	}
	// Every plush character and representative custom plush/flat shapes render valid PNGs.
	samples := []string{
		"bloub:plush:nexo",
		"bloub:plush:vita",
		"bloub:plush:cloe",
		"bloub:plush:malu",
		"bloub:plush:yoshi",
		"bloub:plush:fred",
		"bloub:plush:ghost:purple",
		"bloub:flat:cloud:cream",
		"bloub:flat:octopus:turquoise",
		"bloub:flat:droplet:ink",
	}
	for _, value := range samples {
		spec, ok := bot.ParseBloubAvatar(value)
		if !ok {
			t.Fatalf("ParseBloubAvatar(%q) = false", value)
		}
		for _, size := range []int{20, 34} {
			raw, err := bot.RenderBloubPNG(spec, size)
			if err != nil {
				t.Fatalf("RenderBloubPNG(%q, %d): %v", value, size, err)
			}
			cfg, err := png.DecodeConfig(bytes.NewReader(raw))
			if err != nil || cfg.Width != size || cfg.Height != size {
				t.Fatalf("RenderBloubPNG(%q, %d) decoded %dx%d err=%v", value, size, cfg.Width, cfg.Height, err)
			}
		}
	}
}
