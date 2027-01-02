package bot_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sync"
	"testing"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/prompts"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// newTemplateTestService opens a fresh control database with one bot service.
func newTemplateTestService(t *testing.T) (*bot.Service, *sqlc.Queries, func()) {
	t.Helper()
	conn, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "control.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	q := sqlc.New(conn)
	return bot.New(q, conn, new(sync.Mutex), nil), q, func() { _ = conn.Close() }
}

func TestTemplateStatusCatalogUpgradeV1ToV2(t *testing.T) {
	t.Parallel()
	// Given a catalog that upgrades the assistant template from v1 to v2.
	v1 := prompts.BotTemplate{ID: "assistant", Name: "Assistant", Version: 1, Instructions: "v1 instructions"}
	v2Catalog := []prompts.BotTemplate{{ID: "assistant", Name: "Assistant", Version: 2, Instructions: "v2 instructions"}}

	// Applied at v1: update becomes available when the catalog moves to v2.
	latest, customized, update := bot.TemplateStatus("assistant", v1.Instructions, 1, sha256Hex(v1.Instructions), v2Catalog)
	if latest != 2 || customized || !update {
		t.Fatalf("applied v1 against catalog v2: latest=%d customized=%v update=%v", latest, customized, update)
	}
	// Linked without applying (version 0, empty hash): "not yet applied", never
	// "update available", even though the catalog is newer.
	latest, customized, update = bot.TemplateStatus("assistant", "my own text", 0, "", v2Catalog)
	if latest != 2 || !customized || update {
		t.Fatalf("linked v0 against catalog v2: latest=%d customized=%v update=%v", latest, customized, update)
	}
	// Already at v2: up to date.
	latest, customized, update = bot.TemplateStatus("assistant", "v2 instructions", 2, sha256Hex("v2 instructions"), v2Catalog)
	if latest != 2 || customized || update {
		t.Fatalf("applied v2: latest=%d customized=%v update=%v", latest, customized, update)
	}
	// Edited after applying: customized, no update prompt while still on v1.
	latest, customized, update = bot.TemplateStatus("assistant", "v1 instructions\nextra", 1, sha256Hex(v1.Instructions), v2Catalog)
	if latest != 2 || !customized || !update {
		t.Fatalf("customized v1 against catalog v2: latest=%d customized=%v update=%v", latest, customized, update)
	}
	// Unlinked and unknown templates report nothing.
	if latest, customized, update = bot.TemplateStatus("", "text", 0, "", v2Catalog); latest != 0 || customized || update {
		t.Fatalf("unlinked: %d %v %v", latest, customized, update)
	}
	if latest, customized, update = bot.TemplateStatus("gone", "text", 1, "h", v2Catalog); latest != 0 || customized || update {
		t.Fatalf("unknown template: %d %v %v", latest, customized, update)
	}
}

func TestTemplateLinkUnlinkApplyLifecycle(t *testing.T) {
	t.Parallel()
	s, _, closeDB := newTemplateTestService(t)
	defer closeDB()
	tpl, ok := prompts.LookupTemplate("assistant")
	if !ok {
		t.Fatal("missing assistant template")
	}
	created, err := s.CreateBot(t.Context(), bot.Patch{Name: new("T"), Instructions: new("original")})
	if err != nil {
		t.Fatal(err)
	}
	// Apply before linking conflicts.
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: tpl.Version, ExpectedInstructionsHash: sha256Hex("original")}); !errors.Is(err, bot.ErrConflict) {
		t.Fatalf("apply without link: %v", err)
	}
	// Link preserves instructions and records version 0 (not yet applied).
	linked, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionLink, TemplateID: "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if linked.Instructions != "original" || linked.TemplateID != "assistant" || linked.TemplateVersion != 0 || !linked.TemplateCustomized || linked.TemplateUpdateAvailable {
		t.Fatalf("linked: %+v", linked)
	}
	// Apply copies the template instructions and records the applied version.
	applied, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: tpl.Version, ExpectedInstructionsHash: sha256Hex("original")})
	if err != nil {
		t.Fatal(err)
	}
	if applied.Instructions != tpl.Instructions || applied.TemplateVersion != tpl.Version || applied.TemplateCustomized || applied.TemplateUpdateAvailable || applied.InstructionsHash != sha256Hex(tpl.Instructions) {
		t.Fatalf("applied: %+v", applied)
	}
	// Unlink clears the link and keeps the applied instructions.
	unlinked, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionUnlink})
	if err != nil {
		t.Fatal(err)
	}
	if unlinked.Instructions != tpl.Instructions || unlinked.TemplateID != "" || unlinked.TemplateVersion != 0 || unlinked.TemplateLatestVersion != 0 {
		t.Fatalf("unlinked: %+v", unlinked)
	}
}

