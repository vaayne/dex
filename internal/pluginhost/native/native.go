// Package native defines the in-process hooks for trusted, compiled plugins.
package native

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"errors"
	"time"

	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/event"
)

// A Plugin is registered by the binary. Uploaded scripts cannot supply these hooks.
type Plugin struct {
	Manifest []byte
	Bind     func(Host) Handlers
}

type Host struct {
	Queries     *sqlc.Queries
	Credentials func(context.Context, sqlc.EventSubscription) (map[string]any, map[string]string, error)
	Ask         func(context.Context, engine.TaskContext, string, string) error
}

type Handlers struct {
	Validate      func(map[string]any, sqlc.EventSubscription) error
	Notifications func(context.Context, sqlc.EventSubscription, map[string]string) (CursorUpdate, error)
	Poll          func(context.Context, sqlc.EventSubscription, map[string]any, map[string]string, sql.NullString) (Page, error)
	Tool          func(context.Context, engine.TaskContext, string, map[string]any) (string, error)
	Approval      Approval
}

// Approval runs only after the host claims a committed Owner answer.
type Approval struct {
	Label, Declined, Expired, Unknown string
	Lifetime                          time.Duration
	Run                               func(context.Context, sqlc.Question) string
}

// CursorUpdate merges the probe with the latest cursor inside the settings transaction.
type CursorUpdate func(sql.NullString) (sql.NullString, error)

var ErrConflict = errors.New("plugin configuration changed")
var ErrInvalid = errors.New("invalid plugin request")

type Page struct {
	Events []Event
	Cursor jsontext.Value
	Again  bool
	// Save writes the archive in the same transaction as the Events and cursor.
	Save func(context.Context, *sqlc.Queries) error
}

type Event struct {
	Type       string         `json:"type"`
	ChangeKey  string         `json:"changeKey"`
	Objects    []event.Object `json:"objects"`
	Revision   string         `json:"revision"`
	Title      string         `json:"title"`
	Summary    string         `json:"summary"`
	URL        string         `json:"url"`
	OccurredAt string         `json:"occurredAt"`
	// Author is upstream data for the Timeline. It grants no right.
	Author *struct {
		Login       string `json:"login"`
		Association string `json:"association"`
	} `json:"author"`
}
