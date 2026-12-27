package durable

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/chord/delta"
)

type documentIdentity struct {
	scope  DocumentRecordScope
	kind   string
	key    string
	family bool
}

func addressIdentity(address DocumentAddress) documentIdentity {
	id := documentIdentity{scope: address.Scope, kind: address.Kind}
	if address.Key != nil {
		id.key, id.family = *address.Key, true
	}
	return id
}

type sessionBatch struct {
	writes            []StorageWrite
	docs              map[documentIdentity]StoredDocument
	requiresImmediate bool
	adopted           bool
}

type SessionCommit struct {
	Seq    Seq
	Writes []StorageWrite
}

type Session struct {
	storage  Storage
	mu       sync.Mutex
	readOnly bool
	closed   bool
	failure  error
	live     map[documentIdentity]StoredDocument
	pending  []sessionBatch
	timer    *time.Timer
	deadline time.Time
	observer func(SessionCommit)
	changed  func()
	watchers map[documentIdentity]map[*sessionWatch]struct{}
}

type SessionOptions struct {
	ReadOnly bool
	// ObserveCommit runs in commit order once storage confirms a batch. It
	// must return before the session can publish the next batch. It cannot
	// call methods on this session.
	ObserveCommit func(SessionCommit)
	// OnChange signals a newly visible batch. It cannot call the session.
	OnChange func()
}

func OpenSession(ctx context.Context, storage Storage, options SessionOptions) (*Session, error) {
	s := &Session{storage: storage, readOnly: options.ReadOnly, observer: options.ObserveCommit, changed: options.OnChange,
		live: make(map[documentIdentity]StoredDocument), watchers: make(map[documentIdentity]map[*sessionWatch]struct{})}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) ready() error {
	if s.failure != nil {
		return &SessionFailedError{Cause: s.failure}
	}
	if s.closed {
		return fmt.Errorf("session is closed")
	}
	return nil
}

func (s *Session) Commit(ctx context.Context, update func(Tx) error, options CommitOptions) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if s.readOnly {
		return &ReadOnlySessionError{}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx := &transaction{session: s, ctx: ctx, submissions: make(map[SubmissionID]SubmissionRecord),
		conversations: make(map[ConversationID]ConversationRecord)}
	err := func() error {
		defer func() { tx.closed = true }()
		return update(tx)
	}()
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	batch, err := tx.assemble()
	if err != nil {
		return err
	}
	if options.Persistence == PersistDeferred && deferEligible(batch) {
		within := 1000.0
		if options.WithinMs != nil {
			within = *options.WithinMs
		}
		if within > 0 {
			batch.adopted = true
			s.pending = append(s.pending, batch)
			s.adopt(batch, 0)
			s.ensureDeadline(ctx, within)
			return nil
		}
	}
	if len(batch.writes) == 0 && len(tx.documents) == 0 {
		return nil
	}
	batches := s.takePending()
	if len(batch.writes) != 0 {
		batches = append(batches, batch)
	}
	return s.flush(context.WithoutCancel(ctx), batches)
}

func deferEligible(batch sessionBatch) bool {
	if batch.requiresImmediate || len(batch.writes) == 0 || len(batch.docs) != len(batch.writes) {
		return false
	}
	for _, doc := range batch.docs {
		if doc.Record.Scope.Kind != ScopeConversation || doc.Record.History != HistoryLatest || doc.Record.Fork != ForkInitial {
			return false
		}
	}
	return true
}

func (s *Session) ensureDeadline(ctx context.Context, within float64) {
	if math.IsInf(within, 1) {
		return
	}
	delay := time.Duration(min(within*float64(time.Millisecond), float64(math.MaxInt64/2)))
	deadline := time.Now().Add(delay)
	if s.timer != nil && !deadline.Before(s.deadline) {
		return
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	flushCtx := context.WithoutCancel(ctx)
	s.deadline = deadline
	s.timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ready() == nil && s.deadline.Equal(deadline) {
			_ = s.flush(flushCtx, s.takePending())
		}
	})
}

func (s *Session) takePending() []sessionBatch {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	s.deadline = time.Time{}
	batches := s.pending
	s.pending = nil
	return batches
}

