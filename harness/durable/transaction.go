package durable

import (
	"context"
	"fmt"
	"slices"

	"github.com/vaayne/dex/harness/durable/delta"
)

type transaction struct {
	session       *Session
	ctx           context.Context
	writes        []StorageWrite
	documents     []*heldDocument
	conversations map[ConversationID]ConversationRecord
	submissions   map[SubmissionID]SubmissionRecord
	closed        bool
}

type heldDocument struct {
	address    DocumentAddress
	definition DocumentDefinition
	stored     StoredDocument
	object     *delta.Object
	create     bool
	migrate    bool
}

func (t *transaction) open() error {
	if t.closed {
		return fmt.Errorf("transaction is closed")
	}
	return t.ctx.Err()
}

func (t *transaction) allowRead() error {
	if err := t.open(); err != nil {
		return err
	}
	if len(t.writes) > 0 {
		return &ReadAfterWriteError{}
	}
	return nil
}

func (t *transaction) requireConversation(id ConversationID) error {
	if _, ok := t.conversations[id]; ok {
		return nil
	}
	record, err := t.session.storage.Conversation(t.ctx, id)
	if err != nil {
		return err
	}
	if record == nil {
		return fmt.Errorf("unknown conversation: %d", id)
	}
	return nil
}

type ConversationCreate struct {
	Owner  ConversationOwnership
	Parent *ConversationParent
}

func (t *transaction) CreateConversation(options ...ConversationCreate) (ConversationRecord, error) {
	if err := t.open(); err != nil {
		return ConversationRecord{}, err
	}
	id, err := t.session.storage.MintID()
	if err != nil {
		return ConversationRecord{}, err
	}
	record := ConversationRecord{ID: ConversationID(id)}
	firstWrite := len(t.writes)
	if len(options) > 0 {
		create := options[0]
		switch create.Owner.Kind {
		case ConversationOwnedByTask:
			task, err := t.session.storage.Task(t.ctx, create.Owner.TaskID)
			if err != nil {
				return ConversationRecord{}, err
			}
			if task == nil || task.State.Status == TaskTerminal {
				return ConversationRecord{}, fmt.Errorf("owner task %d is unavailable", create.Owner.TaskID)
			}
			record.Owner = &ConversationOwner{TaskID: task.ID, ConversationID: task.ConversationID}
		case "", ConversationOwnerless:
		default:
			return ConversationRecord{}, fmt.Errorf("invalid conversation ownership %q", create.Owner.Kind)
		}
		if create.Parent != nil {
			if err := t.copyForkDocuments(record.ID, *create.Parent); err != nil {
				return ConversationRecord{}, err
			}
			record.Parent = create.Parent
		}
	}
	t.conversations[record.ID] = record
	t.writes = slices.Insert(t.writes, firstWrite, StorageWrite(ConversationWrite{Value: record}))
	return record, nil
}

func (t *transaction) copyForkDocuments(child ConversationID, parent ConversationParent) error {
	entry, err := t.session.storage.VisibleEntry(t.ctx, parent.ConversationID, parent.At)
	if err != nil {
		return err
	}
	if entry == nil {
		return fmt.Errorf("entry %d is not visible in conversation %d", parent.At, parent.ConversationID)
	}
	scope := DocumentRecordScope{Kind: ScopeConversation, ConversationID: parent.ConversationID}
	childScope := DocumentRecordScope{Kind: ScopeConversation, ConversationID: child}
	at := DocumentPoint{Seq: entry.CommitSeq}
	var cursor Cursor
	for {
		page, err := t.session.storage.ScanDocuments(t.ctx, DocumentQuery{Scope: scope, At: CurrentDocumentPoint}, 128, cursor)
		if err != nil {
			return err
		}
		for _, record := range page.Items {
			point := CurrentDocumentPoint
			switch record.Fork {
			case ForkInitial:
				continue
			case ForkAsOf:
				if record.CreatedAt > at.Seq {
					continue
				}
				point = at
			case ForkCurrent:
			}
			id, err := t.session.storage.MintID()
			if err != nil {
				return err
			}
			source := DocumentCopySource{ID: record.ID, At: point}
			record.ID, record.Scope, record.CreatedAt, record.RetiredAt = DocumentID(id), childScope, 0, nil
			t.writes = append(t.writes, DocumentCopyWrite{Record: record, Source: source})
		}
		if page.Next == nil {
			break
		}
		cursor = *page.Next
	}
	return nil
}

