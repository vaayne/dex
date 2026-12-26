package harness

import (
	"github.com/vaayne/dex/internal/chord/delta"
	"github.com/vaayne/dex/internal/durable"
)

type generationTask struct{}

func (generationTask) Kind() string { return "pi.generation" }
func (generationTask) Version() int { return 3 }
func (generationTask) Initial(durable.JSONValue) (durable.JSONValue, error) {
	return durable.JSONObject{"phase": "prepare", "attempt": 1}, nil
}

func startRun(tx durable.Tx, conversation durable.ConversationID, live *delta.Object, placed boundaryResult, keepFailure bool) error {
	task, err := tx.CreateTask(generationTask{}, durable.JSONObject{}, durable.TaskOptions{
		Ownership: durable.TaskOwnership{Kind: durable.TaskOwnedByConversation}, ConversationID: &conversation,
	})
	if err != nil {
		return err
	}
	run, err := durable.ToJSONObject(LiveRun{TaskID: task, Inputs: placed.inputs, First: placed.first})
	if err != nil {
		return err
	}
	if err := live.Set("run", run); err != nil {
		return err
	}
	if !keepFailure {
		return live.Delete("runFailure")
	}
	return nil
}

func setObject(document *delta.Object, key string, value any) error {
	encoded, err := durable.ToJSONValue(value)
	if err != nil {
		return err
	}
	return document.Set(key, encoded)
}
