package durable

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/vaayne/dex/harness/durable/delta"
)

const documentRetention = 10 * time.Minute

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

func (id documentIdentity) address() DocumentAddress {
	addr := DocumentAddress{Kind: id.kind, Scope: id.scope}
	if id.family {
		key := id.key
		addr.Key = &key
	}
	return addr
}

type sessionBatch struct {
	writes            []StorageWrite
	docs              map[documentIdentity]StoredDocument
	requiresImmediate bool
	adopted           bool
}

type cachedDoc struct {
	key     documentIdentity
	doc     StoredDocument
	elem    *list.Element
	expires time.Time
}

type heldDeferred struct {
	doc     StoredDocument
	content DocumentContent
	leaves  map[string]int
}

type SessionCommit struct {
	Seq    Seq
	Writes []StorageWrite
}

// SessionChange summarizes the scope of a committed or adopted deferred change.
type SessionChange struct {
	Control       bool
	Conversations []ConversationID
	EntryConvs    []ConversationID
	Entries       []EntryRecord
	Documents     []DocumentAddress
}

type Session struct {
	readOnly    bool
	setTimer    SetTimer
	storage     Storage
	mu          sync.Mutex
	closed      bool
	failure     error
	docs        map[documentIdentity]*cachedDoc
	lru         *list.List
	held        map[documentIdentity]*heldDeferred
	heldOrder   []documentIdentity
	cancelSweep func()
	timer       func()
	timerGen    uint64
	deadline    time.Time
	observer    func(SessionCommit)
	changed     func()
	changeScope func(SessionChange)
}

type SessionOptions struct {
	ReadOnly        bool
	SetTimer        SetTimer
	ObserveCommit   func(SessionCommit)
	OnChange        func()
	OnSessionChange func(SessionChange)
}

func OpenSession(ctx context.Context, storage Storage, options SessionOptions) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if options.SetTimer == nil {
		options.SetTimer = SystemTimer
	}
	return &Session{
		readOnly:    options.ReadOnly,
		setTimer:    options.SetTimer,
		storage:     storage,
		observer:    options.ObserveCommit,
		changed:     options.OnChange,
		changeScope: options.OnSessionChange,
		docs:        make(map[documentIdentity]*cachedDoc),
		lru:         list.New(),
		held:        make(map[documentIdentity]*heldDeferred),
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

func (s *Session) getCached(key documentIdentity) (StoredDocument, bool) {
	if s.readOnly {
		return StoredDocument{}, false
	}
	entry, ok := s.docs[key]
	if !ok {
		return StoredDocument{}, false
	}
	s.touch(entry)
	return entry.doc, true
}

func (s *Session) putCached(key documentIdentity, doc StoredDocument) {
	if s.readOnly {
		return
	}
	entry := s.docs[key]
	if entry == nil {
		entry = &cachedDoc{key: key}
		s.docs[key] = entry
	}
	entry.doc = doc
	s.touch(entry)
}

// Only idle documents participate in expiry. Held changes have no other
// readable copy until their transaction reaches Storage.
func (s *Session) touch(entry *cachedDoc) {
	if s.held[entry.key] != nil {
		if entry.elem != nil {
			s.lru.Remove(entry.elem)
			entry.elem = nil
		}
		return
	}
	entry.expires = time.Now().Add(documentRetention)
	if entry.elem == nil {
		entry.elem = s.lru.PushFront(entry)
	} else {
		s.lru.MoveToFront(entry.elem)
	}
	s.scheduleSweep()
}

func (s *Session) scheduleSweep() {
	if s.cancelSweep != nil || s.lru.Len() == 0 {
		return
	}
	oldest, _ := s.lru.Back().Value.(*cachedDoc)
	// Cache expiry uses the process clock and must not wake a host-scheduled task.
	s.cancelSweep = SystemTimer(time.Until(oldest.expires), func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancelSweep = nil
		now := time.Now()
		for s.lru.Len() > 0 {
			entry, _ := s.lru.Back().Value.(*cachedDoc)
			if entry.expires.After(now) {
				break
			}
			delete(s.docs, entry.key)
			s.lru.Remove(entry.elem)
		}
		s.scheduleSweep()
	})
}

