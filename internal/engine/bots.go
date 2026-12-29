package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/harness"
	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
	storage "github.com/vaayne/dex/harness/durable/storage/sqlite"
	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/runner"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/vault"
	"github.com/vaayne/dex/internal/vmbudget"
)

var botIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type botOpening struct {
	done      chan struct{}
	cancel    context.CancelFunc
	resetting bool
}

type botResources struct {
	harness   harness.Harness
	store     durable.Storage
	loaded    *loadedExtensions
	execStamp string
	envs      *environments
	cli       cliCatalog
	// plugins names the installed plugin extensions of the Bot.
	plugins []string
}

type activityRecord struct {
	lastActivityAt int64
	toolStarted    map[string]int64
	runningTools   []RunningTool
}

// Activity is the in-memory activity snapshot for already-open conversations.
// It never opens a Harness or execution storage.
func (a *Bots) Activity(refs []Ref) map[Ref]Activity {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make(map[Ref]Activity, min(len(refs), len(a.activity)))
	for _, ref := range refs {
		r := a.activity[ref]
		if r == nil || r.lastActivityAt == 0 {
			continue
		}
		activity := Activity{LastActivityAt: new(r.lastActivityAt), RunningTools: append([]RunningTool(nil), r.runningTools...)}
		for _, started := range r.toolStarted {
			if activity.ToolStartedAt == nil || started < *activity.ToolStartedAt {
				activity.ToolStartedAt = new(started)
			}
		}
		out[ref] = activity
	}
	return out
}

// Bots owns the native execution resources. Harnesses stay open until Close or Reload.
type Bots struct {
	Catalog             *Catalog
	config              Config
	memory              *memoryRepo
	skillStores         map[string]*skillStore
	codeSandbox         *codemode.Sandbox
	env                 *toolEnv
	vault               *vault.Store
	hostExec            bool
	mu                  sync.Mutex
	dexoarPool          *dexOARPool
	resources           map[string]*botResources
	deleted             map[string]struct{}
	activity            map[Ref]*activityRecord
	activityWatches     map[Ref]*childActivityWatch // one watch shared by live submissions
	opening             map[string]*botOpening
	recovering          map[string]map[durable.ConversationID]bool
	recoveryWithdrawals map[string][]RecoveryWithdrawal
	serial              map[Ref]chan struct{}
	paused, closed      bool
	// busy counts the operations and settlements of each resource key. Maintenance waits for
	// all keys, and a Reload waits only for the key of its bot. Work that uses no bot
	// resources counts under "".
	busy        map[string]int
	dirty       map[string]string // bot ID -> last change reason
	refused     map[string]string // bot ID -> configuration stamp that failed validation
	reloadWake  chan struct{}
	cliFailures sync.Map
	operations  sync.WaitGroup
	settlements sync.WaitGroup
	closeDone   chan struct{}
	closeErr    error
}

func New(config Config) (*Bots, error) {
	if config.DataDir == "" {
		return nil, fmt.Errorf("%w: data directory is required", ErrInvalidInput)
	}
	if config.Home == "" {
		var err error
		config.Home, err = os.UserHomeDir()
		if err != nil {
			return nil, err
		}
	}
	if config.Vault == nil && config.ChatClient == nil {
		return nil, fmt.Errorf("%w: vault is required", ErrInvalidInput)
	}
	config.BaseEnv = maps.Clone(config.BaseEnv)
	hostExec := config.ExecEnv != nil
	if config.ExecEnv == nil {
		config.ExecEnv = runner.NewLocalProvider(config.DataDir, "")
	}
	// Code mode uses PiG's embedded JavaScript sandbox. It loads on the first script.
	codeSandbox, err := codemode.NewSandbox(vmbudget.Options(config.DataDir))
	if err != nil {
		return nil, err
	}
	bots := &Bots{vault: config.Vault, hostExec: hostExec, Catalog: newCatalog(config.FakeModel, config.FakeInputSuffixes...), config: config, codeSandbox: codeSandbox, skillStores: map[string]*skillStore{}, memory: newMemoryRepo(filepath.Join(config.DataDir, "memory"), config.BaseEnv), env: newToolEnv(config.Home, config.BaseEnv, config.LoginEnv), resources: map[string]*botResources{}, deleted: map[string]struct{}{}, activity: map[Ref]*activityRecord{}, activityWatches: map[Ref]*childActivityWatch{}, recovering: map[string]map[durable.ConversationID]bool{}, opening: map[string]*botOpening{}, busy: map[string]int{}, dirty: map[string]string{}, refused: map[string]string{}, reloadWake: make(chan struct{}, 1), serial: map[Ref]chan struct{}{}, closeDone: make(chan struct{})}
	bots.Catalog.hostEnv = bots.env
	bots.Catalog.cliRunners = config.CLIRunners
	bots.Catalog.accountRemoteCLI = config.AccountRemoteCLI
	bots.Catalog.modelsDev = newModelsDevStore(config.DataDir, config.ModelsDevURL, config.FakeModel)
	bots.Catalog.onDiscoveryDone = func() {
		bots.wakeReloads()
		if config.OnModelsDiscovered != nil {
			config.OnModelsDiscovered()
		}
	}
	return bots, nil
}

// begin tracks one operation on a bot. An empty key tracks global work.
func (a *Bots) begin(key string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	if a.paused {
		return ErrMaintenance
	}
	if _, deleted := a.deleted[key]; deleted {
		return ErrItemNotFound
	}
	if slot := a.opening[key]; slot != nil && slot.resetting {
		return ErrRunnerResetting
	}
	a.trackLocked(key)
	return nil
}

// trackLocked counts one operation on key. The caller holds mu.
func (a *Bots) trackLocked(key string) {
	a.operations.Add(1)
	a.busy[key]++
}

func (a *Bots) end(key string) {
	a.mu.Lock()
	a.untrackLocked(key)
	a.mu.Unlock()
	a.operations.Done()
}

func (a *Bots) untrackLocked(key string) {
	if a.busy[key]--; a.busy[key] == 0 {
		delete(a.busy, key)
		if a.dirty[key] != "" {
			a.wakeReloads()
		}
	}
}

// settle runs fn in the background as settlement work of key. Maintenance and a Reload of key
// wait for it, because fn uses the Harness of key.
func (a *Bots) settle(key string, fn func()) {
	a.mu.Lock()
	a.busy[key]++
	a.mu.Unlock()
	a.settlements.Go(func() {
		defer func() { a.mu.Lock(); a.untrackLocked(key); a.mu.Unlock() }()
		fn()
	})
}

const botOpenTimeout = 2 * time.Minute

func warnSlow(ref Ref, stage string, attrs ...any) *time.Timer {
	start := time.Now()
	return time.AfterFunc(5*time.Second, func() {
		slog.With("agent", ref.BotID, "conversation", ref.ID, "stage", stage, "elapsed_ms", time.Since(start).Milliseconds()).Warn("slow bot operation", attrs...)
	})
}

// acquireConversation holds one operation across the wait, native lookup and
// mutation. Only a whole-Session Stop can open during maintenance: it also
// fences recovery so Resume cannot race the abort.
func (a *Bots) acquireConversation(ctx context.Context, ref Ref, wholeSessionStop bool) (harness.Conversation, func(), error) {
	var err error
	if wholeSessionStop {
		err = a.beginSessionStop(ref)
	} else {
		err = a.begin(ref.BotID)
	}
	if err != nil {
		return nil, nil, err
	}
	a.mu.Lock()
	gate := a.serial[ref]
	if gate == nil {
		gate = make(chan struct{}, 1)
		a.serial[ref] = gate
	}
	a.mu.Unlock()
	slow := warnSlow(ref, "conversation_gate")
	select {
	case <-ctx.Done():
		slow.Stop()
		a.end(ref.BotID)
		return nil, nil, ctx.Err()
	case gate <- struct{}{}:
		slow.Stop()
	}
	release := func() { <-gate; a.end(ref.BotID) }
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		release()
		return nil, nil, err
	}
	return conversation, release, nil
}

// RecoveryWithdrawal identifies an exact queued request to remove before resume.
type RecoveryWithdrawal struct {
	Ref       Ref
	RequestID string
}

