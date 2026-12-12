// Package pluginhost installs and runs JS plugins: Triggers, Tools, and the task.changed Hook.
// Only the host commits effects.
package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/MichaelKinsy/PiG/codemode"
	"github.com/recally-io/dex/internal/api"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/event"
	tasktools "github.com/recally-io/dex/internal/task/tools"
	"github.com/recally-io/dex/internal/vault"
)

var (
	ErrInvalid     = errors.New("invalid plugin request")
	ErrConflict    = errors.New("plugin package or permissions changed; review the package again")
	ErrUnavailable = errors.New("the plugin host is unavailable on this platform")
)

// Service owns the installed packages, Sources, and their runtime.
type Service struct {
	db       *sql.DB
	q        *sqlc.Queries
	events   *event.Service
	vault    *vault.Store
	sandbox  *codemode.Sandbox
	builtins map[string]bundle
	// fetchClient sends dex.fetch requests after the origin check.
	fetchClient *http.Client
	now         func() time.Time
	// receipts commits tool results with the Task tool receipts. toolsChanged reloads Bot tools.
	receipts     *tasktools.Service
	toolsChanged func(botID string)
	// hookRetry is the first retry delay of a failed Hook call. Only the Hook worker uses hookDelays.
	hookRetry  time.Duration
	hookWake   chan struct{}
	hookDelays map[string]hookDelay
	// Orders management writes and the short webhook snapshot that reads the vault.
	// Never hold this lock while reading a request body or running a VM.
	mu sync.RWMutex
}

