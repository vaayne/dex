// Package pluginhost installs and runs JS plugins: Sources and Tools.
// Only the host commits effects.
package pluginhost

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/Pi-in-Go/PiG/codemode"
	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
	tasktools "github.com/vaayne/dex/internal/task/tools"
	"github.com/vaayne/dex/internal/vault"
	"github.com/vaayne/dex/internal/vmbudget"
	"github.com/vaayne/dex/plugins"
)

// DefaultBuiltins returns the embedded built-in plugins discovered from plugins/.
func DefaultBuiltins() []Builtin {
	files := plugins.Builtins()
	out := make([]Builtin, 0, len(files))
	for _, f := range files {
		out = append(out, Builtin{Source: f.Source})
	}
	return out
}

var (
	ErrInvalid     = errors.New("invalid plugin request")
	ErrConflict    = errors.New("plugin package or permissions changed; review the package again")
	ErrUnavailable = errors.New("the plugin host is unavailable on this platform")
)

// Service owns the installed packages, Sources, and their runtime.
type Service struct {
	logs                   pluginLogs
	data                   *DataStore
	EventSessionModelReady func(context.Context, string, int64) error
	db                     *sql.DB
	q                      *sqlc.Queries
	events                 *event.Service
	vault                  *vault.Store
	sandbox                *codemode.Sandbox
	inspectSandbox         *codemode.Sandbox
	builtins               map[string]bundle
	builtinSources         map[string]string
	sourceDir              string
	sourceRoot             *os.Root
	draftMu                sync.RWMutex
	reloads                map[string]api.PluginReloadStatus // Protected by mu.
	stopSources            func() error
	// fetchClient sends dex.fetch requests after the origin check.
	fetchClient *http.Client
	now         func() time.Time
	// receipts commits tool results with the Task tool receipts. toolsChanged reloads Bot tools.
	receipts     *tasktools.Service
	toolsChanged func(botID string)
	approveTool  toolApprover
	pollMu       sync.Mutex
	// Orders management writes and the short webhook snapshot that reads the vault.
	// Never hold this lock while reading a request body or running a VM.
	mu sync.RWMutex
}