func (a *Bots) Recover(ctx context.Context, refs []Ref, withdrawals ...RecoveryWithdrawal) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.closed {
		return ErrClosed
	}
	if len(a.resources) > 0 || len(a.opening) > 0 {
		return errors.New("recovery must precede opening bots")
	}
	for _, ref := range refs {
		if !botIDPattern.MatchString(ref.BotID) || ref.ID <= 0 {
			return fmt.Errorf("%w: recovery reference", ErrInvalidInput)
		}
	}
	for _, w := range withdrawals {
		if !botIDPattern.MatchString(w.Ref.BotID) || w.Ref.ID <= 0 || w.RequestID == "" {
			return fmt.Errorf("%w: recovery withdrawal", ErrInvalidInput)
		}
	}
	if len(withdrawals) > 0 && a.recoveryWithdrawals == nil {
		a.recoveryWithdrawals = map[string][]RecoveryWithdrawal{}
	}
	for _, w := range withdrawals {
		key := w.Ref.BotID
		a.recoveryWithdrawals[key] = append(a.recoveryWithdrawals[key], w)
	}
	for _, ref := range refs {
		key := ref.BotID
		if a.recovering[key] == nil {
			a.recovering[key] = map[durable.ConversationID]bool{}
		}
		a.recovering[key][durable.ConversationID(ref.ID)] = true
	}
	return nil
}

func (a *Bots) harness(ctx context.Context, botID string) (harness.Harness, error) {
	if !botIDPattern.MatchString(botID) {
		return nil, fmt.Errorf("%w: bot ID", ErrInvalidInput)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return nil, ErrClosed
		}
		if _, deleted := a.deleted[botID]; deleted {
			a.mu.Unlock()
			return nil, ErrItemNotFound
		}
		if slot := a.opening[botID]; slot != nil && slot.resetting {
			a.mu.Unlock()
			return nil, ErrRunnerResetting
		}
		if opening := a.opening[botID]; opening != nil {
			a.mu.Unlock()
			slow := warnSlow(Ref{BotID: botID}, "wait_open")
			select {
			case <-ctx.Done():
				slow.Stop()
				return nil, ctx.Err()
			case <-opening.done:
				slow.Stop()
				continue
			}
		}
		if resource := a.resources[botID]; resource != nil {
			a.mu.Unlock()
			return resource.harness, nil
		}
		if a.paused {
			a.mu.Unlock()
			return nil, ErrMaintenance
		}
		openCtx, cancel := context.WithTimeout(ctx, botOpenTimeout)
		opening := &botOpening{done: make(chan struct{}), cancel: cancel}
		a.opening[botID] = opening
		a.mu.Unlock()
		h, err := a.openAndPublish(openCtx, botID, opening, false)
		return h, a.closedDuring(ctx, err)
	}
}

// closedDuring reports ErrClosed when Close cancelled an open that the caller's own context still
// allows. Close cancels every opening slot, so the open fails with a cancellation that the caller
// did not ask for.
func (a *Bots) closedDuring(ctx context.Context, err error) error {
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	return err
}

// The opening slot owns the target until recovery finishes and Resume is safe.
func (a *Bots) openAndPublish(ctx context.Context, botID string, opening *botOpening, reload bool) (_ harness.Harness, resultErr error) {
	defer a.finishOpening(botID, opening)
	defer warnSlow(Ref{BotID: botID}, "open").Stop()
	resource, err := a.open(ctx, botID, reload)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			cleanup := context.WithoutCancel(ctx)
			resultErr = errors.Join(resultErr, resource.harness.Close(cleanup), resource.closeExtras(cleanup))
		}
	}()
	a.mu.Lock()
	withdrawals := a.recoveryWithdrawals[botID]
	a.mu.Unlock()
	for _, w := range withdrawals {
		conversation, err := resource.harness.Conversation(ctx, durable.ConversationID(w.Ref.ID))
		if err != nil {
			return nil, err
		}
		if conversation != nil {
			if _, err := withdrawNative(ctx, resource.harness, conversation, w.RequestID); err != nil {
				return nil, err
			}
		}
	}
	isolated := map[durable.ConversationID]bool{}
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return nil, ErrClosed
		}
		if err := ctx.Err(); err != nil {
			a.mu.Unlock()
			return nil, err
		}
		pending := map[durable.ConversationID]bool{}
		for id := range a.recovering[botID] {
			if !isolated[id] {
				pending[id] = true
			}
		}
		if len(pending) == 0 {
			delete(a.recovering, botID)
			delete(a.recoveryWithdrawals, botID)
			a.resources[botID] = resource
			resource.harness.Resume()
			a.mu.Unlock()
			// A machine can reconnect before the cold Harness is visible to OnOnline.
			if !reload && resource.envs != nil && resource.envs.restoreDefault {
				a.MarkRestorable(ctx, botID)
			}
			return resource.harness, nil
		}
		a.mu.Unlock()
		if err := isolateConversations(ctx, resource.harness, pending); err != nil {
			return nil, err
		}
		maps.Copy(isolated, pending)
	}
}