// New starts the host. A nil client gives dex.fetch a client that connects only to public
// addresses. Tests pass a client for a local upstream server.
func New(conn *sql.DB, events *event.Service, credentials *vault.Store, dataDir string, builtins []Builtin, client *http.Client) (*Service, error) {
	s := &Service{
		db: conn, q: sqlc.New(conn), events: events, vault: credentials, builtins: make(map[string]bundle, len(builtins)), fetchClient: client, now: time.Now,
		hookRetry: HookRetry, hookWake: make(chan struct{}, 1), hookDelays: map[string]hookDelay{},
	}
	if s.fetchClient == nil {
		s.fetchClient = newFetchClient()
	}
	for _, b := range builtins {
		archive, err := b.zip()
		if err != nil {
			return nil, err
		}
		pkg, err := unpack(archive)
		if err != nil {
			return nil, fmt.Errorf("built-in plugin: %w", err)
		}
		name := pkg.view.Manifest.Name
		if _, exists := s.builtins[name]; exists {
			return nil, fmt.Errorf("duplicate built-in plugin %q", name)
		}
		s.builtins[name] = pkg
	}
	if runtime.GOOS != "ios" {
		var err error
		// The global reads s.fetchClient at call time, so a test can replace it after New.
		s.sandbox, err = newSandbox(dataDir, func(ctx context.Context, origins []string, a fetchRequest) (fetchResponse, error) {
			return fetch(ctx, s.fetchClient, origins, a)
		})
		if err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Service) Close() error {
	if s.available() {
		return s.sandbox.Close()
	}
	return nil
}

// SetHookRetry sets the first retry delay of a failed Hook call. Call it before RunHooks.
func (s *Service) SetHookRetry(d time.Duration) {
	if s != nil && d > 0 {
		s.hookRetry = d
	}
}

func (s *Service) available() bool { return s != nil && s.sandbox != nil }

func (s *Service) require() error {
	if !s.available() {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) loadPackage(input api.PluginPackageInput) (bundle, error) {
	if (input.Builtin == nil) == (input.Package == nil) {
		return bundle{}, invalid("select one built-in or upload one ZIP")
	}
	if input.Builtin != nil {
		pkg, ok := s.builtins[*input.Builtin]
		if !ok {
			return bundle{}, sql.ErrNoRows
		}
		return pkg, nil
	}
	archive, err := decodeBase64(*input.Package, maxZip)
	if err != nil {
		return bundle{}, invalid("invalid ZIP data or upload size")
	}
	pkg, err := unpack(archive)
	if err != nil {
		return bundle{}, invalid(err.Error())
	}
	return pkg, nil
}

func installed(row sqlc.GetInstalledPluginRow) (api.InstalledPlugin, error) {
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return api.InstalledPlugin{}, err
	}
	config, err := decodeConfig(row.Config)
	out := api.InstalledPlugin{Digest: row.Digest, Manifest: m, Permissions: permissions(m), Enabled: row.Enabled != 0, Config: config}
	// A Hook has state after its first enable.
	if hasHook(m) && row.HookCursor.Valid {
		out.Hook = &api.PluginHookState{EntryId: row.HookCursor.Int64, Failures: int(row.HookFailures), LastError: row.HookError}
	}
	return out, err
}

func sourceView(row sqlc.PluginSource) (api.PluginSource, error) {
	config, err := decodeConfig(row.Config)
	p := api.PluginSource{
		Id: row.ID, Name: row.Name, Enabled: row.Enabled != 0, Config: config, TaskBotId: row.TaskBotID, HoldUnmatched: row.HoldUnmatched != 0,
		HookPath: "/hooks/" + row.ID, LastError: row.LastError,
	}
	if row.LastRun.Valid {
		p.LastRun = new(row.LastRun.Int64)
	}
	return p, err
}

func decodeConfig(data string) (cfg api.PluginConfig, err error) {
	err = json.Unmarshal([]byte(data), &cfg)
	return cfg, err
}

func mergeConfig(wide, narrow api.PluginConfig) api.PluginConfig {
	merged := maps.Clone(wide)
	maps.Copy(merged, narrow)
	return merged
}

func checkConfig(m api.PluginManifest, config api.PluginConfig) error {
	if config == nil {
		return errors.New("config must be an object")
	}
	schema, err := configSchema(m.Config.Schema)
	if err != nil {
		return err
	}
	return schema.Validate(map[string]any(config))
}

func (s *Service) saveSource(ctx context.Context, name, id string, settings api.PluginSourceSettings) (api.PluginSource, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := s.q.GetInstalledPlugin(ctx, name)
	if err != nil {
		return api.PluginSource{}, err
	}
	plugin, err := installed(row)
	if err != nil {
		return api.PluginSource{}, err
	}
	settings.Name = strings.TrimSpace(settings.Name)
	if settings.Name == "" || utf8.RuneCountInString(settings.Name) > 160 || settings.Config == nil {
		return api.PluginSource{}, invalid("enter a Source name up to 160 characters and a config object")
	}
	if err := checkConfig(plugin.Manifest, mergeConfig(plugin.Config, settings.Config)); err != nil {
		return api.PluginSource{}, invalid(err.Error())
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return api.PluginSource{}, err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if settings.TaskBotId != "" {
		if err := q.LockBotWriter(ctx); err != nil {
			return api.PluginSource{}, err
		}
		exists, err := q.BotExists(ctx, settings.TaskBotId)
		if err != nil {
			return api.PluginSource{}, err
		}
		if !exists {
			return api.PluginSource{}, invalid("select an existing Bot for new Tasks")
		}
	}

	config, err := json.Marshal(settings.Config)
	if err != nil {
		return api.PluginSource{}, err
	}
	var source sqlc.PluginSource
	if id == "" {
		source, err = q.CreatePluginSource(ctx, sqlc.CreatePluginSourceParams{
			ID: uuid.NewV4().String(), PluginName: name, Name: settings.Name, Enabled: flag(settings.Enabled), Config: string(config),
			TaskBotID: settings.TaskBotId, HoldUnmatched: flag(settings.HoldUnmatched),
		})
	} else {
		source, err = q.UpdatePluginSource(ctx, sqlc.UpdatePluginSourceParams{
			ID: id, PluginName: name, Name: settings.Name, Enabled: flag(settings.Enabled), Config: string(config),
			TaskBotID: settings.TaskBotId, HoldUnmatched: flag(settings.HoldUnmatched),
		})
	}
	if err != nil {
		return api.PluginSource{}, err
	}
	if err := tx.Commit(); err != nil {
		return api.PluginSource{}, err
	}
	// The tool arguments list the enabled Sources.
	s.notifyTools(ctx, name)
	return sourceView(source)
}

func invalid(message string) error { return fmt.Errorf("%w: %s", ErrInvalid, message) }

func flag(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func affected(n int64, err error) error {
	if err == nil && n == 0 {
		return sql.ErrNoRows
	}
	return err
}

func credentialName(id string) string { return "plugin-source/" + id }

func (s *Service) sourceSecrets(ctx context.Context, id string) (map[string]string, error) {
	value, err := s.vault.Credential(ctx, credentialName(id))
	values := map[string]string{}
	if err != nil || value == "" {
		return values, err
	}
	if err := json.Unmarshal([]byte(value), &values); err != nil {
		return nil, errors.New("invalid Source credentials in vault")
	}
	return values, nil
}

// commitWithCredentials writes the business rows and the credential changes in one transaction.
// A nil value deletes the credential.
func (s *Service) commitWithCredentials(ctx context.Context, changes map[string]*string, write func(*sqlc.Queries) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	q := s.q.WithTx(tx)
	if err := write(q); err != nil {
		return err
	}
	for name, value := range changes {
		if value == nil {
			err = vault.DeleteCredentials(ctx, q, name)
		} else {
			err = s.vault.PutCredential(ctx, q, name, *value)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
