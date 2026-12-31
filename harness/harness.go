package harness

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/harness/env"
)

type Settings = durable.Settings

// ErrDependencyUnavailable means a conversation's resources are not ready yet.
// Callers leave the work untouched or report it as blocked.
var ErrDependencyUnavailable = errors.New("conversation dependencies unavailable")

// Dependencies is the immutable resource snapshot for one conversation.
type Dependencies struct {
	Models    durable.Models
	Registry  durable.RegistrySnapshot
	Settings  *Settings
	Decisions map[string]ai.ProviderConfig
}

// ResolveDependencies builds one conversation's immutable resource snapshot.
type ResolveDependencies func(context.Context, durable.ConversationID) (Dependencies, error)

type EnvTarget struct {
	ConversationID durable.ConversationID
	Cwd            *string
	Read           durable.DocumentReader
}

type Options struct {
	ReadOnly bool
	SetTimer durable.SetTimer
	OnWake   func(Wake)
	Registry Registry
	Models   durable.Models
	// DecisionProviders lists the instances available to trusted Go extensions.
	DecisionProviders []ai.ProviderConfig
	// Resolve returns per-conversation dependencies. When set, Registry is not a
	// process-wide dependency and Changes wakes scheduling after a scope update.
	Resolve ResolveDependencies
	Changes <-chan struct{}
	// ModelSessionID identifies a conversation across model attempts and restarts.
	ModelSessionID func(durable.ConversationID) string
	Settings       func() *Settings
	Env            func(context.Context, EnvTarget) (env.ExecutionEnv, error)
	Now            func() float64
	OnReport       func(durable.Report)
	ResolveMedia   MediaResolver
}

type Harness interface {
	// Decide makes a direct request outside task replay.
	Decide(context.Context, durable.ModelRef, ai.DecisionInput) (map[string]ai.DecisionAnswer, error)
	DecideForConversation(context.Context, durable.ConversationID, durable.ModelRef, ai.DecisionInput) (map[string]ai.DecisionAnswer, error)
	Usage(context.Context) (UsageState, error)
	durable.DocumentReader
	CreateConversation(context.Context, ConversationCreateOptions) (Conversation, error)
	Conversation(context.Context, durable.ConversationID) (Conversation, error)
	PrepareConversation(context.Context, durable.ConversationID) error
	ReleaseConversations([]durable.ConversationID)
	Inspect(context.Context) (Inspection, error)
	WatchTaskGraph(context.Context) (*TaskGraphWatch, error)
	Media(context.Context, durable.ModelRef, durable.MediaInput) (durable.MediaResult, error)
	MediaForConversation(context.Context, durable.ConversationID, durable.ModelRef, durable.MediaInput) (durable.MediaResult, error)
	WatchDocument(context.Context, durable.DocumentAddress) (*Watch[*durable.StoredDocument], error)
	GetTask(context.Context, durable.TaskID) (*durable.RawTask, error)
	WaitForTask(context.Context, durable.TaskID) (durable.SettledTask[durable.JSONValue], error)
	AbortTask(context.Context, durable.TaskID) (string, error)
	Signal(context.Context, durable.TaskID, durable.AnySignalSource, string, durable.JSONValue) (durable.SignalResult, error)
	Submission(context.Context, durable.SubmissionID) (durable.Submission, error)
	AbortSubmission(context.Context, durable.SubmissionID, ...*durable.ConversationID) (durable.SubmissionAbortResult, error)
	Resume()
	Wake(context.Context) (Wake, error)
	WaitForIdle(context.Context) error
	Close(context.Context) error
	Closed() <-chan struct{}
	End() End
}

type End struct{ Error error }

type Inspection struct {
	Tasks       []InspectionTask
	Submissions []durable.SubmissionRecord
}
type InspectionTask struct {
	Record  durable.RawTask
	Blocked string
}