func (a *Bots) open(ctx context.Context, botID string, reload bool) (_ *botResources, resultErr error) {
	if err := a.Catalog.discoveryReady(); err != nil {
		return nil, err
	}
	if a.config.BotExists != nil {
		exists, err := a.config.BotExists(ctx, botID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrItemNotFound
		}
	}
	dir := filepath.Join(a.config.DataDir, "agents", botID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := a.memory.Open(ctx); err != nil {
		return nil, err
	}
	modelSessionID := func(id durable.ConversationID) string {
		// Conversation IDs are local to each bot's SQLite database.
		return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "dex:model-session:v1\x00%s\x00%d", botID, id)))
	}
	if a.config.ChatClient != nil {
		registry := harness.CreateRegistry()
		store, err := storage.Open(ctx, filepath.Join(dir, "state.sqlite"), storage.Options{})
		if err != nil {
			return nil, err
		}
		loaded, err := a.loadAccountMCP(ctx, botID)
		if err != nil {
			return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)))
		}
		cli := newCLITools()
		files := a.files(botID, nil)
		memory := a.accountFileTools(botID, a.memory.Extension(botID, cli, loaded.Vault), cli)
		uploads := a.accountFileTools(botID, accountUploads(dir), cli)
		extensions := []*Extension{
			{Name: "dex-guide", Sections: []*durable.PromptSection{cli.ExposeSection(DexGuideSection())}},
			toolSearchExtension(), a.codeModeExtension(), vaultMaskExtension(loaded.Vault),
			loaded.Extension,
			memory,
			{Name: "project-context", Sections: []*durable.PromptSection{files.projectSection()}},
			uploads, a.accountChatGrant(botID, store), automationReportPrompt(store), a.accountIntegrationTools(botID, cli),
		}
		if tools := a.mcpServerTools(botID, loaded); len(tools) > 0 {
			extensions = append(extensions, &Extension{Name: "mcp-servers", Tools: tools})
		}
		if a.config.AccountTools != nil {
			extensions = append(extensions, a.config.AccountTools(botID)...)
		}
		if a.config.AccountCLITools != nil {
			extensions = append(extensions, a.config.AccountCLITools(botID, cli)...)
		}
		extensions = append(extensions, memoryContextExtension(botID, cli, func(ctx context.Context, id durable.ConversationID) (string, error) {
			return a.source(ctx, Ref{BotID: botID, ID: int64(id)})
		}))
		var pluginNames []string
		if a.config.Extensions != nil {
			app := a.config.Extensions(ctx, ExtensionRuntime{BotID: botID, BotDir: dir, CLITools: cli})
			for _, plugin := range app.Plugins {
				if err := registry.Install(plugin); err != nil {
					return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
				}
				pluginNames = append(pluginNames, plugin.Name)
			}
		}
		if a.config.AccountCLITools != nil || len(pluginNames) > 0 {
			if err := cli.compile(); err != nil {
				return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
			}
		}
		if a.config.CLITurn != nil {
			if err := registry.Install(a.cliExtension(botID, store)); err != nil {
				return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
			}
		}
		for _, name := range []string{EventReportToolsExtension, EventResearchToolsExtension} {
			if err := registry.Install(&Extension{Name: name}); err != nil {
				return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
			}
		}
		if err := registry.Install(TaskDeliveryTools()); err != nil {
			return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
		}
		defaultExtensions := make([]*Extension, 0, len(extensions))
		for _, ext := range extensions {
			for _, tool := range ext.Tools {
				if !slices.Contains(eagerTools, tool.Name) {
					tool.Deferred = true
				}
			}
			if err := registry.Install(ext); err != nil {
				return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
			}
			switch ext.Name {
			case EventToolsExtension, EventReportToolsExtension, EventResearchToolsExtension:
				continue
			}
			defaultExtensions = append(defaultExtensions, ext)
		}
		h, err := harness.OpenHarness(ctx, store, harness.Options{
			Models: a.modelsFor(botID, store), Registry: registry,
			ModelSessionID: modelSessionID,
			Settings: func() *harness.Settings {
				return &harness.Settings{Extensions: defaultExtensions, AfterFailedRun: durable.AfterFailedRunContinue, SteeringMode: durable.QueueAll, FollowUpMode: durable.QueueAll}
			},
			Env: func(_ context.Context, target harness.EnvTarget) (durableenv.ExecutionEnv, error) {
				cwd := dir
				if target.Cwd != nil && *target.Cwd != "" {
					cwd = *target.Cwd
				}
				return &promptCwdEnv{cwd: cwd}, nil
			},
		})
		if err != nil {
			return nil, errors.Join(err, store.Close(context.WithoutCancel(ctx)), loaded.Close(context.WithoutCancel(ctx)))
		}
		return &botResources{harness: h, store: store, loaded: loaded, plugins: pluginNames,
			cli: cliCatalog{tools: cli, registry: registry.Snapshot(), defaults: extensions}}, nil
	}
	var execHandle runner.Handle
	var ownErr error
	// Reload refreshes the default workspace. A cold Harness leaves that work to its Sessions.
	if reload {
		slow := warnSlow(Ref{BotID: botID}, "reload_runner")
		execHandle, ownErr = a.config.ExecEnv.Open(ctx, botID, "")
		slow.Stop()
	}
	var execStamp string
	if execHandle != nil {
		execStamp = execHandle.Stamp()
	} else {
		execStamp, _ = a.config.ExecEnv.Stamp(ctx, botID, "")
	}
	files := a.files(botID, execHandle)
	files.defaultUnavailable = execHandle == nil
	envs := &environments{
		botID: botID, provider: a.config.ExecEnv, selected: a.sessionRunnerID, sessionID: a.config.RunnerSession, sourceID: a.config.RunnerToolSource, files: files,
		own: execHandle, ownFiles: files, ownErr: ownErr, retryStamp: execStamp, retryAfter: time.Now().Add(time.Second),
	}
	// Status does not dial the environment. Keep the reconnect signal without opening a lease.
	if !reload && envs.status(ctx, "") == "offline" {
		envs.ownErr = outbound.ErrOffline
	}
	envs.restoreDefault = envs.ownErr != nil
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, envs.close(context.WithoutCancel(ctx)))
		}
	}()
	if err := files.openSkills(ctx); err != nil {
		return nil, err
	}
	files.trySyncSkills(ctx, nil, true)
	session := func(ctx context.Context, id durable.ConversationID) (sessionEnv, error) {
		return envs.session(ctx, int64(id))
	}
	files.sessionPrompts = true
	// MCP tools are shared by all Sessions. Register them before recovery can resume.
	loaded, err := files.Load(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, loaded.Close(context.WithoutCancel(ctx)))
		}
	}()
	envs.loaded = loaded
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	registry := harness.CreateRegistry()
	cliTools := newCLITools()
	for _, tool := range loaded.Extension.Tools {
		cliTools.tools[tool] = cliMCPTool{native: tool}
	}
	code := a.codeModeExtension()
	coding := codingTools(session, a.config.BashTimeout, loaded.Vault)
	runnerCoding := runnerCodingTools(cliTools, envs, coding)
	skills := files.skillExtension(cliTools, envs, builtinSkills)
	builtins := []*Extension{
		sessionTraceExtension(botID), compactionExtension(), toolSearchExtension(),
		coding, vaultExtension(botID, loaded.Vault, cliTools), skills, code,
		loaded.Extension, a.memory.Extension(botID, cliTools, loaded.Vault),
		{Name: "project-context", Sections: []*durable.PromptSection{files.projectSection()}},
		runnerCoding,
		memoryContextExtension(botID, cliTools, func(ctx context.Context, id durable.ConversationID) (string, error) {
			return a.source(ctx, Ref{BotID: botID, ID: int64(id)})
		}),
		{Name: "mcp-server-admin", Tools: a.mcpServerTools(botID, loaded)},
		truncatedToolCallsExtension(),
	}
	var app ExtensionSet
	if a.config.Extensions != nil {
		app = a.config.Extensions(ctx, ExtensionRuntime{
			BotID: botID, BotDir: dir, Secrets: loaded.Vault, CLITools: cliTools,
			Environment: func(ctx context.Context, id int64) (ToolEnvironment, error) {
				var s sessionEnv
				var err error
				if project, ok := CLIProjectForTool(ctx); ok {
					s, err = envs.byID(ctx, project.RunnerID)
					s.ID = project.RunnerID
				} else {
					s, err = envs.session(ctx, id)
				}
				return ToolEnvironment{ID: s.ID, Vars: s.Vars, Inherit: s.Inherit, Handle: s.Handle}, err
			},
		})
	}
	store, err := storage.Open(ctx, filepath.Join(dir, "state.sqlite"), storage.Options{})
	if err != nil {
		return nil, err
	}
	defer func() {
		if resultErr != nil {
			resultErr = errors.Join(resultErr, store.Close(context.WithoutCancel(ctx)))
		}
	}()
	builtins = append(builtins, automationReportPrompt(store))
	app.Optional = append(slices.Clone(app.Optional), a.cliExtension(botID, store))
	extensions, plugins, err := app.install(registry, builtins)
	if err != nil {
		return nil, err
	}
	if err := cliTools.compile(); err != nil {
		return nil, err
	}
	cli := cliCatalog{tools: cliTools, defaults: extensions, registry: registry.Snapshot()}
	h, err := harness.OpenHarness(ctx, store, harness.Options{
		Models: a.modelsFor(botID, store), Registry: registry,
		ModelSessionID: modelSessionID,
		Settings: func() *harness.Settings {
			return &harness.Settings{Extensions: extensions, AfterFailedRun: durable.AfterFailedRunContinue, SteeringMode: durable.QueueAll, FollowUpMode: durable.QueueAll}
		},
		Env: func(envCtx context.Context, target harness.EnvTarget) (durableenv.ExecutionEnv, error) {
			agent, err := durable.Snapshot(envCtx, target.Read, harness.AgentDoc, target.ConversationID)
			if err != nil || hasCLIExtension(agent) || storedEventExtension(agent) != "" {
				return nil, err
			}
			s, err := envs.session(envCtx, int64(target.ConversationID))
			if err != nil {
				return nil, err
			}
			cwd := ""
			if target.Cwd != nil {
				cwd = *target.Cwd
			}
			exec, err := s.executionEnv(envCtx, cwd)
			if err != nil {
				return nil, err
			}
			return &sessionPromptEnv{ExecutionEnv: exec, files: s.Files, botID: botID, conversation: target.ConversationID}, nil
		},
		OnReport: func(report durable.Report) {
			slog.Error("bot execution", "agent", botID, "type", report.Kind, "error", report.Error)
		},
	})
	if err != nil {
		return nil, err
	}
	return &botResources{harness: h, store: store, loaded: loaded, execStamp: execStamp, envs: envs, cli: cli, plugins: plugins}, nil
}