func (t *transaction) Entry(id EntryID) (*EntryRecord, error) {
	if err := t.allowRead(); err != nil {
		return nil, err
	}
	entry, err := t.session.storage.Entry(t.ctx, id)
	if err != nil || entry == nil {
		return nil, err
	}
	return &entry.Entry, nil
}

func (t *transaction) ScanEntries(query EntryQuery, limit int, cursor Cursor) (Page[EntryRecord, Cursor], error) {
	if err := t.allowRead(); err != nil {
		return Page[EntryRecord, Cursor]{}, err
	}
	return t.session.storage.ScanEntries(t.ctx, query, limit, cursor)
}

func (t *transaction) Task(id TaskID) (*RawTask, error) {
	if err := t.allowRead(); err != nil {
		return nil, err
	}
	return t.session.storage.Task(t.ctx, id)
}

func (t *transaction) SaveTask(task RawTask) error {
	if err := t.open(); err != nil {
		return err
	}
	record, err := FromJSONValue[RawTask](task)
	if err != nil {
		return err
	}
	t.writes = append(t.writes, TaskWrite{Value: record})
	return nil
}

func (t *transaction) LatestHeadMarker(id ConversationID) (*EntryRecord, error) {
	if err := t.allowRead(); err != nil {
		return nil, err
	}
	return t.session.storage.FindLatestHeadMarker(t.ctx, id, nil)
}

func (t *transaction) AppendEntry(id ConversationID, draft EntryDraft) (EntryRecord, error) {
	if err := t.open(); err != nil {
		return EntryRecord{}, err
	}
	if err := t.requireConversation(id); err != nil {
		return EntryRecord{}, err
	}
	minted, err := t.session.storage.MintID()
	if err != nil {
		return EntryRecord{}, err
	}
	entry := EntryRecord{
		ID: EntryID(minted), ConversationID: id, Kind: draft.Kind,
		Model: draft.Model, Data: draft.Data, Head: draft.Head, Edits: draft.Edits, ByTaskID: draft.ByTaskID,
	}
	if draft.HeadSelf {
		entry.Head = new(entry.ID)
	}
	value, err := FromJSONValue[EntryRecord](entry)
	if err != nil {
		return EntryRecord{}, err
	}
	t.writes = append(t.writes, EntryWrite{Value: value})
	return value, nil
}

func (t *transaction) Submission(id SubmissionID) (*SubmissionRecord, error) {
	if err := t.allowRead(); err != nil {
		return nil, err
	}
	return t.session.storage.Submission(t.ctx, id)
}

func (t *transaction) SubmissionByRequest(id ConversationID, request string) (*SubmissionRecord, error) {
	if err := t.allowRead(); err != nil {
		return nil, err
	}
	return t.session.storage.SubmissionByRequest(t.ctx, id, request)
}

func (t *transaction) CreateSubmission(create SubmissionCreate) (SubmissionRecord, error) {
	if err := t.open(); err != nil {
		return SubmissionRecord{}, err
	}
	if create.RequestID != nil {
		if err := CheckIdentity("Request ID", *create.RequestID); err != nil {
			return SubmissionRecord{}, err
		}
	}
	if err := t.requireConversation(create.ConversationID); err != nil {
		return SubmissionRecord{}, err
	}
	id, err := t.session.storage.MintID()
	if err != nil {
		return SubmissionRecord{}, err
	}
	create.ID = SubmissionID(id)
	value, err := FromJSONValue[SubmissionRecord](create)
	if err != nil {
		return SubmissionRecord{}, err
	}
	t.saveSubmission(value)
	return value, nil
}

func (t *transaction) saveSubmission(record SubmissionRecord) {
	t.submissions[record.ID] = record
	t.writes = append(t.writes, SubmissionWrite{Value: record})
}