func (s *Session) removeCachedByID(id DocumentID) (DocumentAddress, bool) {
	for key, entry := range s.docs {
		if entry.doc.Record.ID == id {
			if entry.elem != nil {
				s.lru.Remove(entry.elem)
			}
			delete(s.docs, key)
			return key.address(), true
		}
	}
	return DocumentAddress{}, false
}

func (s *Session) clearCache() {
	if s.cancelSweep != nil {
		s.cancelSweep()
		s.cancelSweep = nil
	}
	clear(s.docs)
	s.lru.Init()
	clear(s.held)
	s.heldOrder = nil
}

func (s *Session) notify(change SessionChange) {
	if s.changed != nil {
		s.changed()
	}
	if s.changeScope != nil {
		s.changeScope(change)
	}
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
	if len(batch.writes) == 0 {
		return nil
	}
	if options.Persistence == PersistDeferred && deferEligible(batch) {
		change := s.coalesceDeferred(batch)
		s.notify(change)
		s.ensureDeadline(ctx, options)
		return nil
	}
	if len(s.held) > 0 {
		s.takeTouched(&batch, tx.documents)
	}
	return s.flush(context.WithoutCancel(ctx), []sessionBatch{batch})
}

func deferEligible(batch sessionBatch) bool {
	if batch.requiresImmediate || len(batch.writes) == 0 || len(batch.docs) != len(batch.writes) {
		return false
	}
	for _, write := range batch.writes {
		if _, ok := write.(DocumentChangeWrite); !ok {
			return false
		}
	}
	for _, doc := range batch.docs {
		if doc.Record.Scope.Kind != ScopeConversation || doc.Record.History != HistoryLatest || doc.Record.Fork != ForkInitial {
			return false
		}
	}
	return true
}

func (s *Session) coalesceDeferred(batch sessionBatch) SessionChange {
	byID := make(map[DocumentID]documentIdentity, len(batch.docs))
	for key, doc := range batch.docs {
		byID[doc.Record.ID] = key
	}
	var change SessionChange
	seenConv := make(map[ConversationID]struct{}, len(batch.writes))
	for _, write := range batch.writes {
		changeWrite, ok := write.(DocumentChangeWrite)
		if !ok {
			continue
		}
		key, ok := byID[changeWrite.ID]
		if !ok {
			continue
		}
		stored := batch.docs[key]
		content := changeWrite.Content
		if prev, exists := s.held[key]; exists {
			prev.merge(stored, content)
			stored = prev.doc
		} else {
			s.held[key] = &heldDeferred{doc: stored, content: content}
			s.heldOrder = append(s.heldOrder, key)
		}
		// CheckpointWhen counts only revisions Storage has received.
		if cached := s.docs[key]; cached != nil {
			stored.DeltasSinceBase = cached.doc.DeltasSinceBase
		}
		s.putCached(key, stored)
		change.Documents = append(change.Documents, key.address())
		if key.scope.Kind == ScopeConversation {
			if _, dup := seenConv[key.scope.ConversationID]; !dup {
				seenConv[key.scope.ConversationID] = struct{}{}
				change.Conversations = append(change.Conversations, key.scope.ConversationID)
			}
		}
	}
	return change
}

func (s *Session) ensureDeadline(ctx context.Context, options CommitOptions) {
	within := options.Within
	if within < 0 || (within == 0 && !options.WithinSet) {
		within = time.Second
	}
	deadline := time.Now().Add(within)
	if s.timer != nil {
		if !deadline.Before(s.deadline) {
			return
		}
		s.stopDeadline()
	}
	s.deadline = deadline
	flushCtx := context.WithoutCancel(ctx)
	s.timerGen++
	gen := s.timerGen
	s.timer = s.setTimer(within, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timerGen != gen {
			return
		}
		s.timer = nil
		if s.ready() == nil {
			_ = s.flush(flushCtx, s.takePending())
		}
	})
}