// Withdrawal and abort marks commit before the paused Harness can run saved work.
func isolateConversations(ctx context.Context, h harness.Harness, isolated map[durable.ConversationID]bool) error {
	for id := range isolated {
		conversation, err := h.Conversation(ctx, id)
		if err == nil && conversation != nil {
			err = withdrawQueuedInputs(ctx, conversation)
		}
		if err != nil {
			return err
		}
	}
	state, err := h.Inspect(ctx)
	if err != nil {
		return err
	}
	for _, task := range state.Tasks {
		if isolated[task.Record.ConversationID] {
			if _, err := h.AbortTask(ctx, task.Record.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *Bots) conversation(ctx context.Context, ref Ref) (harness.Conversation, error) {
	if ref.ID <= 0 {
		return nil, fmt.Errorf("%w: conversation ID", ErrInvalidInput)
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return nil, err
	}
	conversation, err := h.Conversation(ctx, durable.ConversationID(ref.ID))
	if err != nil {
		return nil, err
	}
	if conversation == nil {
		return nil, ErrNotFound
	}
	return conversation, nil
}

func botChange(options Options) harness.AgentChange {
	if options.CLI {
		return cliChange(options.Model)
	}
	change := harness.AgentChange{Model: harness.SetTo(durable.ModelRef{Provider: options.Model.Provider, ModelID: options.Model.ModelID}), ThinkingLevel: harness.SetTo(ai.ModelThinkingLevel(options.ThinkingLevel)), Instructions: harness.Cleared[string](), Cwd: harness.Cleared[string](), Compaction: harness.Cleared[durable.CompactionSettings]()}
	if options.Cwd != "" {
		change.Cwd = harness.SetTo(options.Cwd)
	}
	if options.Instructions != "" {
		change.Instructions = harness.SetTo(options.Instructions)
	}
	return change
}

// botChange adds the project AGENTS.md from the session's execution environment.
// It reads the file at each admission so an edit applies on the next input.
func (a *Bots) botChange(ctx context.Context, ref Ref, options Options) harness.AgentChange {
	if options.CLI {
		return botChange(options)
	}
	if a.config.ChatClient != nil {
		if a.hostExec && (options.RunnerID == "" || options.RunnerID == runner.LocalID) {
			files := a.files(ref.BotID, nil)
			options.Instructions = files.instructionsContext(ctx, options.Cwd, options.Instructions)
		}
		return botChange(options)
	}
	files := a.files(ref.BotID, nil)
	if envs := a.environments(ref.BotID); envs != nil {
		// An unavailable environment has no project AGENTS.md to read; its tools fail at the call.
		s, err := envs.session(ctx, ref.ID)
		if err != nil {
			return botChange(options)
		}
		files = s.Files
	}
	options.Instructions = files.instructionsContext(ctx, options.Cwd, options.Instructions)
	return botChange(options)
}

func (a *Bots) Create(ctx context.Context, botID string, options Options) (Ref, error) {
	if err := a.begin(botID); err != nil {
		return Ref{}, err
	}
	defer a.end(botID)
	h, err := a.harness(ctx, botID)
	if err != nil {
		return Ref{}, err
	}
	// The first input reads instructions in the Session's selected environment.
	// At creation the Session does not yet have a native ID or an environment binding.
	change := botChange(options)
	conversation, err := h.CreateConversation(ctx, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}, Agent: &change})
	if err != nil {
		return Ref{}, err
	}
	return Ref{BotID: botID, ID: int64(conversation.ID())}, nil
}

// Fork copies the committed history of ref into a new native conversation, which keeps the
// source's configuration until the next admission configures it. Without before, the copy ends
// at entryID, which must be an answer that waits for no tool result. With before, the copy ends
// just before entryID; ok is false when nothing comes before it. A non-nil move gets the
// environment that the copied history last ran in, or "" when that is the environment of ref. A
// non-empty Move.Text ends the copy as a context entry, so the transcript shows it and the model
// reads it before the next input.
func (a *Bots) Fork(ctx context.Context, ref Ref, entryID int64, before bool, move func(ranIn string) (Move, error)) (forked Ref, ok bool, err error) {
	if err := a.begin(ref.BotID); err != nil {
		return Ref{}, false, err
	}
	defer a.end(ref.BotID)
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return Ref{}, false, err
	}
	// Entries lists the history newest first, so the first entry up to an ID is that entry when
	// the conversation can see it.
	latest := func(id int64) (*durable.EntryRecord, error) {
		page, err := conversation.Entries(ctx, durable.EntryQuery{MaxEntryID: new(durable.EntryID(id))}, 1, nil)
		if err != nil || len(page.Items) == 0 {
			return nil, err
		}
		return &page.Items[0], nil
	}
	if entryID == 0 && !before {
		// Zero means the newest finished answer.
		var cursor durable.Cursor
	scan:
		for {
			page, err := conversation.Entries(ctx, durable.EntryQuery{}, 100, cursor)
			if err != nil {
				return Ref{}, false, err
			}
			for _, e := range page.Items {
				if finishedAnswer(e) {
					entryID = int64(e.ID)
					break scan
				}
			}
			if page.Next == nil {
				return Ref{}, false, fmt.Errorf("%w: the session has no finished answer to fork from", ErrInvalidInput)
			}
			cursor = *page.Next
		}
	}
	entry, err := latest(entryID)
	if err != nil {
		return Ref{}, false, err
	}
	if entry == nil || int64(entry.ID) != entryID {
		return Ref{}, false, fmt.Errorf("%w: entry %d is not in this chat", ErrInvalidInput, entryID)
	}
	at := entry.ID
	if before {
		previous, err := latest(entryID - 1)
		if err != nil || previous == nil {
			return Ref{}, false, err
		}
		at = previous.ID
	} else if !finishedAnswer(*entry) {
		return Ref{}, false, fmt.Errorf("%w: a fork must start from a finished answer", ErrInvalidInput)
	}
	var m Move
	if move != nil {
		ranIn, err := excludedMove(ctx, conversation, at)
		if err != nil {
			return Ref{}, false, err
		}
		if m, err = move(ranIn); err != nil {
			return Ref{}, false, err
		}
	}
	copied, err := conversation.Fork(ctx, at, harness.ConversationCreateOptions{Ownership: durable.ConversationOwnership{Kind: durable.ConversationOwnerless}})
	if err != nil {
		return Ref{}, false, err
	}
	if m.Text != "" {
		data, err := durable.ToJSONValue(runnerMove{From: m.From})
		if err != nil {
			return Ref{}, false, err
		}
		// The copy has no owner yet, so no input can come before the notice.
		_, err = copied.Commit(ctx, func(tx durable.Tx) (any, error) {
			return tx.AppendEntry(copied.ID(), durable.EntryDraft{Kind: runnerNoticeKind, Data: data, Model: []ai.Message{ai.UserMessage{Content: ai.UserText(m.Text), Timestamp: time.Now().UnixMilli()}}})
		})
		if err != nil {
			return Ref{}, false, err
		}
	}
	return Ref{BotID: ref.BotID, ID: int64(copied.ID())}, true, nil
}

// Move is the environment change at a fork. From is the environment that the copied history last
// ran in. A non-empty Text is the notice that ends the copied history.
type Move struct {
	From, Text string
}

// runnerNoticeKind is the context entry that tells the user and the model that a fork runs
// in another execution environment than its source.
const runnerNoticeKind = "dex.runner"

// runnerMove is the data of an environment notice.
type runnerMove struct {
	From string `json:"from"`
}

// excludedMove returns the environment that the history up to at last ran in, when a later
// environment notice of the conversation is not in that history. The oldest such notice tells it.
// It returns "" when the history ran in the environment of the conversation.
func excludedMove(ctx context.Context, conversation harness.Conversation, at durable.EntryID) (string, error) {
	ranIn := ""
	var cursor durable.Cursor
	for {
		page, err := conversation.Entries(ctx, durable.EntryQuery{MinEntryID: new(at + 1)}, 100, cursor)
		if err != nil {
			return "", err
		}
		for _, e := range page.Items {
			if e.Kind != runnerNoticeKind {
				continue
			}
			notice, err := durable.FromJSONValue[runnerMove](e.Data)
			if err != nil {
				return "", fmt.Errorf("environment notice %d: %w", e.ID, err)
			}
			ranIn = notice.From
		}
		if page.Next == nil {
			return ranIn, nil
		}
		cursor = *page.Next
	}
}

// finishedAnswer reports an assistant message without tool calls. A fork after a tool call would
// copy a call whose result never comes.
func finishedAnswer(entry durable.EntryRecord) bool {
	if len(entry.Model) != 1 {
		return false
	}
	answer, ok := entry.Model[0].(ai.AssistantMessage)
	if !ok {
		return false
	}
	for _, block := range answer.Content {
		if call, ok := block.(ai.ToolCall); ok && (!cliMessage(answer.API) || answer.StopReason != ai.StopReasonStop || !cliToolNamespaceMatches(call.Namespace)) {
			return false
		}
	}
	return true
}

func (a *Bots) checkIdle(ctx context.Context, conversation harness.Conversation) error {
	_, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		return nil, checkIdleIn(tx, conversation.ID())
	})
	return err
}

func checkIdleIn(tx durable.Tx, id durable.ConversationID) error {
	live, err := durable.TxDoc[harness.LiveState](tx, harness.LiveDoc, id)
	if err != nil {
		return err
	}
	inbox, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, id)
	if err != nil {
		return err
	}
	queue, err := durable.DecodeDoc[harness.InboxState](inbox.Snapshot())
	if err != nil {
		return err
	}
	if live.Has("run") || len(queue.Items) > 0 {
		return ErrBusy
	}
	return nil
}

func (a *Bots) CheckIdle(ctx context.Context, ref Ref) error {
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return err
	}
	defer release()
	return a.checkIdle(ctx, conversation)
}

