// Package webhook converts signed deliveries from a generic source into Events.
// A source can be any service that signs a normalized JSON event, for example a calendar bridge.
package webhook

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/recally-io/dex/internal/event"
	"github.com/recally-io/dex/internal/plugin"
)

// MaxPayload is the maximum size of one delivery.
const MaxPayload = 2 << 20

var (
	// ErrSignature means the delivery does not have a valid SHA-256 signature.
	ErrSignature = errors.New("invalid webhook signature")
	// ErrPayload means the delivery is not a valid normalized event.
	ErrPayload = errors.New("invalid webhook payload")
)

// AuthorClass marks events from a signed generic source. The source has no per-author identity.
const AuthorClass = "SOURCE"

// Rule is the source rule for events that match no Task.
type Rule struct {
	// TaskBotID creates a Task under this bot for an unmatched event with exactly one object.
	TaskBotID string
	// HoldUnmatched keeps other unmatched events for the owner.
	HoldUnmatched bool
}

// Namespace comes from the configured source ID, never from the payload,
// so a source cannot write into the objects of another source.
func Namespace(sourceID string) string { return "webhook/" + sourceID }

type payload struct {
	Type       string         `json:"type"`
	ChangeKey  string         `json:"changeKey"`
	Objects    []event.Object `json:"objects"`
	Revision   string         `json:"revision"`
	Title      string         `json:"title"`
	Content    string         `json:"content"`
	SourceURL  string         `json:"sourceUrl"`
	OccurredAt time.Time      `json:"occurredAt"`
}

// Accept verifies a delivery and commits its event before it returns the receipt.
// The delivery ID is the receipt key, so a retry of the same delivery is a duplicate.
func Accept(ctx context.Context, store *event.Service, sourceID string, secret []byte, delivery, signature string, body []byte, rule Rule) (event.Receipt, error) {
	if len(body) > MaxPayload || delivery == "" {
		return event.Receipt{}, ErrPayload
	}
	if !plugin.ValidSignature(secret, signature, body) {
		return event.Receipt{}, ErrSignature
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return event.Receipt{}, errors.Join(ErrPayload, err)
	}
	title := strings.TrimSpace(p.Title)
	if len(p.Objects) == 0 || utf8.RuneCountInString(title) > 160 || p.SourceURL != "" && !strings.HasPrefix(p.SourceURL, "https://") {
		return event.Receipt{}, ErrPayload
	}
	entry := event.Event{
		Namespace: Namespace(sourceID), ReceiptKey: "delivery:" + delivery, ChangeKey: p.ChangeKey, Type: p.Type,
		Objects: p.Objects, Revision: p.Revision, Content: p.Content, SourceURL: p.SourceURL, OccurredAt: p.OccurredAt.UnixMilli(),
		TaskBotID: rule.TaskBotID, Title: cmp.Or(title, p.Type),
		AuthorAssociation: AuthorClass, CreateTask: true, ResolveWait: true, HoldUnmatched: rule.HoldUnmatched, HoldConflicts: true,
	}
	return store.Accept(ctx, entry)
}
