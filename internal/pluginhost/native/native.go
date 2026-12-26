// Package native defines the in-process hooks for trusted, compiled plugins.
package native

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json/jsontext"
	"errors"
	"time"

	"github.com/vaayne/dex/internal/event"
)

// A Plugin is registered by the binary. Uploaded scripts cannot supply these hooks.
type Plugin struct {
	Manifest      []byte
	Migrations    embed.FS
	Validate      func(config map[string]any, previous string) error
	Notifications func(context.Context, string, sql.NullString, map[string]string) (CursorUpdate, error)
	Poll          func(context.Context, string, string, map[string]any, map[string]string, sql.NullString) (Page, error)
	Tool          func(context.Context, Access, string, map[string]any) (Result, error)
	Terms         Terms
	Execute       func(context.Context, string, jsontext.Value, Authorize) string
}

// SQL binds the plugin's generated queries to the host transaction. Compiled
// plugins are trusted code. This interface does not restrict SQL statements.
type SQL interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	PrepareContext(context.Context, string) (*sql.Stmt, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Account struct {
	ID, Name, Config string
}

type Access struct {
	List func(offset int64) ([]Account, error)
	Open func(id string) (Account, SQL, error)
}

type Result struct {
	Content, Preview string
	Payload          jsontext.Value
}

// Authorize checks the frozen account and grant, then checks plugin data
// in the same snapshot. Only a claimed action can request credentials.
type Authorize func(context.Context, func(Account, SQL) error) (map[string]string, error)

type Terms struct {
	Label, Declined, Expired, Unknown string
	Lifetime                          time.Duration
}

type Approval struct {
	Terms
	Run func(ctx context.Context, bot, preview, payload string) string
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
	Save func(context.Context, SQL) error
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