// New starts the host. A nil client gives dex.fetch a client that connects only to public
// addresses. Tests pass a client for a local upstream server.
func New(ctx context.Context, conn *sql.DB, events *event.Service, credentials *vault.Store, dataDir string, builtins []Builtin, client *http.Client) (*Service, error) {
	s := &Service{
		reloads: make(map[string]api.PluginReloadStatus),
		data:    NewDataStore(conn, dataDir, DataLimits{}),
		db:      conn, q: sqlc.New(conn), events: events, vault: credentials, builtins: make(map[string]bundle, len(builtins)), fetchClient: client, now: time.Now,
		builtinSources: make(map[string]string), sourceDir: filepath.Join(dataDir, "plugins"),
	}
	if s.fetchClient == nil {
		s.fetchClient = newFetchClient()
	}
	if runtime.GOOS != "ios" {
		opts := vmbudget.PluginOptions(dataDir)
		opts.TimeoutMs = float64(inspectionTimeout.Milliseconds())
		opts.MemoryLimitBytes = 16 << 20
		inspectionSlots := make(chan struct{}, 2)
		opts.AcquireWorker = func() (func(), error) {
			select {
			case inspectionSlots <- struct{}{}:
				return func() { <-inspectionSlots }, nil
			default:
				return nil, vmbudget.ErrFull
			}
		}
		var err error
		s.inspectSandbox, err = codemode.NewSandbox(opts)
		if err != nil {
			return nil, err
		}
		// The global reads s.fetchClient at call time, so a test can replace it after New.
		s.sandbox, err = s.newSandbox(dataDir, func(ctx context.Context, info callInfo, a fetchRequest) (fetchResponse, error) {
			return fetch(ctx, s.fetchClient, info, a)
		})
		if err != nil {
			_ = s.inspectSandbox.Close()
			return nil, err
		}
	}
	for _, b := range builtins {
		var pkg bundle
		if len(b.Source) != 0 {
			if s.inspectSandbox == nil {
				continue
			}
			compiled, err := s.compileSource(ctx, "index.ts", map[string]string{"index.ts": string(b.Source)})
			if err != nil {
				_ = s.Close()
				return nil, fmt.Errorf("compile built-in plugin: %w", err)
			}
			archive, err := (Builtin{Manifest: compiled.manifest, Script: compiled.script}).zip()
			if err != nil {
				_ = s.Close()
				return nil, err
			}
			compiled.archive = archive
			pkg = compiled
			s.builtinSources[pkg.view.Manifest.Name] = string(b.Source)
		} else {
			archive, err := b.zip()
			if err != nil {
				_ = s.Close()
				return nil, err
			}
			var errUnpack error
			pkg, errUnpack = unpack(archive)
			if errUnpack != nil {
				_ = s.Close()
				return nil, fmt.Errorf("built-in plugin: %w", errUnpack)
			}
		}
		name := pkg.view.Manifest.Name
		if _, exists := s.builtins[name]; exists {
			_ = s.Close()
			return nil, fmt.Errorf("duplicate built-in plugin %q", name)
		}
		s.builtins[name] = pkg
	}
	if s.available() && conn != nil {
		if err := s.upgradeLegacy(ctx); err != nil {
			_ = s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Service) Close() error {
	if s.available() {
		var err error
		if s.stopSources != nil {
			err = s.stopSources()
		}
		return errors.Join(err, s.sandbox.Close(), s.inspectSandbox.Close())
	}
	return nil
}

func (s *Service) available() bool { return s != nil && s.sandbox != nil }

func (s *Service) require() error {
	if !s.available() {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) loadPackage(ctx context.Context, input api.PluginPackageInput) (bundle, error) {
	if input.Builtin != nil {
		if input.Entry != nil || input.Files != nil {
			return bundle{}, invalid("select a built-in or provide source files")
		}
		pkg, ok := s.builtins[*input.Builtin]
		if !ok {
			return bundle{}, sql.ErrNoRows
		}
		return pkg, nil
	}
	if input.Entry == nil || input.Files == nil {
		return bundle{}, invalid("provide an entry and source files")
	}
	pkg, err := s.compileSource(ctx, *input.Entry, *input.Files)
	if err != nil {
		return bundle{}, invalid(err.Error())
	}
	if _, reserved := s.builtins[pkg.view.Manifest.Name]; reserved {
		return bundle{}, invalid("the name belongs to a built-in plugin")
	}
	return pkg, nil
}

func (s *Service) installed(ctx context.Context, row sqlc.GetInstalledPluginRow) (api.InstalledPlugin, error) {
	m, err := parseManifest([]byte(row.Manifest))
	if err != nil {
		return api.InstalledPlugin{}, err
	}
	out := api.InstalledPlugin{Digest: row.Digest, Manifest: m, Permissions: permissions(m)}
	if m.Sources != nil {
		out.Sources = &api.PluginModuleStatus{Enabled: row.SourcesEnabled != 0}
	}
	if m.Tools != nil {
		config, err := decodeConfig(row.ToolsConfig)
		if err != nil {
			return out, err
		}
		secrets, err := s.pluginCredentials(ctx, toolsCredentialName(row.Name))
		if err != nil {
			return out, err
		}
		out.Tools = &api.PluginToolsStatus{
			Enabled: row.ToolsEnabled != 0, Config: config,
			ConfiguredSecrets: configuredSecrets(m.Tools.Config.Secrets, secrets),
		}
		if identity, ok := config["identity"].(string); ok && identity != "" {
			out.Tools.Identity = new(identity)
		}
	}
	return out, nil
}

func decodeConfig(data string) (cfg api.PluginConfig, err error) {
	err = json.Unmarshal([]byte(data), &cfg)
	return cfg, err
}

func checkConfig(schemaConfig api.PluginConfig, config api.PluginConfig) error {
	if config == nil {
		return errors.New("config must be an object")
	}
	schema, err := configSchema(schemaConfig)
	if err != nil {
		return errors.New("cannot compile the module configuration schema")
	}
	if schema.Validate(map[string]any(config)) != nil {
		return errors.New("config does not match the module schema")
	}
	return nil
}

func configuredSecrets(declared []string, secrets map[string]string) []string {
	out := []string{}
	for _, name := range declared {
		if secrets[name] != "" {
			out = append(out, name)
		}
	}
	return out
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
	return s.pluginCredentials(ctx, credentialName(id))
}

func (s *Service) pluginCredentials(ctx context.Context, name string) (map[string]string, error) {
	value, err := s.vault.Credential(ctx, name)
	values := map[string]string{}
	if err != nil || value == "" {
		return values, err
	}
	if err := json.Unmarshal([]byte(value), &values); err != nil {
		return nil, errors.New("invalid plugin credentials in vault")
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

func (s *Service) isBuiltin(state sqlc.GetSourceStateRow, name string) bool {
	pkg, ok := s.builtins[name]
	return ok && state.Source.PluginName == name && pkg.view.Digest == state.Digest
}
