package ai

import (
	"encoding/json/v2"
	"strings"
)

// A response can contain duplicate aliases in the same delta. Order matters.
var reasoningFields = [...]string{"reasoning_content", "reasoning", "reasoning_text"}

type completionReasoning struct {
	field, latest, opaque string
	details, legacy       []JSONObject
}

func validDetail(d JSONObject) bool {
	if _, ok := d["id"].(string); !ok && d["id"] != nil {
		return false
	}
	if v, exists := d["index"]; exists {
		if _, ok := v.(float64); !ok {
			return false
		}
	}
	if v, exists := d["format"]; exists {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	var valid bool
	switch d["type"] {
	case "reasoning.text":
		if _, ok := d["signature"].(string); !ok && d["signature"] != nil {
			return false
		}
		_, valid = d["text"].(string)
	case "reasoning.summary":
		_, valid = d["summary"].(string)
	case "reasoning.encrypted":
		_, valid = d["data"].(string)
	}
	return valid
}

func (r *completionReasoning) addDetail(d JSONObject) {
	if s, _ := d["signature"].(string); s != "" && d["type"] == "reasoning.text" && d["text"] == nil {
		d["text"] = ""
	}
	if !validDetail(d) {
		return
	}
	if n := len(r.details); n > 0 && d["type"] != "reasoning.encrypted" {
		last := r.details[n-1]
		if last["type"] == d["type"] && (last["index"] == nil || d["index"] == nil || last["index"] == d["index"]) {
			k := "text"
			if d["type"] == "reasoning.summary" {
				k = "summary"
			}
			a, _ := last[k].(string)
			b, _ := d[k].(string)
			last[k] = a + b
			for _, key := range []string{"id", "index", "format", "signature"} {
				if key == "signature" && (k != "text" || d[key] == "") {
					continue
				}
				if d[key] != nil && (last[key] == nil || key != "id" && last[key] == "") {
					last[key] = d[key]
				}
			}
			return
		}
	}
	r.details = append(r.details, d)
}

func (r *completionReasoning) delta(a *relayOutput, event JSONObject) error {
	choices, _ := event["choices"].([]any)
	for _, raw := range choices {
		choice, _ := raw.(JSONObject)
		if index, _ := choice["index"].(float64); index != 0 {
			continue
		}
		delta, _ := choice["delta"].(JSONObject)
		details, _ := delta["reasoning_details"].([]any)
		for _, raw := range details {
			d, _ := raw.(JSONObject)
			r.addDetail(d)
		}
		if opaque, _ := delta["reasoning_opaque"].(string); opaque != "" {
			r.opaque = opaque
		}
		var text string
		for _, k := range reasoningFields {
			if v, _ := delta[k].(string); v != "" {
				// Opaque state follows the latest segment. Plain text keeps the first field.
				r.latest = k
				if r.field == "" {
					r.field = k
				}
				text = v
				break
			}
		}
		if text == "" && len(r.details) == 0 && r.opaque == "" {
			continue
		}
		if a.thinkingIndex < 0 {
			a.thinkingIndex = a.append(ThinkingContent{})
		}
		if text != "" {
			if err := a.thinking(a.thinkingIndex, text); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *completionReasoning) finish(a *relayOutput, m *Model) error {
	if a.thinkingIndex < 0 {
		return nil
	}
	block, ok := a.message.Content[a.thinkingIndex].(ThinkingContent)
	if !ok {
		return nil
	}
	if r.opaque != "" {
		r.field = r.latest
	}
	if m.ProviderMeta.DirectoryID == "opencode-go" && r.field == "reasoning" {
		r.field = "reasoning_content"
	}
	block.ThinkingSignature = r.field
	var data any
	if len(r.details) > 0 {
		data = r.details
	} else if r.opaque != "" {
		obj := JSONObject{"reasoning_opaque": r.opaque}
		if r.field != "" {
			obj["field"] = r.field
		}
		data = obj
	}
	if data != nil {
		encoded, err := json.Marshal(data, json.Deterministic(true))
		if err != nil {
			return err
		}
		block.ThinkingSignature = string(encoded)
	}
	a.message.Content[a.thinkingIndex] = block
	return nil
}

// Imported signatures are data. Only a known reasoning field may become a request key.
func (r *completionReasoning) read(sig string, first bool) {
	switch {
	case strings.HasPrefix(sig, "["):
		var details []JSONObject
		if json.Unmarshal([]byte(sig), &details) != nil {
			return
		}
		for _, d := range details {
			if !validDetail(d) {
				return
			}
		}
		if len(r.details) == 0 {
			r.details = details
		}
	case strings.HasPrefix(sig, "{"):
		var obj JSONObject
		if json.Unmarshal([]byte(sig), &obj) != nil {
			return
		}
		opaque, _ := obj["reasoning_opaque"].(string)
		if opaque == "" {
			return
		}
		if _, exists := obj["field"]; !exists {
			r.field = ""
			r.opaque = opaque
			return
		}
		for _, k := range reasoningFields {
			if obj["field"] == k {
				r.field = k
				r.opaque = opaque
				return
			}
		}
	case first && r.opaque == "":
		for _, k := range reasoningFields {
			if sig == k {
				r.field = k
				return
			}
		}
	}
}

func (r *completionReasoning) readLegacy(sig string) {
	var d JSONObject
	if !strings.HasPrefix(sig, "{") || json.Unmarshal([]byte(sig), &d) != nil || !validDetail(d) {
		return
	}
	if id, _ := d["id"].(string); id != "" && d["type"] == "reasoning.encrypted" && d["data"] != "" {
		r.legacy = append(r.legacy, d)
	}
}

func (r *completionReasoning) replay(m *Model, msg JSONObject, thoughts, visible []string) {
	if len(r.details) == 0 {
		r.details = r.legacy
	}
	if len(r.details) > 0 {
		msg["reasoning_details"] = r.details
	} else if r.opaque != "" {
		msg["reasoning_opaque"] = r.opaque
	}
	if len(thoughts) != 0 {
		if flag := m.Capabilities.Completions.RequiresThinkingAsText; flag != nil && *flag {
			parts := []JSONObject{{"type": "text", "text": strings.Join(thoughts, "\n\n")}}
			for _, text := range visible {
				parts = append(parts, JSONObject{"type": "text", "text": text})
			}
			msg["content"] = parts
		} else if len(r.details) == 0 && r.field != "" {
			if m.ProviderMeta.DirectoryID == "opencode-go" && r.field == "reasoning" {
				r.field = "reasoning_content"
			}
			msg[r.field] = strings.Join(thoughts, "\n")
		}
	}
	if m.ProviderMeta.Reasoning && msg["reasoning_content"] == nil && m.needsReasoningContent() {
		msg["reasoning_content"] = ""
	}
}
