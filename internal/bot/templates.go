package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/vaayne/dex/internal/change"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/prompts"
)

// ErrConflict means that a bot template mutation lost a race or broke a precondition.
var ErrConflict = errors.New("bot template conflict")

// TemplateAction selects one bot template mutation for UpdateTemplate.
type TemplateAction string

const (
	TemplateActionLink   TemplateAction = "link"
	TemplateActionUnlink TemplateAction = "unlink"
	TemplateActionApply  TemplateAction = "apply"
)

// TemplateRequest is one bot template mutation. ExpectedVersion and
// ExpectedInstructionsHash protect apply from concurrent edits.
type TemplateRequest struct {
	Action                   TemplateAction
	TemplateID               string
	ExpectedVersion          int
	ExpectedInstructionsHash string
}

// sha256Hex returns the lowercase SHA-256 hex digest of s.
func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// templateView computes the read-only template metadata of one stored bot row
// against a template catalog. It is pure so catalog upgrades (v1 -> v2) stay
// unit-testable without a service or database.
//
// Status semantics (see T-357 plan Revision 3, Part 4):
//   - Linked without applying (template_version == 0): the UI shows
//     "Not yet applied · vN available" and templateUpdateAvailable stays false.
//   - Applied at vN with catalog vM > N: templateUpdateAvailable is true and the
//     UI shows "Update available vN → vM".
//
// So TemplateUpdateAvailable is true only when the link was actually applied at
// a positive version and the catalog moved past it. A row linked but never
// applied (version 0) is "not yet applied", not "update available".
func templateView(row sqlc.Bot, catalog []prompts.BotTemplate) (latest int, customized, updateAvailable bool) {
	return TemplateStatus(row.TemplateID, row.Instructions, int(row.TemplateVersion), row.TemplateHash, catalog)
}

// TemplateStatus computes the read-only template metadata for stored template
// columns against a template catalog. It is pure so catalog upgrades
// (v1 -> v2) stay unit-testable without a service or database. See templateView
// for the status semantics.
func TemplateStatus(templateID, instructions string, templateVersion int, templateHash string, catalog []prompts.BotTemplate) (latest int, customized, updateAvailable bool) {
	if templateID == "" {
		return 0, false, false
	}
	tpl, found := lookupTemplate(catalog, templateID)
	if !found {
		return 0, false, false
	}
	latest = tpl.Version
	// Linked without applying stores an empty hash; instructions edited after
	// applying no longer match the stored template hash.
	customized = templateHash == "" || sha256Hex(instructions) != templateHash
	updateAvailable = templateVersion > 0 && tpl.Version > templateVersion
	return latest, customized, updateAvailable
}

// applyTemplateView fills the read-only template fields of one Bot view.
func applyTemplateView(b *Bot, row sqlc.Bot, catalog []prompts.BotTemplate) {
	b.InstructionsHash = sha256Hex(row.Instructions)
	b.TemplateID = row.TemplateID
	b.TemplateVersion = int(row.TemplateVersion)
	b.TemplateLatestVersion, b.TemplateCustomized, b.TemplateUpdateAvailable = templateView(row, catalog)
}

// templateColumnsForCreate resolves the template columns for a new bot.
// instructions == nil means the caller omitted instructions and copies the
// template; an explicit value keeps the user's text and only links.
func templateColumnsForCreate(catalog []prompts.BotTemplate, templateID string, instructions *string) (tpl prompts.BotTemplate, linked bool, version int, hash string, err error) {
	if templateID == "" {
		return prompts.BotTemplate{}, false, 0, "", nil
	}
	tpl, ok := lookupTemplate(catalog, templateID)
	if !ok {
		return prompts.BotTemplate{}, false, 0, "", fmt.Errorf("%w: unknown bot template %q", ErrInvalid, templateID)
	}
	if instructions == nil {
		// Copy the template instructions and record a full apply.
		return tpl, true, tpl.Version, sha256Hex(tpl.Instructions), nil
	}
	// Explicit instructions: keep the user's text. A full match counts as
	// applied; anything else links without applying (version 0, empty hash).
	if *instructions == tpl.Instructions {
		return tpl, true, tpl.Version, sha256Hex(tpl.Instructions), nil
	}
	return tpl, true, 0, "", nil
}