func (t *transaction) currentSubmission(id SubmissionID) (SubmissionRecord, error) {
	if err := t.open(); err != nil {
		return SubmissionRecord{}, err
	}
	if value, ok := t.submissions[id]; ok {
		return value, nil
	}
	value, err := t.session.storage.Submission(t.ctx, id)
	if err != nil {
		return SubmissionRecord{}, err
	}
	if value == nil {
		return SubmissionRecord{}, fmt.Errorf("unknown submission: %d", id)
	}
	return *value, nil
}

func (t *transaction) PlaceSubmission(id SubmissionID, entry EntryID) error {
	value, err := t.currentSubmission(id)
	if err != nil {
		return err
	}
	switch value.Status {
	case SubmissionDone, SubmissionUnanswered:
		return nil
	case SubmissionQueued:
		value.Status, value.Entry = SubmissionDone, &entry
		if value.Type == SubmissionTypeInput {
			value.Status = SubmissionPlaced
		}
	case SubmissionPlaced:
		return fmt.Errorf("submission %d is not queued", id)
	default:
		return fmt.Errorf("submission %d is not queued", id)
	}
	t.saveSubmission(value)
	return nil
}

func (t *transaction) SettleSubmission(id SubmissionID, settlement SubmissionSettlement) error {
	value, err := t.currentSubmission(id)
	if err != nil {
		return err
	}
	if value.Status == SubmissionDone || value.Status == SubmissionUnanswered {
		return nil
	}
	switch settlement.Status {
	case SubmissionDone:
		if value.Status != SubmissionPlaced || value.Type == SubmissionTypeWrite {
			return fmt.Errorf("submission %d is not a placed input or continue", id)
		}
		value.Answer = new(settlement.Answer)
	case SubmissionUnanswered:
		value.Reason = new(settlement.Reason)
	case SubmissionQueued, SubmissionPlaced:
		return fmt.Errorf("invalid settlement status %q", settlement.Status)
	default:
		return fmt.Errorf("invalid settlement status %q", settlement.Status)
	}
	value.Status = settlement.Status
	value.Detail, err = ToJSONValue(settlement.Detail)
	if err != nil {
		return err
	}
	t.saveSubmission(value)
	return nil
}

func (t *transaction) CreateTask(task AnyTask, input JSONValue, options TaskOptions) (TaskID, error) {
	if err := t.open(); err != nil {
		return 0, err
	}
	if err := CheckIdentity("Task kind", task.Kind()); err != nil {
		return 0, err
	}
	var conversation ConversationID
	var ownerID *TaskID
	switch options.Ownership.Kind {
	case TaskOwnedByTask:
		owner, err := t.session.storage.Task(t.ctx, options.Ownership.TaskID)
		if err != nil {
			return 0, err
		}
		if owner == nil || owner.State.Status == TaskTerminal || options.Background ||
			options.ConversationID != nil && *options.ConversationID != owner.ConversationID {
			return 0, fmt.Errorf("invalid owner for task %q", task.Kind())
		}
		conversation, ownerID = owner.ConversationID, &owner.ID
	case TaskOwnedByConversation:
		if options.ConversationID == nil {
			return 0, fmt.Errorf("task %q requires a conversation ID", task.Kind())
		}
		conversation = *options.ConversationID
	default:
		return 0, fmt.Errorf("invalid task ownership %q", options.Ownership.Kind)
	}
	if err := t.requireConversation(conversation); err != nil {
		return 0, err
	}
	checkpoint, err := task.Initial(input)
	if err != nil {
		return 0, err
	}
	id, err := t.session.storage.MintID()
	if err != nil {
		return 0, err
	}
	record := RawTask{
		ID: TaskID(id), Kind: task.Kind(), Version: task.Version(), Input: input,
		ConversationID: conversation, Owner: ownerID, Background: options.Background,
		AbandonOnRestart: options.AbandonOnRestart != nil && *options.AbandonOnRestart, Links: options.Links,
		State: TaskState[JSONValue, JSONValue]{Status: TaskPending, Checkpoint: &checkpoint},
	}
	if options.Trace != nil && !options.Trace.Root {
		record.Trace = options.Trace.Carrier
	}
	record, err = FromJSONValue[RawTask](record)
	if err != nil {
		return 0, err
	}
	t.writes = append(t.writes, TaskWrite{Value: record})
	return record.ID, nil
}