// Reset starts a new context. A handoff becomes the first user message of that context; it does
// not start a run, and the next run reads it.
func (a *Bots) Reset(ctx context.Context, ref Ref, requestID, handoff string) error {
	return a.ResetChecked(ctx, ref, requestID, handoff, nil)
}

// ResetChecked performs a reset after the caller's admission check.
func (a *Bots) ResetChecked(ctx context.Context, ref Ref, requestID, handoff string, check func(context.Context) error) error {
	if requestID == "" {
		return fmt.Errorf("%w: reset request ID", ErrInvalidInput)
	}
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return err
	}
	defer release()
	entry := durable.EntryDraft{Kind: durable.ResetEntry.Kind, HeadSelf: true}
	if handoff != "" {
		entry.Model = []ai.Message{ai.UserMessage{Content: ai.UserText(handoff), Timestamp: time.Now().UnixMilli()}}
	}
	var id durable.SubmissionID
	_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		if check != nil {
			if err := check(ctx); err != nil {
				return nil, err
			}
		}
		existing, err := tx.SubmissionByRequest(conversation.ID(), requestID)
		if err != nil {
			return nil, err
		}
		if existing == nil {
			if err := checkIdleIn(tx, conversation.ID()); err != nil {
				return nil, err
			}
		} else if check != nil {
			if existing.Type != durable.SubmissionTypeWrite || existing.Entry == nil {
				return nil, ErrInvalidInput
			}
			old, err := tx.Entry(*existing.Entry)
			if err != nil {
				return nil, err
			}
			if old == nil || old.Kind != durable.ResetEntry.Kind || len(old.Model) != len(entry.Model) {
				return nil, ErrInvalidInput
			}
			if len(old.Model) == 1 {
				message, ok := old.Model[0].(ai.UserMessage)
				if !ok || userText(message.Content) != handoff {
					return nil, ErrInvalidInput
				}
			}
		}
		id, err = conversation.Admit(tx, durable.SubmissionDraft{Type: durable.SubmissionTypeWrite, RequestID: &requestID, Entry: &entry})
		return nil, err
	})
	if err != nil {
		return err
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return err
	}
	submission, err := h.Submission(ctx, id)
	if err != nil {
		return err
	}
	_, err = submission.Wait(ctx)
	return err
}

// Continue starts a run on the current context without new input, for example after a failed or
// stopped run. A request ID that exists already starts nothing. It returns ErrBusy while a run is
// active. A context that ends in an answer gives a run that fails with nothing_to_answer.
func (a *Bots) Continue(ctx context.Context, ref Ref, requestID string, input Input) (*Submission, error) {
	if requestID == "" {
		return nil, fmt.Errorf("%w: request ID is required", ErrInvalidInput)
	}
	if input.Model.ModelID == "" {
		return nil, ErrNoModel
	}
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return nil, err
	}
	defer release()
	// The user can choose another model after a model error; the continued run uses it.
	draft := durable.SubmissionDraft{Type: durable.SubmissionTypeContinue, RequestID: &requestID}
	var native durable.Submission
	if input.ChatGrant == "" {
		if err := a.configureAPI(ctx, ref, conversation, input); err != nil {
			return nil, err
		}
		native, err = conversation.Submit(ctx, draft)
	} else {
		if input.BeforeAdmission == nil {
			return nil, errChatGrant
		}
		a.clearMissingThinking(&input)
		change := a.botChange(ctx, ref, input.Options)
		edit := a.inputExtensionEdit(input, a.pluginExtensions(ref.BotID))
		var id durable.SubmissionID
		_, err = conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
			if err := input.BeforeAdmission(ctx); err != nil {
				return nil, err
			}
			prior, err := tx.SubmissionByRequest(conversation.ID(), requestID)
			if err != nil {
				return nil, err
			}
			if prior != nil {
				if prior.Type != durable.SubmissionTypeContinue {
					return nil, ErrInvalidInput
				}
				id = prior.ID
				return nil, nil
			}
			if err := checkIdleIn(tx, conversation.ID()); err != nil {
				return nil, err
			}
			if err := configureAPIIn(tx, conversation.ID(), input, change, edit); err != nil {
				return nil, err
			}
			id, err = conversation.Admit(tx, draft)
			if err != nil {
				return nil, err
			}
			return nil, storeAccountActionGrant(tx, continueGrantKey(conversation.ID(), requestID), input)
		})
		if err == nil {
			var h harness.Harness
			h, err = a.harness(ctx, ref.BotID)
			if err == nil {
				native, err = h.Submission(ctx, id)
			}
		}
	}
	if _, ok := errors.AsType[*durable.ConversationBusyError](err); ok {
		return nil, errors.Join(ErrBusy, err)
	}
	if err != nil {
		return nil, err
	}

	input.RequestID = requestID
	if input.Changed != nil {
		input.Changed()
	}
	return a.settleSubmission(ctx, ref, conversation, input, native), nil
}

// Compact starts a manual compaction and returns its native task ID. It runs beside an active run;
// a summary made during a run joins the context at the run's next boundary. Instructions tell the
// summary what to keep.
func (a *Bots) Compact(ctx context.Context, ref Ref, instructions, requestID string, input Input) error {
	if input.Model.ModelID == "" {
		return ErrNoModel
	}
	conversation, release, err := a.acquireConversation(ctx, ref, false)
	if err != nil {
		return err
	}
	defer release()
	// The summary uses the conversation model, so it must be the chat's current choice.
	if input.ChatGrant == "" {
		if err := a.configureAPI(ctx, ref, conversation, input); err != nil {
			return err
		}
	} else if requestID == "" || input.BeforeAdmission == nil {
		return errChatGrant
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return err
	}
	var id durable.TaskID
	if requestID == "" {
		var keep *string
		if instructions != "" {
			keep = &instructions
		}
		id, err = conversation.Compact(ctx, &harness.CompactionInput{Reason: durable.CompactionManual, Instructions: keep})
	} else {
		var admission compactAdmission
		var configure func(durable.Tx) error
		if input.ChatGrant != "" {
			a.clearMissingThinking(&input)
			change := a.botChange(ctx, ref, input.Options)
			edit := a.inputExtensionEdit(input, a.pluginExtensions(ref.BotID))
			configure = func(tx durable.Tx) error {
				return configureAPIIn(tx, conversation.ID(), input, change, edit)
			}
		}
		admission, err = compactOnce(ctx, conversation, durable.ConversationID(ref.ID), requestID, instructions, input, configure)
		id = admission.id
		if err == nil && !admission.created {
			return nil
		}
	}
	if err != nil {
		return err
	}
	a.settle(ref.BotID, func() {
		if err := noteCompaction(context.WithoutCancel(ctx), h, conversation, id); err != nil {
			slog.Error("note compaction outcome", "agent", ref.BotID, "conversation", ref.ID, "task", id, "error", err)
		}
	})
	return nil
}

// compactionNoteKind is the transcript entry for a manual compaction that made no summary. A
// summary is its own pi.compaction entry, so a note is only written for the other outcomes.
const compactionNoteKind = "dex.compaction"

type compactionNote struct {
	// Outcome is "nothing" when the context had nothing to compact, otherwise "failed".
	Outcome string `json:"outcome"`
	Error   string `json:"error,omitempty"`
}

// noteCompaction waits for a manual compaction and records an outcome that leaves no summary.
// The note is a write submission, so during a run it joins at the next boundary. A process
// restart before the task ends loses the note; the compaction itself still completes.
func noteCompaction(ctx context.Context, h harness.Harness, conversation harness.Conversation, id durable.TaskID) error {
	settled, err := h.WaitForTask(ctx, id)
	if err != nil {
		return err
	}
	outcome := settled.State.Outcome
	if outcome == nil {
		return fmt.Errorf("compaction task %d settled without an outcome", id)
	}
	note := compactionNote{Outcome: "failed"}
	switch outcome.Status {
	case durable.OutcomeCompleted:
		if outcome.Result == nil {
			return fmt.Errorf("compaction task %d completed without a result", id)
		}
		result, err := durable.FromJSONValue[harness.CompactionResult](*outcome.Result)
		if err != nil {
			return err
		}
		if result.EntryID != nil {
			return nil
		}
		if result.SubmissionID != nil {
			// A busy chat places the summary at the next boundary. A reset or another summary placed
			// before it makes it stale, and nothing else would tell the user.
			placed, err := waitSubmission(ctx, h, *result.SubmissionID)
			if err != nil || placed.Status == durable.SubmissionDone {
				return err
			}
			reason := ""
			if placed.Reason != nil {
				reason = *placed.Reason
			}
			switch reason {
			case "aborted":
				note.Error = "Stopped before the summary was added. Run /compact again."
			case "stale":
				note.Error = "The context changed before the summary was ready, so the summary was not used."
			default:
				note.Error = "The summary was not added: " + reason
			}
			break
		}
		note.Outcome = "nothing"
	case durable.OutcomeAborted:
		note.Error = "Stopped."
	case durable.OutcomeFailed, durable.OutcomeFaulted, durable.OutcomeOrphaned:
		note.Error = string(outcome.Status)
		if outcome.Error != nil {
			note.Error = outcome.Error.Message
		}
	}
	data, err := durable.ToJSONValue(note)
	if err != nil {
		return err
	}
	requestID := fmt.Sprintf("dex.compaction:%d", id)
	_, err = conversation.Submit(ctx, durable.SubmissionDraft{Type: durable.SubmissionTypeWrite, RequestID: &requestID, Entry: &durable.EntryDraft{Kind: compactionNoteKind, Data: data}})
	return err
}

