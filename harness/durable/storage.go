package durable

import (
	"context"

	"github.com/vaayne/dex/harness/durable/delta"
)

type Op = delta.Op
type Cursor map[string]JSONValue
type ScanOrder string

const (
	ScanAscending  ScanOrder = "ascending"
	ScanDescending ScanOrder = "descending"
)

type Page[T, C any] struct {
	Items []T
	Next  *C
}
type ConversationQuery struct {
	OwnerConversationID *ConversationID
	OwnerTaskID         *TaskID
	Order               *ScanOrder
}
type EntryQuery struct {
	// OmitData skips extension payloads when only model context is needed.
	OmitData               bool
	ConversationID         ConversationID
	MinEntryID, MaxEntryID *EntryID
	Order                  *ScanOrder
}
type TaskQuery struct {
	ConversationID             *ConversationID
	Kind                       *string
	Status                     *TaskStatus
	AbortRequested, Background *bool
	Order                      *ScanOrder
}
type SubmissionQuery struct {
	ConversationID *ConversationID
	Status         *SubmissionStatus
	Order          *ScanOrder
}

type DocumentScope string
type DocumentHistory string
type DocumentFork string
type DocumentContentKind string

const (
	ScopeSession      DocumentScope       = "session"
	ScopeConversation DocumentScope       = "conversation"
	ScopeTask         DocumentScope       = "task"
	HistoryLatest     DocumentHistory     = "latest"
	HistoryRewindable DocumentHistory     = "rewindable"
	ForkCurrent       DocumentFork        = "current"
	ForkInitial       DocumentFork        = "initial"
	ForkAsOf          DocumentFork        = "asOf"
	ContentBase       DocumentContentKind = "base"
	ContentDelta      DocumentContentKind = "delta"
)

type DocumentRecordScope struct {
	Kind           DocumentScope  `json:"kind"`
	ConversationID ConversationID `json:"conversationId,omitzero"`
	TaskID         TaskID         `json:"taskId,omitzero"`
}
type DocumentRecord struct {
	ID        DocumentID          `json:"id"`
	Kind      string              `json:"kind"`
	Key       *string             `json:"key,omitempty"`
	Scope     DocumentRecordScope `json:"scope"`
	History   DocumentHistory     `json:"history,omitempty"`
	Fork      DocumentFork        `json:"fork,omitempty"`
	CreatedAt Seq                 `json:"createdAt,omitzero"`
	RetiredAt *Seq                `json:"retiredAt,omitempty"`
}
type DocumentCreate = DocumentRecord
type DocumentPoint struct {
	Current bool
	Seq     Seq
}

var CurrentDocumentPoint = DocumentPoint{Current: true}

type DocumentAddress struct {
	Kind  string
	Scope DocumentRecordScope
	Key   *string
}
type DocumentQuery struct {
	Scope DocumentRecordScope
	At    DocumentPoint
	Kind  *string
}
type DocumentContent struct {
	Version int                 `json:"version"`
	Kind    DocumentContentKind `json:"kind"`
	Value   JSONObject          `json:"value,omitzero"`
	Ops     []Op                `json:"ops,omitzero"`
}
type DocumentCopySource struct {
	ID DocumentID
	At DocumentPoint
}
type StoredDocument struct {
	Record          DocumentRecord
	Version         int
	Value           JSONObject
	DeltasSinceBase int
}
type EntryAt struct {
	Entry     EntryRecord
	CommitSeq Seq
}

type StorageWrite interface{ storageWrite() }
type ConversationWrite struct{ Value ConversationRecord }
type EntryWrite struct{ Value EntryRecord }
type TaskWrite struct{ Value RawTask }
type SubmissionWrite struct{ Value SubmissionRecord }
type DocumentCreateWrite struct {
	Record  DocumentCreate
	Content DocumentContent
}
type DocumentCopyWrite struct {
	Record DocumentCreate
	Source DocumentCopySource
}
type DocumentRetireWrite struct{ ID DocumentID }

func (DocumentRetireWrite) storageWrite() {}

type DocumentChangeWrite struct {
	ID      DocumentID
	Content DocumentContent
}

func (ConversationWrite) storageWrite()   {}
func (EntryWrite) storageWrite()          {}
func (TaskWrite) storageWrite()           {}
func (SubmissionWrite) storageWrite()     {}
func (DocumentCreateWrite) storageWrite() {}
func (DocumentCopyWrite) storageWrite()   {}
func (DocumentChangeWrite) storageWrite() {}

type CommitResultKind string

const (
	CommitStored  CommitResultKind = "stored"
	CommitRefused CommitResultKind = "refused"
)

type CommitResult struct {
	Kind    CommitResultKind
	Stored  int
	Refused error
}

type Storage interface {
	Commit(context.Context, [][]StorageWrite, func(int, Seq)) (CommitResult, error)
	MintID() (int64, error)
	Conversation(context.Context, ConversationID) (*ConversationRecord, error)
	ScanConversations(context.Context, ConversationQuery, int, Cursor) (Page[ConversationRecord, Cursor], error)
	Entry(context.Context, EntryID) (*EntryAt, error)
	VisibleEntry(context.Context, ConversationID, EntryID) (*EntryAt, error)
	FindLatestHeadMarker(context.Context, ConversationID, *EntryID) (*EntryRecord, error)
	ScanEntries(context.Context, EntryQuery, int, Cursor) (Page[EntryRecord, Cursor], error)
	Task(context.Context, TaskID) (*RawTask, error)
	ScanTasks(context.Context, TaskQuery, int, Cursor) (Page[RawTask, Cursor], error)
	Submission(context.Context, SubmissionID) (*SubmissionRecord, error)
	ScanSubmissions(context.Context, SubmissionQuery, int, Cursor) (Page[SubmissionRecord, Cursor], error)
	SubmissionByRequest(context.Context, ConversationID, string) (*SubmissionRecord, error)
	FindDocument(context.Context, DocumentAddress, DocumentPoint) (*DocumentRecord, error)
	Document(context.Context, DocumentID, DocumentPoint) (*StoredDocument, error)
	ScanDocuments(context.Context, DocumentQuery, int, Cursor) (Page[DocumentRecord, Cursor], error)
	Close(context.Context) error
}