// lookupTemplate finds a template in a catalog by exact ID.
func lookupTemplate(catalog []prompts.BotTemplate, id string) (prompts.BotTemplate, bool) {
	for _, tpl := range catalog {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return prompts.BotTemplate{}, false
}

// UpdateTemplate applies one template mutation (link, unlink, apply) to a bot.
// apply is unified for upgrading to a newer template version and restoring the
// default instructions; expectedVersion and expectedInstructionsHash keep a
// stale client from silently overwriting concurrent edits.
func (s *Service) UpdateTemplate(ctx context.Context, id string, req TemplateRequest) (Bot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	oldRow, err := s.writableBot(ctx, id)
	if err != nil {
		return Bot{}, err
	}
	catalog := prompts.Templates()
	switch req.Action {
	case TemplateActionLink:
		tpl, ok := lookupTemplate(catalog, req.TemplateID)
		if !ok {
			return Bot{}, fmt.Errorf("%w: unknown bot template %q", ErrInvalid, req.TemplateID)
		}
		// Linking never overwrites bot.Instructions. A full match records an
		// applied link; different instructions link without applying.
		version, hash := 0, ""
		if oldRow.Instructions == tpl.Instructions {
			version, hash = tpl.Version, sha256Hex(tpl.Instructions)
		}
		row, err := s.q.UpdateBotTemplate(ctx, sqlc.UpdateBotTemplateParams{
			Instructions: oldRow.Instructions, TemplateID: tpl.ID, TemplateVersion: int64(version), TemplateHash: hash, ID: id,
		})
		if err != nil {
			return Bot{}, err
		}
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
		return s.settingsView(ctx, row)
	case TemplateActionUnlink:
		row, err := s.q.UpdateBotTemplate(ctx, sqlc.UpdateBotTemplateParams{
			Instructions: oldRow.Instructions, ID: id,
		})
		if err != nil {
			return Bot{}, err
		}
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
		return s.settingsView(ctx, row)
	case TemplateActionApply:
		if oldRow.TemplateID == "" || oldRow.TemplateID != req.TemplateID {
			return Bot{}, fmt.Errorf("%w: bot is not linked to template %q", ErrConflict, req.TemplateID)
		}
		tpl, ok := lookupTemplate(catalog, req.TemplateID)
		if !ok {
			return Bot{}, fmt.Errorf("%w: unknown bot template %q", ErrInvalid, req.TemplateID)
		}
		if req.ExpectedVersion != tpl.Version {
			return Bot{}, fmt.Errorf("%w: template %q is at version %d, not %d", ErrConflict, tpl.ID, tpl.Version, req.ExpectedVersion)
		}
		if req.ExpectedInstructionsHash == "" || req.ExpectedInstructionsHash != sha256Hex(oldRow.Instructions) {
			return Bot{}, fmt.Errorf("%w: instructions changed since the preview; refresh and retry", ErrConflict)
		}
		row, err := s.q.UpdateBotTemplate(ctx, sqlc.UpdateBotTemplateParams{
			Instructions: tpl.Instructions, TemplateID: tpl.ID, TemplateVersion: int64(tpl.Version), TemplateHash: sha256Hex(tpl.Instructions), ID: id,
		})
		if err != nil {
			return Bot{}, err
		}
		s.Changes.Publish(change.TopicBots, change.TopicBoard)
		return s.settingsView(ctx, row)
	default:
		return Bot{}, fmt.Errorf("%w: unknown template action %q", ErrInvalid, req.Action)
	}
}
