package durable

import (
	"context"
	"time"

	"github.com/vaayne/dex/harness/durable/delta"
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

type CommitPersistence string

const (
	PersistImmediate CommitPersistence = "immediate"
	PersistDeferred  CommitPersistence = "deferred"
)

type CommitOptions struct {
	Persistence CommitPersistence
	Within      time.Duration // Maximum deferral. Set WithinSet to request zero.
	WithinSet   bool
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