func (s *Session) stopDeadline() {
	s.timerGen++
	if s.timer != nil {
		s.timer()
		s.timer = nil
	}
}

func (s *Session) takePending() []sessionBatch {
	s.stopDeadline()
	if len(s.heldOrder) == 0 {
		return nil
	}
	batch := sessionBatch{
		writes:  make([]StorageWrite, 0, len(s.heldOrder)),
		docs:    make(map[documentIdentity]StoredDocument, len(s.heldOrder)),
		adopted: true,
	}
	for _, key := range s.heldOrder {
		h := s.held[key]
		batch.writes = append(batch.writes, DocumentChangeWrite{ID: h.doc.Record.ID, Content: h.content})
		batch.docs[key] = h.doc
	}
	clear(s.held)
	s.heldOrder = nil
	return []sessionBatch{batch}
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
	var change SessionChange
	notifyNeeded := false
	seenConv := make(map[ConversationID]struct{})
	seenEntryConv := make(map[ConversationID]struct{})
	addConv := func(id ConversationID) {
		if _, dup := seenConv[id]; !dup {
			seenConv[id] = struct{}{}
			change.Conversations = append(change.Conversations, id)
		}
	}
	addEntryConv := func(id ConversationID) {
		if _, dup := seenEntryConv[id]; !dup {
			seenEntryConv[id] = struct{}{}
			change.EntryConvs = append(change.EntryConvs, id)
		}
		addConv(id)
	}
	for i, batch := range batches {
		seq := received[i]
		if seq == 0 {
			if err == nil {
				err = result.Refused
				if err == nil {
					err = fmt.Errorf("storage omitted receipt for batch %d", i)
				}
			}
			break
		}
		adopted := batch.adopted
		if !adopted {
			notifyNeeded = true
			for _, w := range batch.writes {
				switch v := w.(type) {
				case TaskWrite, SubmissionWrite, ConversationWrite:
					change.Control = true
				case EntryWrite:
					addEntryConv(v.Value.ConversationID)
					change.Entries = append(change.Entries, v.Value)
				case DocumentCopyWrite:
					change.Documents = append(change.Documents, DocumentAddress{Kind: v.Record.Kind, Scope: v.Record.Scope, Key: v.Record.Key})
					if v.Record.Scope.Kind == ScopeConversation {
						addConv(v.Record.Scope.ConversationID)
					}
				case DocumentRetireWrite:
					change.Control = true
					if addr, ok := s.removeCachedByID(v.ID); ok {
						change.Documents = append(change.Documents, addr)
						if addr.Scope.Kind == ScopeConversation {
							addConv(addr.Scope.ConversationID)
						}
					}
				}
			}
		} else {
			for _, w := range batch.writes {
				if v, ok := w.(DocumentRetireWrite); ok {
					_, _ = s.removeCachedByID(v.ID)
				}
			}
		}
		for key, stored := range batch.docs {
			if stored.Record.CreatedAt == 0 && seq != 0 {
				stored.Record.CreatedAt = seq
			}
			s.putCached(key, stored)
			if !adopted {
				change.Documents = append(change.Documents, key.address())
				if key.scope.Kind == ScopeConversation {
					addConv(key.scope.ConversationID)
				}
			}
		}
		if s.observer != nil {
			s.observer(SessionCommit{Seq: seq, Writes: slices.Clone(batch.writes)})
		}
	}
	if err != nil {
		s.clearCache()
		s.failure = err
		return err
	}
	if notifyNeeded {
		s.notify(change)
	}
	return nil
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
	key := addressIdentity(address)
	if at.Current {
		if current, ok := s.getCached(key); ok {
			return new(cloneDocument(current)), nil
		}
	}
	record, err := s.storage.FindDocument(ctx, address, at)
	if err != nil || record == nil {
		return nil, err
	}
	stored, err := s.storage.Document(ctx, record.ID, at)
	if err != nil || stored == nil {
		return nil, err
	}
	if at.Current && !s.readOnly {
		s.putCached(key, cloneDocument(*stored))
	}
	return stored, nil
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
	s.clearCache()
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
