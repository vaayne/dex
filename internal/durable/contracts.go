package durable

import (
	"context"

	"github.com/vaayne/dex/internal/chord/delta"
)

// Tx admits changes against one committed snapshot.
type Tx interface {
	CreateConversation(...ConversationCreate) (ConversationRecord, error)
	Entry(EntryID) (*EntryRecord, error)
	ScanEntries(EntryQuery, int, Cursor) (Page[EntryRecord, Cursor], error)
	Task(TaskID) (*RawTask, error)
	SaveTask(RawTask) error
	CreateTask(AnyTask, JSONValue, TaskOptions) (TaskID, error)
	Document(DocumentAddress, DocumentDefinition) (*delta.Object, error)
	LatestHeadMarker(ConversationID) (*EntryRecord, error)
	AppendEntry(ConversationID, EntryDraft) (EntryRecord, error)
	Submission(SubmissionID) (*SubmissionRecord, error)
	SubmissionByRequest(ConversationID, string) (*SubmissionRecord, error)
	CreateSubmission(SubmissionCreate) (SubmissionRecord, error)
	PlaceSubmission(SubmissionID, EntryID) error
	SettleSubmission(SubmissionID, SubmissionSettlement) error
}

type DocumentReader interface {
	Snapshot(context.Context, DocumentAddress, DocumentPoint) (*StoredDocument, error)
}

type DocumentObserver interface {
	WatchDocument(context.Context, DocumentAddress) (DocumentWatch, error)
}

type DocumentWatch interface {
	Snapshot() StoredDocument
	Changes() <-chan StoredDocument
	Close()
}

type CommitPersistence string

const (
	PersistImmediate CommitPersistence = "immediate"
	PersistDeferred  CommitPersistence = "deferred"
)

type CommitOptions struct {
	Persistence CommitPersistence
	WithinMs    *float64
}

type AnyTask interface {
	Kind() string
	Version() int
	Initial(JSONValue) (JSONValue, error)
}

type AnySignalSource interface {
	Kind() string
	Validate(JSONValue) error
}

type ErasedSignalState struct {
	Expired bool
	Value   JSONValue
}