func TestTemplateApplyConcurrentEditConflict(t *testing.T) {
	t.Parallel()
	s, _, closeDB := newTemplateTestService(t)
	defer closeDB()
	created, err := s.CreateBot(t.Context(), bot.Patch{Name: new("T"), Instructions: new("original")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionLink, TemplateID: "assistant"}); err != nil {
		t.Fatal(err)
	}
	// Another tab edits the instructions after the preview snapshot.
	if err := s.SaveBot(t.Context(), created.ID, bot.Bot{Name: "T", Instructions: "edited elsewhere"}, bot.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	// The stale hash must conflict and leave the newer instructions untouched.
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: 1, ExpectedInstructionsHash: sha256Hex("original")}); !errors.Is(err, bot.ErrConflict) {
		t.Fatalf("stale hash: %v", err)
	}
	b, err := s.Bot(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Instructions != "edited elsewhere" || b.TemplateVersion != 0 {
		t.Fatalf("concurrent edit overwritten: %+v", b)
	}
	// An empty expected hash is also a conflict.
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: 1}); !errors.Is(err, bot.ErrConflict) {
		t.Fatalf("empty hash: %v", err)
	}
	// A wrong expected version conflicts.
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: 99, ExpectedInstructionsHash: sha256Hex("edited elsewhere")}); !errors.Is(err, bot.ErrConflict) {
		t.Fatalf("wrong version: %v", err)
	}
	// Applying a different template than the linked one conflicts.
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionApply, TemplateID: "coder", ExpectedVersion: 1, ExpectedInstructionsHash: sha256Hex("edited elsewhere")}); !errors.Is(err, bot.ErrConflict) {
		t.Fatalf("wrong template: %v", err)
	}
}

func TestTemplateCreateCopiesInstructions(t *testing.T) {
	t.Parallel()
	s, q, closeDB := newTemplateTestService(t)
	defer closeDB()
	tpl, _ := prompts.LookupTemplate("assistant")
	// Omitted instructions copy the template and record a full apply.
	created, err := s.CreateBot(t.Context(), bot.Patch{Name: new("Copy"), TemplateID: new("assistant")})
	if err != nil {
		t.Fatal(err)
	}
	if created.Instructions != tpl.Instructions || created.TemplateID != "assistant" || created.TemplateVersion != tpl.Version || created.TemplateCustomized || created.TemplateUpdateAvailable {
		t.Fatalf("copy create: %+v", created)
	}
	if created.InstructionsHash != sha256Hex(tpl.Instructions) {
		t.Fatalf("hash: %s", created.InstructionsHash)
	}
	row, err := q.GetBot(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.TemplateHash != sha256Hex(tpl.Instructions) {
		t.Fatalf("stored hash: %q", row.TemplateHash)
	}
	// Explicit matching instructions also record a full apply.
	match, err := s.CreateBot(t.Context(), bot.Patch{Name: new("Match"), TemplateID: new("assistant"), Instructions: new(tpl.Instructions)})
	if err != nil {
		t.Fatal(err)
	}
	if match.TemplateVersion != tpl.Version || match.TemplateCustomized {
		t.Fatalf("matching create: %+v", match)
	}
	// Explicit different instructions link without applying.
	other, err := s.CreateBot(t.Context(), bot.Patch{Name: new("Other"), TemplateID: new("assistant"), Instructions: new("mine")})
	if err != nil {
		t.Fatal(err)
	}
	if other.Instructions != "mine" || other.TemplateVersion != 0 || !other.TemplateCustomized || other.TemplateUpdateAvailable {
		t.Fatalf("explicit create: %+v", other)
	}
}

func TestTemplateCreateValidatesTemplateID(t *testing.T) {
	t.Parallel()
	s, _, closeDB := newTemplateTestService(t)
	defer closeDB()
	created, err := s.CreateBot(t.Context(), bot.Patch{Name: new("T")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateBot(t.Context(), bot.Patch{Name: new("Bad"), TemplateID: new("missing")}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("unknown template: %v", err)
	}
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateActionLink, TemplateID: "missing"}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("unknown link template: %v", err)
	}
	if _, err := s.UpdateTemplate(t.Context(), created.ID, bot.TemplateRequest{Action: bot.TemplateAction("wat")}); !errors.Is(err, bot.ErrInvalid) {
		t.Fatalf("unknown action: %v", err)
	}
}

func TestTemplateOrdinaryEditPreservesLink(t *testing.T) {
	t.Parallel()
	s, _, closeDB := newTemplateTestService(t)
	defer closeDB()
	created, err := s.CreateBot(t.Context(), bot.Patch{Name: new("T"), TemplateID: new("assistant")})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SaveBot(t.Context(), created.ID, bot.Bot{Name: "Renamed", Instructions: "custom text"}, bot.SaveOptions{}); err != nil {
		t.Fatal(err)
	}
	b, err := s.Bot(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "Renamed" || b.Instructions != "custom text" || b.TemplateID != "assistant" || b.TemplateVersion == 0 {
		t.Fatalf("ordinary edit wiped the link: %+v", b)
	}
	if !b.TemplateCustomized {
		t.Fatalf("edited instructions must be customized: %+v", b)
	}
}

func TestTemplateCoordinatorReadOnly(t *testing.T) {
	t.Parallel()
	s, q, closeDB := newTemplateTestService(t)
	defer closeDB()
	// Creating a Project creates the shared Coordinator bot.
	if _, err := s.CreateProject(t.Context(), nil, bot.ProjectPatch{Name: new("P")}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.GetBot(t.Context(), "coordinator"); err != nil {
		t.Fatal(err)
	}
	for _, action := range []bot.TemplateRequest{
		{Action: bot.TemplateActionLink, TemplateID: "assistant"},
		{Action: bot.TemplateActionUnlink},
		{Action: bot.TemplateActionApply, TemplateID: "assistant", ExpectedVersion: 1, ExpectedInstructionsHash: sha256Hex("")},
	} {
		if _, err := s.UpdateTemplate(t.Context(), "coordinator", action); !errors.Is(err, db.ErrCoordinatorReadOnly) {
			t.Fatalf("coordinator %s: %v", action.Action, err)
		}
	}
}