func (t *transaction) Document(address DocumentAddress, definition DocumentDefinition) (*delta.Object, error) {
	if err := t.open(); err != nil {
		return nil, err
	}
	if definition.Kind != address.Kind || definition.Version < 1 || definition.Initial == nil {
		return nil, fmt.Errorf("invalid definition for document %q", address.Kind)
	}
	key := addressIdentity(address)
	for _, doc := range t.documents {
		if addressIdentity(doc.address) == key {
			if doc.definition.Version != definition.Version {
				return nil, fmt.Errorf("document %q has conflicting versions", address.Kind)
			}
			return doc.object, nil
		}
	}

	doc := &heldDocument{address: address, definition: definition}
	if current, ok := t.session.getCached(key); ok {
		doc.stored = current
	} else {
		record, err := t.session.storage.FindDocument(t.ctx, address, CurrentDocumentPoint)
		if err != nil {
			return nil, err
		}
		if record != nil {
			stored, err := t.session.storage.Document(t.ctx, record.ID, CurrentDocumentPoint)
			if err != nil {
				return nil, err
			}
			if stored == nil {
				return nil, fmt.Errorf("document %d disappeared while loading", record.ID)
			}
			doc.stored = *stored
			if !t.session.readOnly {
				t.session.putCached(key, cloneDocument(*stored))
			}
		}
	}
	var value JSONObject
	if doc.stored.Record.ID == 0 {
		doc.create = true
		if address.Scope.Kind == ScopeConversation {
			if err := t.requireConversation(address.Scope.ConversationID); err != nil {
				return nil, err
			}
		}
		id, err := t.session.storage.MintID()
		if err != nil {
			return nil, err
		}
		doc.stored.Record = DocumentRecord{ID: DocumentID(id), Kind: address.Kind, Key: address.Key, Scope: address.Scope,
			History: definition.History, Fork: definition.Fork}
		value, err = definition.Initial()
		if err != nil {
			return nil, err
		}
	} else {
		value = doc.stored.Value
		if doc.stored.Record.History != definition.History || doc.stored.Record.Fork != definition.Fork {
			return nil, fmt.Errorf("document %q scope semantics changed", address.Kind)
		}
		if doc.stored.Version != definition.Version {
			if doc.stored.Version > definition.Version || definition.Migrate == nil {
				return nil, fmt.Errorf("unsupported version %d for document %q", doc.stored.Version, address.Kind)
			}
			var err error
			cloned, _ := delta.Clone(value).(JSONObject)
			value, err = definition.Migrate(cloned, doc.stored.Version)
			if err != nil {
				return nil, err
			}
			doc.migrate = true
		}
	}
	doc.object = delta.NewObject(value)
	t.documents = append(t.documents, doc)
	return doc.object, nil
}

func (t *transaction) assemble() (sessionBatch, error) {
	batch := sessionBatch{writes: t.writes, docs: make(map[documentIdentity]StoredDocument)}
	for _, doc := range t.documents {
		value, ops := doc.object.Detach()
		if len(ops) == 0 && !doc.create && !doc.migrate {
			continue
		}
		base := doc.create || doc.migrate
		if !base && doc.definition.CheckpointWhen != nil {
			var err error
			base, err = doc.definition.CheckpointWhen(value, ops, CheckpointInfo{DeltasSinceBase: doc.stored.DeltasSinceBase})
			if err != nil {
				return sessionBatch{}, err
			}
		}
		content := DocumentContent{Kind: ContentDelta, Version: doc.definition.Version, Ops: ops}
		doc.stored.DeltasSinceBase++
		if base {
			content.Kind, content.Value, content.Ops = ContentBase, value, nil
			doc.stored.DeltasSinceBase = 0
		}
		if doc.create {
			batch.writes = append(batch.writes, DocumentCreateWrite{Record: doc.stored.Record, Content: content})
		} else {
			batch.writes = append(batch.writes, DocumentChangeWrite{ID: doc.stored.Record.ID, Content: content})
		}
		doc.stored.Version, doc.stored.Value = doc.definition.Version, value
		batch.docs[addressIdentity(doc.address)] = doc.stored
		batch.requiresImmediate = batch.requiresImmediate || doc.create || doc.migrate
	}
	return batch, nil
}