type docWatchKey struct {
	scope  durable.DocumentRecordScope
	kind   string
	key    string
	family bool
}

func makeDocWatchKey(addr durable.DocumentAddress) docWatchKey {
	k := docWatchKey{scope: addr.Scope, kind: addr.Kind}
	if addr.Key != nil {
		k.key, k.family = *addr.Key, true
	}
	return k
}

type harness struct {
	decisions map[string]ai.ProviderConfig
	store     durable.Storage
	session   *durable.Session
	options   Options
	ctx       context.Context
	cancel    context.CancelFunc
	closed    chan struct{}

	failedMigration  sync.Map
	unsubscribe      func()
	depsMu           sync.RWMutex
	prepared         map[durable.ConversationID]Dependencies
	signals          sync.Mutex
	changed          chan struct{}
	convChanged      map[durable.ConversationID]chan struct{}
	contexts         map[durable.ConversationID]*keptContext
	activeContexts   map[durable.ConversationID]bool
	convEntryRev     map[durable.ConversationID]uint64
	docChanged       map[docWatchKey]chan struct{}
	revision         uint64
	mu               sync.Mutex
	running          map[durable.TaskID]context.CancelFunc
	abortedOutput    map[durable.TaskID]string
	resumed, closing bool
	workers          sync.WaitGroup
	end              End
}

