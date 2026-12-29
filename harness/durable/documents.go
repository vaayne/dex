package durable

import (
	"context"
	"fmt"

	"github.com/vaayne/dex/harness/durable/delta"
)

type DocumentSemantics struct {
	History DocumentHistory
	Fork    DocumentFork
}

type CheckpointInfo struct{ DeltasSinceBase int }

type DocDefinition[T any] struct {
	DocumentSemantics
	Scope          DocumentScope
	Kind           string
	Version        int
	Initial        func() T
	Migrate        func(JSONObject, int) (T, error)
	CheckpointWhen func(JSONObject, []Op, CheckpointInfo) bool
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

func resolveScope(kind string, scope DocumentScope, owner any) (DocumentRecordScope, error) {
	out := DocumentRecordScope{Kind: scope}
	switch scope {
	case ScopeSession:
		if owner != nil {
			return out, fmt.Errorf("document %q belongs to the session", kind)
		}
	case ScopeConversation:
		id, ok := owner.(ConversationID)
		if !ok || id < 1 || id > MaxID {
			return out, fmt.Errorf("document %q requires a conversation ID", kind)
		}
		out.ConversationID = id
	case ScopeTask:
		id, ok := owner.(TaskID)
		if !ok || id < 1 || id > MaxID {
			return out, fmt.Errorf("document %q requires a task ID", kind)
		}
		out.TaskID = id
	default:
		return out, fmt.Errorf("unknown document scope %q", scope)
	}
	return out, nil
}

func TxDoc[T any](tx Tx, token DocToken[T], owner any) (*delta.Object, error) {
	d := token.definition
	scope, err := resolveScope(d.Kind, d.Scope, owner)
	if err != nil {
		return nil, err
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
	if d.CheckpointWhen != nil {
		e.CheckpointWhen = func(value JSONObject, ops []Op, info CheckpointInfo) (bool, error) {
			return d.CheckpointWhen(value, ops, info), nil
		}
	}
	return tx.Document(DocumentAddress{Kind: d.Kind, Scope: scope}, e)
}

func DecodeDoc[T any](value JSONObject) (T, error) { return FromJSONValue[T](value) }

func Snapshot[T any](ctx context.Context, reader DocumentReader, token DocToken[T], owner any) (*T, error) {
	d := token.definition
	scope, err := resolveScope(d.Kind, d.Scope, owner)
	if err != nil {
		return nil, err
	}
	stored, err := reader.Snapshot(ctx, DocumentAddress{Kind: d.Kind, Scope: scope}, CurrentDocumentPoint)
	if err != nil || stored == nil {
		return nil, err
	}
	var value T
	switch {
	case stored.Version == d.Version:
		value, err = DecodeDoc[T](stored.Value)
	case stored.Version < d.Version && d.Migrate != nil:
		value, err = d.Migrate(stored.Value, stored.Version)
	default:
		return nil, fmt.Errorf("unsupported version %d for document %q", stored.Version, d.Kind)
	}
	if err != nil {
		return nil, err
	}
	return &value, nil
}

// SnapshotObject returns the current JSON object of a document without decoding into T when its
// stored version matches the definition. It migrates and re-encodes only when the stored version
// is older.
func SnapshotObject[T any](ctx context.Context, reader DocumentReader, token DocToken[T], owner any) (JSONObject, error) {
	d := token.definition
	scope, err := resolveScope(d.Kind, d.Scope, owner)
	if err != nil {
		return nil, err
	}
	stored, err := reader.Snapshot(ctx, DocumentAddress{Kind: d.Kind, Scope: scope}, CurrentDocumentPoint)
	if err != nil || stored == nil {
		return nil, err
	}
	switch {
	case stored.Version == d.Version:
		return stored.Value, nil
	case stored.Version < d.Version && d.Migrate != nil:
		value, err := d.Migrate(stored.Value, stored.Version)
		if err != nil {
			return nil, err
		}
		return ToJSONObject(value)
	default:
		return nil, fmt.Errorf("unsupported version %d for document %q", stored.Version, d.Kind)
	}
}