func waitSubmission(ctx context.Context, h harness.Harness, id durable.SubmissionID) (durable.SettledSubmissionRecord, error) {
	submission, err := h.Submission(ctx, id)
	if err != nil {
		return durable.SettledSubmissionRecord{}, err
	}
	return submission.Wait(ctx)
}

func (a *Bots) beginSessionStop(ref Ref) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	// Stop may cancel open work while maintenance blocks new admission.
	key := ref.BotID
	a.trackLocked(key)
	if a.resources[key] == nil || a.opening[key] != nil {
		if a.recovering[key] == nil {
			a.recovering[key] = map[durable.ConversationID]bool{}
		}
		// Opening must isolate stored work before Harness.Resume can start it.
		a.recovering[key][durable.ConversationID(ref.ID)] = true
	}
	return nil
}

func (a *Bots) stopSession(ctx context.Context, ref Ref, conversation harness.Conversation) error {
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := withdrawQueuedInputs(bounded, conversation); err != nil {
		return err
	}
	if _, err := conversation.Abort(bounded, &durable.ConversationAbortOptions{Background: true}); err != nil {
		return err
	}
	return a.dropQueuedSummaries(bounded, ref, conversation)
}

// dropQueuedSummaries withdraws the summaries that wait for a boundary. Native abort keeps queued
// writes for the next run, so a summary made during the stopped run would wait for the next
// message and hold off maintenance until then. The compaction note reports the drop.
func (a *Bots) dropQueuedSummaries(ctx context.Context, ref Ref, conversation harness.Conversation) error {
	var queue harness.InboxState
	_, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		inbox, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, conversation.ID())
		if err != nil {
			return nil, err
		}
		queue, err = durable.DecodeDoc[harness.InboxState](inbox.Snapshot())
		return nil, err
	})
	if err != nil {
		return err
	}
	h, err := a.harness(ctx, ref.BotID)
	if err != nil {
		return err
	}
	id := conversation.ID()
	for _, item := range queue.Items {
		if item.Mode != harness.InboxWrite || item.Entry == nil {
			continue
		}
		if kind, _ := item.Entry["kind"]; kind != durable.CompactionEntry.Kind {
			continue
		}
		if _, err := h.AbortSubmission(ctx, item.ID, &id); err != nil {
			return err
		}
	}
	return nil
}

// Queue settlement and passive display entries commit together before recovery resumes.
func withdrawQueuedInputs(ctx context.Context, conversation harness.Conversation) error {
	_, err := conversation.Commit(ctx, func(tx durable.Tx) (any, error) {
		inbox, err := durable.TxDoc[harness.InboxState](tx, harness.InboxDoc, conversation.ID())
		if err != nil {
			return nil, err
		}
		queue, err := durable.DecodeDoc[harness.InboxState](inbox.Snapshot())
		if err != nil {
			return nil, err
		}
		if err := harness.WithdrawQueuedInputsFor(tx, conversation.ID(), "aborted"); err != nil {
			return nil, err
		}
		for _, item := range queue.Items {
			if item.Mode == harness.InboxWrite {
				continue
			}
			input := inputMetadata{Reason: "aborted"}
			if item.Entry != nil {
				data, _ := item.Entry["data"]
				encoded, err := json.Marshal(data)
				if err != nil {
					return nil, err
				}
				if err := json.Unmarshal(encoded, &input); err != nil {
					return nil, err
				}
				rawKind, _ := item.Entry["kind"]
				kind, _ := rawKind.(string)
				input.Kind = inputKindForEntry(kind, input)
				input.Reason = "aborted"
			}
			data, err := durable.ToJSONValue(input)
			if err != nil {
				return nil, err
			}
			if _, err := tx.AppendEntry(conversation.ID(), durable.EntryDraft{Kind: "dex.withdrawn", Data: data}); err != nil {
				return nil, err
			}
		}
		return nil, nil
	})
	return err
}

func (a *Bots) Quiesce(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	if a.paused {
		return ErrMaintenance
	}
	if err := a.idleLocked(ctx); err != nil {
		return err
	}
	a.paused = true
	return nil
}

// The caller holds mu so the idle check and resource registration stay atomic.
// Inspect reads local storage; use a tracked preflight if those reads delay other bots.
func (a *Bots) idleLocked(ctx context.Context) error {
	if len(a.busy) > 0 {
		return ErrBusy
	}
	for _, resource := range a.resources {
		state, err := resource.harness.Inspect(ctx)
		if err != nil {
			return err
		}
		if len(state.Tasks) > 0 || len(state.Submissions) > 0 {
			return ErrBusy
		}
	}
	return ctx.Err()
}

// botIdleLocked reports ErrBusy while botID opens, runs an operation or a settlement, or
// has native work. Work of other bots does not count: Reload replaces
// only the resources of botID. The caller holds mu so the idle check and the registration
// of the replacement stay atomic.
func (a *Bots) botIdleLocked(ctx context.Context, botID string) error {
	if a.opening[botID] != nil || a.busy[botID] > 0 {
		return ErrBusy
	}
	if resource := a.resources[botID]; resource != nil {
		state, err := resource.harness.Inspect(ctx)
		if err != nil {
			return err
		}
		if len(state.Tasks) > 0 || len(state.Submissions) > 0 {
			return ErrBusy
		}
	}
	return ctx.Err()
}

func (a *Bots) Resume() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.closed {
		a.paused = false
		if len(a.dirty) != 0 {
			a.wakeReloads()
		}
	}
}

func (a *Bots) Close(ctx context.Context) error {
	a.mu.Lock()
	if !a.closed {
		a.closed = true
		for _, opening := range a.opening {
			opening.cancel()
		}
		go a.close(context.WithoutCancel(ctx))
	}
	done := a.closeDone
	a.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		return a.closeErr
	}
}
func (a *Bots) close(ctx context.Context) {
	var errs []error
	a.Catalog.cancelDiscovery()
	a.operations.Wait()
	a.mu.Lock()
	resources := maps.Clone(a.resources)
	a.mu.Unlock()
	for _, resource := range resources {
		errs = append(errs, resource.harness.Close(ctx))
	}
	a.settlements.Wait()
	a.Catalog.work.Wait()
	// Close warm dex-oar session handles while dexoarSup is still running.
	a.closeDexOARPool(ctx)
	// Harnesses must stop starting model streams before Models.Close waits for them.
	errs = append(errs, a.Catalog.Close())
	for _, resource := range resources {
		errs = append(errs, resource.closeExtras(ctx))
	}
	errs = append(errs, a.codeSandbox.Close(), a.config.ExecEnv.Close(ctx))
	a.closeErr = errors.Join(errs...)
	close(a.closeDone)
}

func (a *Bots) files(botID string, handle runner.Handle) *botExtensions {
	files := newBotExtensions(a.config.Home, a.config.DataDir, botID, handle, a.env, a.vault)
	files.mcp = a.config.MCPServers
	files.onSkillChange = func(scope string) { a.markExtensionChange(botID, scope, "skill write") }
	for _, level := range files.levels {
		files.stores[level.Scope] = a.skillStore(level)
	}
	return files
}