func OpenHarness(ctx context.Context, store durable.Storage, options Options) (Harness, error) {
	var decisions map[string]ai.ProviderConfig
	if len(options.DecisionProviders) > 0 {
		decisions = make(map[string]ai.ProviderConfig, len(options.DecisionProviders))
		for _, p := range options.DecisionProviders {
			if _, exists := decisions[p.ID]; exists || p.ID == "" {
				return nil, errors.New("decision providers require unique nonempty instance IDs")
			}
			decisions[p.ID] = p
		}
	}
	if options.SetTimer == nil {
		options.SetTimer = durable.SystemTimer
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	h := &harness{
		decisions: decisions,
		store:     store, options: options, ctx: lifetime, cancel: cancel,
		closed:        make(chan struct{}),
		changed:       make(chan struct{}),
		convChanged:   make(map[durable.ConversationID]chan struct{}),
		contexts:      make(map[durable.ConversationID]*keptContext),
		convEntryRev:  make(map[durable.ConversationID]uint64),
		docChanged:    make(map[docWatchKey]chan struct{}),
		running:       make(map[durable.TaskID]context.CancelFunc),
		abortedOutput: make(map[durable.TaskID]string),
		prepared:      make(map[durable.ConversationID]Dependencies),
	}
	if h.options.Resolve == nil && h.options.Registry == nil {
		h.options.Registry = CreateRegistry()
	}
	session, err := durable.OpenSession(ctx, store, durable.SessionOptions{
		OnSessionChange: h.publishSessionChange,
		ReadOnly:        options.ReadOnly,
		SetTimer:        options.SetTimer,
	})
	if err != nil {
		cancel()
		return nil, err
	}
	h.session = session
	if options.Resolve == nil {
		h.unsubscribe = h.options.Registry.Subscribe(h.publish)
	} else if options.Changes != nil {
		h.workers.Go(func() {
			for {
				select {
				case <-h.ctx.Done():
					return
				case <-options.Changes:
					h.publish()
				}
			}
		})
	}
	if !options.ReadOnly && options.OnWake != nil {
		h.workers.Go(h.watchWake)
	}
	return h, nil
}

func (h *harness) saveAbortedOutput(id durable.TaskID, text string) {
	if text == "" {
		return
	}
	h.mu.Lock()
	h.abortedOutput[id] = text
	h.mu.Unlock()
}

func (h *harness) takeAbortedOutput(id durable.TaskID) string {
	h.mu.Lock()
	text := h.abortedOutput[id]
	delete(h.abortedOutput, id)
	h.mu.Unlock()
	return text
}

func (h *harness) publish() {
	h.signals.Lock()
	defer h.signals.Unlock()
	h.revision++
	close(h.changed)
	h.changed = make(chan struct{})
	for id, ch := range h.convChanged {
		close(ch)
		delete(h.convChanged, id)
	}
}

func (h *harness) publishSessionChange(change durable.SessionChange) {
	h.signals.Lock()
	defer h.signals.Unlock()
	if change.Control {
		h.revision++
		close(h.changed)
		h.changed = make(chan struct{})
	}
	for _, entry := range change.Entries {
		h.advanceContext(entry)
	}
	for _, id := range change.EntryConvs {
		h.convEntryRev[id]++
	}
	for _, id := range change.Conversations {
		if ch := h.convChanged[id]; ch != nil {
			close(ch)
			delete(h.convChanged, id)
		}
	}
	for _, addr := range change.Documents {
		key := makeDocWatchKey(addr)
		if ch := h.docChanged[key]; ch != nil {
			close(ch)
			delete(h.docChanged, key)
		}
	}
}

func (h *harness) change() <-chan struct{} {
	h.signals.Lock()
	defer h.signals.Unlock()
	return h.changed
}

func (h *harness) convChange(id durable.ConversationID) <-chan struct{} {
	h.signals.Lock()
	defer h.signals.Unlock()
	ch := h.convChanged[id]
	if ch == nil {
		ch = make(chan struct{})
		h.convChanged[id] = ch
	}
	return ch
}

func (h *harness) entryRev(id durable.ConversationID) uint64 {
	h.signals.Lock()
	defer h.signals.Unlock()
	return h.convEntryRev[id]
}

func (h *harness) docChange(addr durable.DocumentAddress) <-chan struct{} {
	h.signals.Lock()
	defer h.signals.Unlock()
	key := makeDocWatchKey(addr)
	ch := h.docChanged[key]
	if ch == nil {
		ch = make(chan struct{})
		h.docChanged[key] = ch
	}
	return ch
}

func normalizeSettings(in *Settings) Settings {
	defaults := Settings{
		Retry:        durable.ConversationRetryPolicy{Enabled: true, MaxRetries: 3, BaseDelayMs: 2000},
		Compaction:   durable.CompactionPolicy{Enabled: true, ReserveTokens: 16_384, KeepRecentTokens: 20_000},
		SteeringMode: durable.QueueOneAtATime, FollowUpMode: durable.QueueOneAtATime,
	}
	if in == nil {
		return defaults
	}
	out := *in
	if !out.Retry.Enabled && out.Retry.MaxRetries == 0 && out.Retry.BaseDelayMs == 0 {
		out.Retry = defaults.Retry
	}
	if !out.Compaction.Enabled && out.Compaction.ReserveTokens == 0 && out.Compaction.KeepRecentTokens == 0 {
		out.Compaction = defaults.Compaction
	}
	if out.SteeringMode == "" {
		out.SteeringMode = durable.QueueOneAtATime
	}
	if out.FollowUpMode == "" {
		out.FollowUpMode = durable.QueueOneAtATime
	}
	return out
}

func (h *harness) dependencies(ctx context.Context, id durable.ConversationID) (Dependencies, error) {
	var deps Dependencies
	if h.options.Resolve == nil {
		settings := normalizeSettings(h.settingsFunc())
		deps = Dependencies{
			Models: h.options.Models, Registry: h.options.Registry.Snapshot(),
			Settings: &settings, Decisions: h.decisions,
		}
	} else {
		var err error
		deps, err = h.options.Resolve(ctx, id)
		if err != nil {
			return Dependencies{}, err
		}
		if deps.Registry == nil {
			return Dependencies{}, fmt.Errorf("%w: missing registry", ErrDependencyUnavailable)
		}
		settings := normalizeSettings(deps.Settings)
		deps.Settings = &settings
		if deps.Decisions == nil {
			deps.Decisions = map[string]ai.ProviderConfig{}
		}
	}
	h.depsMu.Lock()
	h.prepared[id] = deps
	h.depsMu.Unlock()
	return deps, nil
}

func (h *harness) preparedDependencies(id durable.ConversationID) (Dependencies, error) {
	h.depsMu.RLock()
	deps, ok := h.prepared[id]
	h.depsMu.RUnlock()
	if !ok {
		return Dependencies{}, ErrDependencyUnavailable
	}
	return deps, nil
}

func (h *harness) PrepareConversation(ctx context.Context, id durable.ConversationID) error {
	_, err := h.dependencies(ctx, id)
	return err
}

func (h *harness) ReleaseConversations(ids []durable.ConversationID) {
	h.depsMu.Lock()
	for _, id := range ids {
		delete(h.prepared, id)
	}
	h.depsMu.Unlock()
	h.signals.Lock()
	for _, id := range ids {
		h.dropContext(id)
	}
	h.signals.Unlock()
}

func (h *harness) commit(ctx context.Context, fn func(durable.Tx) (any, error), options ...durable.CommitOptions) (any, error) {
	var option durable.CommitOptions
	if len(options) > 0 {
		option = options[0]
	}
	if option.Persistence == durable.PersistDeferred && option.Within == 0 && !option.WithinSet {
		progress := h.settings().Progress
		option.Within = time.Duration(progress.PersistWithinMs * float64(time.Millisecond))
		option.WithinSet = progress.PersistWithinSet
	}
	var result any
	err := h.session.Commit(ctx, func(tx durable.Tx) error {
		var err error
		result, err = fn(tx)
		return err
	}, option)
	return result, err
}

func (h *harness) Snapshot(ctx context.Context, address durable.DocumentAddress, point durable.DocumentPoint) (*durable.StoredDocument, error) {
	return h.session.Snapshot(ctx, address, point)
}

func (h *harness) settingsFunc() *Settings {
	if h.options.Settings == nil {
		return nil
	}
	return h.options.Settings()
}

func (h *harness) settings() Settings {
	return normalizeSettings(h.settingsFunc())
}

func queueModesFromSettings(settings *Settings) QueueModes {
	if settings == nil {
		return QueueModes{SteeringMode: durable.QueueOneAtATime, FollowUpMode: durable.QueueOneAtATime}
	}
	return QueueModes{SteeringMode: settings.SteeringMode, FollowUpMode: settings.FollowUpMode}
}

func now() float64 { return float64(time.Now().UnixMilli()) }

func (h *harness) now() float64 {
	if h.options.Now != nil {
		return h.options.Now()
	}
	return now()
}

func (h *harness) Conversation(ctx context.Context, id durable.ConversationID) (Conversation, error) {
	record, err := h.store.Conversation(ctx, id)
	if err != nil || record == nil {
		return nil, err
	}
	return &conversation{h: h, id: id}, nil
}

func (h *harness) CreateConversation(ctx context.Context, options ConversationCreateOptions) (Conversation, error) {
	return h.createConversation(ctx, options, nil)
}

func (h *harness) createConversation(ctx context.Context, options ConversationCreateOptions, parent *durable.ConversationParent) (Conversation, error) {
	var id durable.ConversationID
	_, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		record, err := tx.CreateConversation(durable.ConversationCreate{Owner: options.Ownership, Parent: parent})
		if err != nil {
			return nil, err
		}
		id = record.ID
		if record.Parent == nil {
			agent, err := durable.TxDoc(tx, AgentDoc, id)
			if err != nil {
				return nil, err
			}
			if record.Owner != nil {
				inherited, err := durable.TxDoc(tx, AgentDoc, record.Owner.ConversationID)
				if err != nil {
					return nil, err
				}
				for key, value := range inherited.Snapshot() {
					if err := agent.Set(key, value); err != nil {
						return nil, err
					}
				}
			}
		}
		if options.Agent != nil {
			return nil, Configure(tx, id, *options.Agent)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return &conversation{h: h, id: id}, nil
}

func (h *harness) GetTask(ctx context.Context, id durable.TaskID) (*durable.RawTask, error) {
	return h.store.Task(ctx, id)
}

func (h *harness) WaitForTask(ctx context.Context, id durable.TaskID) (durable.SettledTask[durable.JSONValue], error) {
	if h.options.ReadOnly {
		return durable.RawTask{}, &durable.ReadOnlySessionError{}
	}
	h.Resume()
	for {
		changed := h.change()
		task, err := h.GetTask(ctx, id)
		if err != nil {
			return durable.RawTask{}, err
		}
		if task == nil {
			return durable.RawTask{}, fmt.Errorf("unknown task %d", id)
		}
		if task.State.Status == durable.TaskTerminal {
			return *task, nil
		}
		if err := h.wait(ctx, changed); err != nil {
			return durable.RawTask{}, err
		}
	}
}

func (h *harness) wait(ctx context.Context, changed <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.ctx.Done():
		return h.ctx.Err()
	case <-changed:
		return nil
	}
}

func withAbortMark(task durable.RawTask) durable.RawTask {
	task.AbortRequested = true
	task.AbortReason = ""
	task.Restarts = 0
	return task
}

func (h *harness) AbortTask(ctx context.Context, id durable.TaskID) (string, error) {
	result, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(id)
		if err != nil {
			return "", err
		}
		if task == nil {
			return "not_found", nil
		}
		if task.State.Status == durable.TaskTerminal {
			return "settled", nil
		}
		if task.AbortRequested && task.AbortReason == "" {
			return "already_marked", nil
		}
		return "marked", tx.SaveTask(withAbortMark(*task))
	})
	if err != nil {
		return "", err
	}
	h.mu.Lock()
	cancel := h.running[id]
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	status, _ := result.(string)
	return status, nil
}