func (s *Session) flush(ctx context.Context, batches []sessionBatch) error {
	if len(batches) == 0 {
		return nil
	}
	writes := make([][]StorageWrite, len(batches))
	received := make([]Seq, len(batches))
	for i, batch := range batches {
		writes[i] = batch.writes
	}
	result, err := s.storage.Commit(ctx, writes, func(index int, seq Seq) {
		received[index] = seq
	})
	for i, seq := range received {
		if seq == 0 {
			if err == nil {
				err = result.Refused
				if err == nil {
					err = fmt.Errorf("storage omitted receipt for batch %d", i)
				}
			}
			break
		}
		if !batches[i].adopted {
			s.adopt(batches[i], seq)
		}
		if s.observer != nil {
			s.observer(SessionCommit{Seq: seq, Writes: slices.Clone(writes[i])})
		}
	}
	for key := range s.live {
		if len(s.watchers[key]) == 0 {
			delete(s.live, key)
		}
	}

	if err != nil {
		s.failure = err
		s.stopWatches()
	}
	return err
}

func (s *Session) adopt(batch sessionBatch, seq Seq) {
	defer func() {
		if s.changed != nil {
			s.changed()
		}
	}()
	for key, stored := range batch.docs {
		if stored.Record.CreatedAt == 0 && seq != 0 {
			stored.Record.CreatedAt = seq
		}
		if s.watchers[key] != nil || batch.adopted {
			s.live[key] = stored
		}
		for watcher := range s.watchers[key] {
			watcher.send(cloneDocument(stored))
		}
	}
}

func cloneDocument(stored StoredDocument) StoredDocument {
	if cloned, ok := delta.Clone(stored.Value).(JSONObject); ok {
		stored.Value = cloned
	}
	return stored
}

func (s *Session) Snapshot(ctx context.Context, address DocumentAddress, at DocumentPoint) (*StoredDocument, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshot(ctx, address, at)
}

func (s *Session) snapshot(ctx context.Context, address DocumentAddress, at DocumentPoint) (*StoredDocument, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if at.Current {
		if current, ok := s.live[addressIdentity(address)]; ok {
			return new(cloneDocument(current)), nil
		}
	}
	record, err := s.storage.FindDocument(ctx, address, at)
	if err != nil || record == nil {
		return nil, err
	}
	return s.storage.Document(ctx, record.ID, at)
}

func (s *Session) WatchDocument(ctx context.Context, address DocumentAddress) (DocumentWatch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.snapshot(ctx, address, CurrentDocumentPoint)
	if err != nil || current == nil {
		return nil, err
	}
	key := addressIdentity(address)
	if s.watchers[key] == nil {
		s.watchers[key] = make(map[*sessionWatch]struct{})
	}
	watch := newSessionWatch(*current, func(w *sessionWatch) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.stopContext()
		delete(s.watchers[key], w)
		if len(s.watchers[key]) == 0 {
			delete(s.watchers, key)
			if len(s.pending) == 0 {
				delete(s.live, key)
			}
		}
	})
	watch.stopContext = context.AfterFunc(ctx, watch.Close)
	s.watchers[key][watch] = struct{}{}
	return watch, nil
}

func (s *Session) stopWatches() {
	for _, watchers := range s.watchers {
		for watcher := range watchers {
			watcher.stopContext()
			watcher.stop()
		}
	}
	clear(s.watchers)
	clear(s.live)
}

func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	var err error
	if s.failure == nil {
		err = s.flush(context.WithoutCancel(ctx), s.takePending())
	}
	s.closed = true
	s.stopWatches()
	return errors.Join(err, s.storage.Close(ctx))
}

type snapshotReader func(context.Context, DocumentAddress, DocumentPoint) (*StoredDocument, error)

func (read snapshotReader) Snapshot(ctx context.Context, address DocumentAddress, at DocumentPoint) (*StoredDocument, error) {
	return read(ctx, address, at)
}

// ReadView holds publication stable across reads of the current view.
func (s *Session) ReadView(ctx context.Context, read func(DocumentReader) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ready(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return read(snapshotReader(s.snapshot))
}