// withToolWorkspace runs with the Runner and working directory of a tool call: the Bot Workspace,
// or the project directory of the CLI grant, which the CLI selects independently of the Session.
func (a *Bots) withToolWorkspace(ctx context.Context, caller TaskContext, run func(h runner.Handle, dir string) error) error {
	if project, ok := CLIProjectForTool(ctx); ok {
		return a.withRunner(ctx, caller.BotID, project.RunnerID, func(h runner.Handle) error { return run(h, project.Cwd) })
	}
	runnerID, err := a.sessionRunnerID(ctx, Ref{BotID: caller.BotID, ID: caller.ConversationID})
	if err != nil {
		return err
	}
	return a.withRunner(ctx, caller.BotID, runnerID, func(h runner.Handle) error { return run(h, h.Workspace()) })
}

// ReadWorkspaceFile reads up to maxBytes of a regular non-symlink file of the working directory of
// the calling session, in its execution environment.
func (a *Bots) ReadWorkspaceFile(ctx context.Context, caller TaskContext, relPath string, maxBytes int64) ([]byte, error) {
	var data []byte
	err := a.withToolWorkspace(ctx, caller, func(h runner.Handle, dir string) error {
		var readErr error
		data, readErr = runner.ReadFileIn(ctx, h, dir, relPath, maxBytes)
		return readErr
	})
	return data, err
}

// StageAttachment copies an Upload of the Bot into the working directory of the calling session. It
// does nothing where that directory is already the Bot Workspace on the control host.
func (a *Bots) StageAttachment(ctx context.Context, caller TaskContext, attachment Attachment) error {
	return a.withToolWorkspace(ctx, caller, func(h runner.Handle, dir string) error {
		return a.stageAttachments(ctx, caller.BotID, h, dir, []Attachment{attachment})
	})
}

// StageAttachmentToHandle stages attachment into the caller-managed runner handle.
func (a *Bots) StageAttachmentToHandle(ctx context.Context, botID string, h runner.Handle, attachment Attachment) error {
	return a.stageAttachments(ctx, botID, h, h.Workspace(), []Attachment{attachment})
}

// ResolveProjectPath validates and normalizes a project path inside an execution environment of
// the bot. An empty runnerID selects the bot's own environment.
func (a *Bots) ResolveProjectPath(ctx context.Context, botID, runnerID, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var resolved string
	err := a.withRunner(ctx, botID, runnerID, func(h runner.Handle) error {
		var err error
		resolved, err = runner.ResolveProjectPath(ctx, h, raw)
		return err
	})
	return resolved, err
}

// FilterProjectPaths keeps up to limit existing directory paths from paths inside an environment of the bot.
func (a *Bots) FilterProjectPaths(ctx context.Context, botID, runnerID string, paths []string, limit int) ([]string, error) {
	if len(paths) == 0 || limit <= 0 {
		return []string{}, nil
	}
	var existing []string
	err := a.withRunner(ctx, botID, runnerID, func(h runner.Handle) error {
		for _, p := range paths {
			if _, resErr := runner.ResolveProjectPath(ctx, h, p); resErr == nil {
				existing = append(existing, p)
				if len(existing) >= limit {
					break
				}
			}
		}
		return nil
	})
	if existing == nil {
		existing = []string{}
	}
	return existing, err
}

// ListDirectories lists browsable directories in an execution environment of the bot.
func (a *Bots) ListDirectories(ctx context.Context, botID, runnerID string, path *string) (runner.DirectoryListing, error) {
	var listing runner.DirectoryListing
	err := a.withRunner(ctx, botID, runnerID, func(h runner.Handle) error {
		var listErr error
		listing, listErr = runner.ListDirectories(ctx, h, path)
		return listErr
	})
	return listing, err
}

// ExecEnv opens an ExecutionEnv for background or ad-hoc execution in an environment of the bot.
// An empty runnerID selects the bot's own environment. Callers must invoke release once finished.
func (a *Bots) ExecEnv(ctx context.Context, botID, runnerID, cwd string, extraEnv map[string]string) (durableenv.ExecutionEnv, string, runner.Kind, func(), error) {
	if !botIDPattern.MatchString(botID) {
		return nil, "", "", nil, ErrInvalidInput
	}
	resolved, err := resolveProviderRunner(ctx, a.config.ExecEnv, runnerID)
	if err != nil {
		return nil, "", "", nil, err
	}
	runnerID = resolved.ID
	if err := a.begin(botID); err != nil {
		return nil, "", "", nil, err
	}
	defer a.end(botID)
	if envs := a.environments(botID); envs != nil {
		s, err := envs.byID(ctx, runnerID)
		if err != nil {
			return nil, "", "", nil, err
		}
		if err := runner.CheckEnrollment(ctx, s.Handle); err != nil {
			return nil, "", "", nil, err
		}
		env, err := s.Handle.Env(ctx, cwd, extraEnv)
		if err != nil {
			return nil, "", "", nil, err
		}
		return env, s.Handle.Workspace(), s.Handle.Kind(), func() {}, nil
	}
	h, err := a.config.ExecEnv.Open(ctx, botID, runnerID)
	if err != nil {
		return nil, "", "", nil, err
	}
	if err := runner.CheckEnrollment(ctx, h); err != nil {
		_ = h.Close(context.WithoutCancel(ctx))
		return nil, "", "", nil, err
	}
	env, err := h.Env(ctx, cwd, extraEnv)
	if err != nil {
		_ = h.Close(context.WithoutCancel(ctx))
		return nil, "", "", nil, err
	}
	closeCtx := context.WithoutCancel(ctx)
	return env, h.Workspace(), h.Kind(), func() { _ = h.Close(closeCtx) }, nil
}

// SetOnePassword changes the 1Password credentials of tools. Open bots become stale and
// apply them at their next reload.
func (a *Bots) SetOnePassword(op OnePassword) {
	if a.env.setOnePassword(op) {
		a.markExtensionChange("", "dex", "1Password settings")
	}
}

// OnePasswordCLI returns the path of op in the PATH of the base tool environment, or "". It
// captures the login shell first when no bot has, because the service PATH can lack op.
func (a *Bots) OnePasswordCLI(ctx context.Context) string {
	env, _ := a.env.load(ctx)
	return findOp(env)
}

func (a *Bots) Extensions(ctx context.Context, botID string) (ExtensionInfo, error) {
	if !botIDPattern.MatchString(botID) {
		return ExtensionInfo{}, ErrInvalidInput
	}
	if err := a.begin(botID); err != nil {
		return ExtensionInfo{}, err
	}
	defer a.end(botID)
	a.mu.Lock()
	resource := a.resources[botID]
	pending := a.dirty[botID] != "" || a.opening[botID] != nil
	a.mu.Unlock()
	if a.config.ChatClient != nil {
		if err := a.CheckAccountSkillDirs(botID); err != nil {
			return ExtensionInfo{}, err
		}
		files := a.files(botID, nil)
		skills, warnings := files.managedSkills()
		skills = mergeManagedSkills(skills)
		scan, err := files.accountMCPScan(ctx)
		if err != nil {
			return ExtensionInfo{}, err
		}
		servers := scan.info.Servers
		if resource != nil && files.mcp.stamp(botID) == resource.loaded.stamp {
			servers = resource.loaded.serverInfo()
		}
		return ExtensionInfo{Levels: files.levels, Skills: skills, Warnings: warnings,
			Servers: servers, Errors: []string{}, ReloadPending: pending}, nil
	}
	var info ExtensionInfo
	var err, stampErr error
	var currentExec string
	var restoreMCP bool
	if resource != nil {
		currentExec, stampErr = a.config.ExecEnv.Stamp(ctx, botID, "")
		files, needsReload := resource.envs.defaultFiles()
		restoreMCP = needsReload
		if stampErr != nil || currentExec != resource.execStamp {
			// Show the stored configuration, not project skills from a stale handle.
			files = a.files(botID, nil)
			files.defaultUnavailable = true
		} else if files.defaultUnavailable && !resource.envs.restoreDefault {
			// Info needs the default workspace even if no turn has used it yet.
			// Use the same lease as a Session. If it cannot open, show the stored configuration.
			if target, openErr := resource.envs.byID(ctx, ""); openErr == nil {
				files = target.Files
			}
		}
		info, err = files.Info(ctx)
	} else {
		err = a.withRunner(ctx, botID, "", func(h runner.Handle) error {
			var infoErr error
			info, infoErr = a.files(botID, h).Info(ctx)
			return infoErr
		})
	}
	if err != nil {
		return info, err
	}
	if resource != nil {
		current := info.Servers
		info.Servers = resource.loaded.serverInfo()
		for i := range info.Servers {
			s := &info.Servers[i]
			for _, entry := range current {
				if entry.Name == s.Name && entry.Scope == s.Scope {
					s.OAuth = entry.OAuth
					break
				}
			}
		}
		pending = pending || restoreMCP || a.files(botID, nil).stamp(ctx) != resource.loaded.stamp || (stampErr == nil && currentExec != resource.execStamp) || resource.envs.stale(ctx)
	}
	info.ReloadPending = pending
	return info, nil
}