func (h *harness) Signal(ctx context.Context, id durable.TaskID, source durable.AnySignalSource, key string, value durable.JSONValue) (durable.SignalResult, error) {
	result, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		task, err := tx.Task(id)
		if err != nil {
			return durable.SignalNotFound, err
		}
		outcome, updated := durable.DeliverSignal(task, source, key, value, h.now())
		if updated != nil {
			if err := tx.SaveTask(*updated); err != nil {
				return outcome, err
			}
		}
		return outcome, nil
	})
	if err != nil {
		return "", err
	}
	sig, _ := result.(durable.SignalResult)
	return sig, nil
}

func (h *harness) Submission(ctx context.Context, id durable.SubmissionID) (durable.Submission, error) {
	record, err := h.store.Submission(ctx, id)
	if err != nil || record == nil {
		return nil, err
	}
	return submissionHandle{h: h, id: id}, nil
}

func (h *harness) AbortSubmission(ctx context.Context, id durable.SubmissionID, owners ...*durable.ConversationID) (durable.SubmissionAbortResult, error) {
	value, err := h.commit(ctx, func(tx durable.Tx) (any, error) {
		var owner *durable.ConversationID
		if len(owners) > 0 {
			owner = owners[0]
		}
		return abortSubmission(tx, id, owner)
	})
	if err != nil {
		return "", err
	}
	res, _ := value.(durable.SubmissionAbortResult)
	return res, nil
}

