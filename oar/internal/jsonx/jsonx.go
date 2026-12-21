// Package jsonx contains small decoding helpers shared inside the OAR module.
package jsonx

import "encoding/json"

// DecodeParams decodes a JSON object and returns nil when it is absent or not an object.
func DecodeParams(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return map[string]any{}
	}
	var out map[string]any
	if json.Unmarshal(raw, &out) != nil || out == nil {
		return map[string]any{}
	}
	return out
}

func Map(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func String(v any) string {
	s, _ := v.(string)
	return s
}

func Strings(v any) []string {
	list, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func Marshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

func Copy(b json.RawMessage) json.RawMessage {
	if b == nil {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}
