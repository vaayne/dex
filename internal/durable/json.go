package durable

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"

	"github.com/vaayne/dex/internal/ai"
)

func ToJSONValue(value any) (JSONValue, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var result JSONValue
	err = json.Unmarshal(data, &result)
	return result, err
}
func FromJSONValue[T any](value JSONValue) (T, error) {
	var result T
	data, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(data, &result)
	}
	return result, err
}

func (record *EntryRecord) UnmarshalJSON(data []byte) error {
	type plain EntryRecord
	var wire struct {
		plain
		Model []jsontext.Value `json:"model"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	messages, err := decodeMessages(wire.Model)
	if err != nil {
		return err
	}
	*record = EntryRecord(wire.plain)
	record.Model = messages
	return nil
}

func (edit *ContextEdit) UnmarshalJSON(data []byte) error {
	type plain ContextEdit
	var wire struct {
		plain
		Messages []jsontext.Value `json:"messages"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	messages, err := decodeMessages(wire.Messages)
	if err != nil {
		return err
	}
	*edit = ContextEdit(wire.plain)
	edit.Messages = messages
	return nil
}

func decodeMessages(raw []jsontext.Value) ([]ai.Message, error) {
	if raw == nil {
		return nil, nil
	}
	result := make([]ai.Message, 0, len(raw))
	for _, data := range raw {
		message, err := ai.DecodeMessage(data)
		if err != nil {
			return nil, err
		}
		result = append(result, message)
	}
	return result, nil
}

func ToJSONObject(value any) (JSONObject, error) {
	result, err := ToJSONValue(value)
	if err != nil {
		return nil, err
	}
	object, ok := result.(JSONObject)
	if !ok {
		return nil, fmt.Errorf("expected a JSON object")
	}
	return object, nil
}

func DecodeUserContent(value JSONValue) (UserInput, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return ai.DecodeUserContent(data)
}

func (draft *EntryDraft) UnmarshalJSON(data []byte) error {
	type plain EntryDraft
	var wire struct {
		plain
		Model []jsontext.Value `json:"model"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	messages, err := decodeMessages(wire.Model)
	if err != nil {
		return err
	}
	*draft = EntryDraft(wire.plain)
	draft.Model = messages
	return nil
}