type submissionHandle struct {
	h  *harness
	id durable.SubmissionID
}

func (s submissionHandle) ID() durable.SubmissionID { return s.id }
func (s submissionHandle) Status(ctx context.Context) (durable.SubmissionRecord, error) {
	record, err := s.h.store.Submission(ctx, s.id)
	if err != nil {
		return durable.SubmissionRecord{}, err
	}
	if record == nil {
		return durable.SubmissionRecord{}, fmt.Errorf("unknown submission %d", s.id)
	}
	return *record, nil
}
func (s submissionHandle) Abort(ctx context.Context) (durable.SubmissionAbortResult, error) {
	return s.h.AbortSubmission(ctx, s.id)
}
func (s submissionHandle) Wait(ctx context.Context) (durable.SettledSubmissionRecord, error) {
	if s.h.options.ReadOnly {
		return durable.SubmissionRecord{}, &durable.ReadOnlySessionError{}
	}
	s.h.Resume()
	for {
		changed := s.h.change()
		record, err := s.Status(ctx)
		if err != nil || record.Status == durable.SubmissionDone || record.Status == durable.SubmissionUnanswered {
			return record, err
		}
		if err := s.h.wait(ctx, changed); err != nil {
			return durable.SettledSubmissionRecord{}, err
		}
	}
}

