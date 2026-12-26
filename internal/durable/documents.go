package durable

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/internal/chord/delta"
)

type DocumentSemantics struct {
	History DocumentHistory
	Fork    DocumentFork
}

type ConversationSemantics struct{ DocumentSemantics }

func NewLatestConversationSemantics(fork DocumentFork) ConversationSemantics {
	return ConversationSemantics{DocumentSemantics{History: HistoryLatest, Fork: fork}}
}

func NewRewindableConversationSemantics(fork DocumentFork) ConversationSemantics {
	return ConversationSemantics{DocumentSemantics{History: HistoryRewindable, Fork: fork}}
}

type CheckpointInfo struct{ DeltasSinceBase int }

type DocDefinition[T any] struct {
	DocumentSemantics
	Scope             DocumentScope
	Kind              string
	Version           int
	Initial           func() T
	Migrate           func(JSONObject, int) (T, error)
	CheckpointWhen    func(T, []Op, CheckpointInfo) bool
	CheckpointWhenRaw func(JSONObject, []Op, CheckpointInfo) bool
}

type DocToken[T any] struct{ definition DocDefinition[T] }

func DefineDoc[T any](definition DocDefinition[T]) DocToken[T] {
	if definition.Scope == "" {
		definition.Scope = ScopeSession
		if definition.History != "" {
			definition.Scope = ScopeConversation
		}
	}
	return DocToken[T]{definition: definition}
}

type DocumentDefinition struct {
	Kind    string
	Version int
	DocumentSemantics
	Initial        func() (JSONObject, error)
	Migrate        func(JSONObject, int) (JSONObject, error)
	CheckpointWhen func(JSONObject, []Op, CheckpointInfo) (bool, error)
}

func TxDoc[T any](tx Tx, token DocToken[T], owner any) (*delta.Object, error) {
	d := token.definition
	scope := DocumentRecordScope{Kind: d.Scope}
	switch d.Scope {
	case ScopeSession:
		if owner != nil {
			return nil, fmt.Errorf("document %q belongs to the session", d.Kind)
		}
	case ScopeConversation:
		id, ok := owner.(ConversationID)
		if !ok || id < 1 || id > MaxID {
			return nil, fmt.Errorf("document %q requires a conversation ID", d.Kind)
		}
		scope.ConversationID = id
	case ScopeTask:
		id, ok := owner.(TaskID)
		if !ok || id < 1 || id > MaxID {
			return nil, fmt.Errorf("document %q requires a task ID", d.Kind)
		}
		scope.TaskID = id
	default:
		return nil, fmt.Errorf("unknown document scope %q", d.Scope)
	}

	e := DocumentDefinition{Kind: d.Kind, Version: d.Version, DocumentSemantics: d.DocumentSemantics}
	if d.Initial != nil {
		e.Initial = func() (JSONObject, error) { return ToJSONObject(d.Initial()) }
	}
	if d.Migrate != nil {
		e.Migrate = func(value JSONObject, from int) (JSONObject, error) {
			next, err := d.Migrate(value, from)
			if err != nil {
				return nil, err
			}
			return ToJSONObject(next)
		}
	}
	e.CheckpointWhen = func(value JSONObject, ops []Op, info CheckpointInfo) (bool, error) {
		if d.CheckpointWhenRaw != nil {
			return d.CheckpointWhenRaw(value, ops, info), nil
		}
		if d.CheckpointWhen != nil {
			typed, err := DecodeDoc[T](value)
			if err != nil {
				return false, err
			}
			return d.CheckpointWhen(typed, ops, info), nil
		}
		return false, nil
	}
	return tx.Document(DocumentAddress{Kind: d.Kind, Scope: scope}, e)
}

func DecodeDoc[T any](value JSONObject) (T, error) {
	return FromJSONValue[T](value)
}

func Snapshot[T any](ctx context.Context, reader DocumentReader, token DocToken[T], owner any) (*T, error) {
	definition := token.definition
	scope := DocumentRecordScope{Kind: definition.Scope}
	switch definition.Scope {
	case ScopeSession:
		if owner != nil {
			return nil, fmt.Errorf("document %q belongs to the session", definition.Kind)
		}
	case ScopeConversation:
		id, ok := owner.(ConversationID)
		if !ok || id < 1 || id > MaxID {
			return nil, fmt.Errorf("document %q requires a conversation ID", definition.Kind)
		}
		scope.ConversationID = id
	case ScopeTask:
		id, ok := owner.(TaskID)
		if !ok || id < 1 || id > MaxID {
			return nil, fmt.Errorf("document %q requires a task ID", definition.Kind)
		}
		scope.TaskID = id
	default:
		return nil, fmt.Errorf("unknown document scope %q", definition.Scope)
	}
	stored, err := reader.Snapshot(ctx, DocumentAddress{Kind: definition.Kind, Scope: scope}, CurrentDocumentPoint)
	if err != nil || stored == nil {
		return nil, err
	}
	var value T
	switch {
	case stored.Version == definition.Version:
		value, err = DecodeDoc[T](stored.Value)
	case stored.Version < definition.Version && definition.Migrate != nil:
		value, err = definition.Migrate(stored.Value, stored.Version)
	default:
		return nil, fmt.Errorf("unsupported version %d for document %q", stored.Version, definition.Kind)
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}
