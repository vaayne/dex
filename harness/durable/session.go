package durable

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/durable/delta"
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
	readOnly bool
	setTimer SetTimer
	storage  Storage
	mu       sync.Mutex
	closed   bool
	failure  error
	live     map[documentIdentity]StoredDocument
	pending  []sessionBatch
	timer    func()
	observer func(SessionCommit)
	changed  func()
}

type SessionOptions struct {
	ReadOnly      bool
	SetTimer      SetTimer
	ObserveCommit func(SessionCommit)
	OnChange      func()
}

func OpenSession(ctx context.Context, storage Storage, options SessionOptions) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.SetTimer == nil {
		options.SetTimer = SystemTimer
	}
	return &Session{
		readOnly: options.ReadOnly, setTimer: options.SetTimer,
		storage:  storage,
		observer: options.ObserveCommit,
		changed:  options.OnChange,
		live:     make(map[documentIdentity]StoredDocument),
	}, nil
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
	if err := ctx.Err(); err != nil {
		return err
	}
	tx := &transaction{
		session: s, ctx: ctx,
		submissions:   make(map[SubmissionID]SubmissionRecord),
		conversations: make(map[ConversationID]ConversationRecord),
	}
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
	if s.readOnly && len(batch.writes) > 0 {
		return &ReadOnlySessionError{}
	}
	if options.Persistence == PersistDeferred && deferEligible(batch) {
		batch.adopted = true
		s.pending = append(s.pending, batch)
		s.adopt(batch, 0)
		s.ensureDeadline(ctx)
		return nil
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

func (s *Session) ensureDeadline(ctx context.Context) {
	if s.timer != nil {
		return
	}
	flushCtx := context.WithoutCancel(ctx)
	s.timer = s.setTimer(time.Second, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ready() == nil {
			_ = s.flush(flushCtx, s.takePending())
		}
	})
}

func (s *Session) takePending() []sessionBatch {
	if s.timer != nil {
		s.timer()
		s.timer = nil
	}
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
	clear(s.live)
	if err != nil {
		s.failure = err
	}
	return err
}

func (s *Session) adopt(batch sessionBatch, seq Seq) {
	if batch.adopted {
		for key, stored := range batch.docs {
			if stored.Record.CreatedAt == 0 && seq != 0 {
				stored.Record.CreatedAt = seq
			}
			s.live[key] = stored
		}
	}
	if s.changed != nil {
		s.changed()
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
	clear(s.live)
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

type ReadOnlySessionError struct{}

func (*ReadOnlySessionError) Error() string { return "session is read-only" }

// SetTimer schedules an asynchronous callback. The result cancels it without waiting.
type SetTimer func(time.Duration, func()) func()

func SystemTimer(delay time.Duration, run func()) func() {
	timer := time.AfterFunc(delay, run)
	return func() { timer.Stop() }
}