var liveTaskStatuses = []durable.TaskStatus{
	durable.TaskPending,
	durable.TaskRunning,
	durable.TaskWaiting,
	durable.TaskSleeping,
	durable.TaskCompleting,
}

func (h *harness) scanLiveTasks(ctx context.Context) ([]durable.RawTask, error) {
	var live []durable.RawTask
	for _, status := range liveTaskStatuses {
		st := status
		tasks, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.RawTask, durable.Cursor], error) {
			return h.store.ScanTasks(ctx, durable.TaskQuery{Status: &st}, 256, cursor)
		})
		if err != nil {
			return nil, err
		}
		live = append(live, tasks...)
	}
	return live, nil
}

func (h *harness) Inspect(ctx context.Context) (Inspection, error) {
	var state Inspection
	var tasks []durable.RawTask
	err := h.session.ReadView(ctx, func(durable.DocumentReader) error {
		var err error
		tasks, err = h.scanLiveTasks(ctx)
		if err != nil {
			return err
		}
		for _, status := range []durable.SubmissionStatus{durable.SubmissionQueued, durable.SubmissionPlaced} {
			submissions, err := scanAll(func(cursor durable.Cursor) (durable.Page[durable.SubmissionRecord, durable.Cursor], error) {
				return h.store.ScanSubmissions(ctx, durable.SubmissionQuery{Status: &status}, 128, cursor)
			})
			if err != nil {
				return err
			}
			state.Submissions = append(state.Submissions, submissions...)
		}
		return nil
	})
	if err != nil {
		return state, err
	}
	for _, task := range tasks {
		blocked := ""
		if deps, depErr := h.dependencies(ctx, task.ConversationID); depErr != nil {
			blocked = "dependency_unavailable"
		} else {
			blocked = h.blockedBy(task, deps.Registry.Task(task.Kind))
		}
		state.Tasks = append(state.Tasks, InspectionTask{Record: task, Blocked: blocked})
	}
	return state, nil
}

func scanAll[T any](scan func(durable.Cursor) (durable.Page[T, durable.Cursor], error)) ([]T, error) {
	var all []T
	var cursor durable.Cursor
	for {
		page, err := scan(cursor)
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.Next == nil {
			return all, nil
		}
		cursor = *page.Next
	}
}

func (h *harness) Closed() <-chan struct{} { return h.closed }
func (h *harness) End() End {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.end
}
func (h *harness) Close(ctx context.Context) error {
	h.shutdown(ctx, nil)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-h.closed:
		return h.End().Error
	}
}

func (h *harness) shutdown(ctx context.Context, cause error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return
	}
	h.closing = true
	h.cancel()
	h.signals.Lock()
	for id := range h.contexts {
		h.dropContext(id)
	}
	h.signals.Unlock()
	closeCtx := context.WithoutCancel(ctx)
	go func() {
		h.workers.Wait()
		if h.unsubscribe != nil {
			h.unsubscribe()
		}
		err := h.session.Close(closeCtx)
		h.mu.Lock()
		h.end.Error = errors.Join(cause, err)
		h.mu.Unlock()
		close(h.closed)
	}()
}