func (a *Bots) Reload(ctx context.Context, botID string) error {
	return a.reload(ctx, botID, false)
}

func (a *Bots) reload(ctx context.Context, botID string, automatic bool) (resultErr error) {
	ctx, stop := context.WithTimeout(ctx, botOpenTimeout)
	defer stop()
	ref := Ref{BotID: botID}
	slow := warnSlow(ref, "reload_idle")
	defer func() { slow.Stop() }()
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrClosed
	}
	if a.paused {
		a.mu.Unlock()
		return ErrMaintenance
	}
	if _, deleted := a.deleted[botID]; deleted {
		a.mu.Unlock()
		return ErrItemNotFound
	}
	reason := a.dirty[botID]
	if automatic && reason == "" {
		a.mu.Unlock()
		return nil
	}
	if err := a.botIdleLocked(ctx, botID); err != nil {
		a.mu.Unlock()
		return err
	}
	if err := a.Catalog.discoveryReady(); err != nil {
		a.mu.Unlock()
		return err
	}
	refused := a.refused[botID]
	delete(a.dirty, botID)
	openCtx, cancel := context.WithCancel(ctx)
	opening := &botOpening{done: make(chan struct{}), cancel: cancel}
	a.opening[botID] = opening
	a.trackLocked(botID)
	a.mu.Unlock()
	defer a.end(botID)
	slow.Stop()
	slow = warnSlow(ref, "reload_preflight")
	var files *botExtensions
	var stamp string
	if a.config.ChatClient == nil {
		files = a.files(botID, nil)
		execStamp, _ := a.config.ExecEnv.Stamp(openCtx, botID, "")
		stamp = files.stamp(openCtx) + "|" + execStamp
	} else if err := a.CheckAccountSkillDirs(botID); err != nil {
		a.finishOpening(botID, opening)
		return err
	}
	if automatic && files != nil && refused == stamp {
		a.finishOpening(botID, opening)
		return nil
	}
	defer func() {
		a.mu.Lock()
		switch {
		case resultErr == nil:
			delete(a.refused, botID)
		case errors.Is(resultErr, ErrInvalidInput):
			a.refused[botID] = stamp
		case automatic && errors.Is(resultErr, context.DeadlineExceeded) && a.dirty[botID] == "":
			a.dirty[botID] = reason
		}
		a.mu.Unlock()
		if automatic {
			switch {
			case resultErr == nil:
				slog.Info("reloaded extensions after a change", "agent", botID, "reason", reason)
			case errors.Is(resultErr, ErrInvalidInput):
				slog.Warn("extension change not applied; fix the configuration", "agent", botID, "reason", reason)
			case errors.Is(resultErr, context.DeadlineExceeded):
				slog.Warn("reload extensions timed out", "agent", botID, "reason", reason)
			case ctx.Err() == nil:
				slog.Warn("reload extensions", "agent", botID, "reason", reason, "err", resultErr)
			}
		}
	}()
	// Preflight errors leave the loaded target intact.
	if files != nil {
		if err := files.Validate(openCtx); err != nil {
			a.finishOpening(botID, opening)
			return a.closedDuring(ctx, err)
		}
	}
	a.mu.Lock()
	old := a.resources[botID]
	delete(a.resources, botID)
	a.mu.Unlock()
	slow.Stop()
	if old != nil {
		slow = warnSlow(ref, "reload_close")
		// PiG Close can return before storage closes on cancellation.
		// Keep exclusive ownership until the old writer has stopped.
		cleanup := context.WithoutCancel(openCtx)
		a.evictDexOARBot(cleanup, botID)
		if err := errors.Join(old.harness.Close(cleanup), old.closeExtras(cleanup)); err != nil {
			a.finishOpening(botID, opening)
			return err
		}
	}
	slow.Stop()
	_, err := a.openAndPublish(openCtx, botID, opening, true)
	return a.closedDuring(ctx, err)
}

func (a *Bots) finishOpening(botID string, opening *botOpening) {
	a.mu.Lock()
	delete(a.opening, botID)
	close(opening.done)
	a.mu.Unlock()
	opening.cancel()
}

// CloseBot verifies botID has no active tasks, submissions, or openings, then closes and removes
// its open runtime resources so the next turn opens a fresh execution handle.
func (a *Bots) CloseBot(ctx context.Context, botID string) error {
	return a.ResetBot(ctx, botID, nil)
}

// ResetBot keeps the resource slot closed until an explicit environment reset ends.
func (a *Bots) ResetBot(ctx context.Context, botID string, reset func(context.Context) error) error {
	if !botIDPattern.MatchString(botID) {
		return ErrInvalidInput
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrClosed
	}
	if _, deleted := a.deleted[botID]; deleted {
		a.mu.Unlock()
		return ErrItemNotFound
	}
	if a.opening[botID] != nil || a.busy[botID] != 0 {
		a.mu.Unlock()
		return ErrBusy
	}
	resetCtx, cancel := context.WithCancel(ctx)
	closing := &botOpening{done: make(chan struct{}), cancel: cancel, resetting: true}
	a.opening[botID] = closing
	a.trackLocked(botID)
	res := a.resources[botID]
	a.mu.Unlock()
	defer a.end(botID)
	defer func() {
		a.mu.Lock()
		delete(a.opening, botID)
		close(closing.done)
		a.mu.Unlock()
		closing.cancel()
	}()

	if res != nil {
		state, err := res.harness.Inspect(ctx)
		if err != nil {
			return err
		}
		if len(state.Tasks) > 0 || len(state.Submissions) > 0 {
			return ErrBusy
		}
	}
	a.mu.Lock()
	delete(a.resources, botID)
	delete(a.dirty, botID)
	delete(a.refused, botID)
	a.mu.Unlock()

	if res != nil {
		cleanupCtx := context.WithoutCancel(ctx)
		a.evictDexOARBot(cleanupCtx, botID)
		if err := errors.Join(res.harness.Close(cleanupCtx), res.closeExtras(cleanupCtx)); err != nil {
			return err
		}
	}
	if reset != nil {
		return reset(resetCtx)
	}
	return resetCtx.Err()
}

func (a *Bots) source(ctx context.Context, ref Ref) (string, error) {
	conversation, err := a.conversation(ctx, ref)
	if err != nil {
		return "", err
	}
	var cursor durable.Cursor
	for {
		page, err := conversation.Entries(ctx, durable.EntryQuery{}, 100, cursor)
		if err != nil {
			return "", err
		}
		for _, entry := range page.Items {
			if !isDexInputEntry(entry.Kind) {
				continue
			}
			encoded, err := json.Marshal(entry.Data)
			if err != nil {
				return "", err
			}
			var metadata inputMetadata
			if err := json.Unmarshal(encoded, &metadata); err != nil {
				return "", err
			}
			if metadata.Source != "" {
				return metadata.Source, nil
			}
		}
		if page.Next == nil {
			return "", nil
		}
		cursor = *page.Next
	}
}

// Health reports lifecycle failures without opening a bot or changing admission.
func (a *Bots) Health(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	for id, resource := range a.resources {
		select {
		case <-resource.harness.Closed():
			end := resource.harness.End()
			if end.Error != nil {
				return fmt.Errorf("bot %s: %w", id, end.Error)
			}
			return fmt.Errorf("bot %s: %w", id, ErrClosed)
		default:
		}
	}
	return nil
}

func (r *botResources) closeExtras(ctx context.Context) error {
	var errs []error
	if r.loaded != nil {
		errs = append(errs, r.loaded.Close(ctx))
	}
	if r.envs != nil {
		errs = append(errs, r.envs.close(ctx))
	}
	return errors.Join(errs...)
}

func (a *Bots) codeModeExtension() *Extension {
	code := codemode.CreateExtension(codemode.ToolOptions{Sandbox: a.codeSandbox})
	code.Tools[0].Description = "Run JavaScript that calls other tools. Supply a raw async function body. No Node, filesystem, network or timers. Use await searchTools(query), await describeTool(name), then return await tools.name(args). Catch errors and check object results for failures. Pending calls cancel on exit. Use text(value), image(dataUrl), store(key,value), load(key). Use tool_search and call tools directly for Owner approval or to end a turn."
	return code
}
