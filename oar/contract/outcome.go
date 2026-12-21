package contract

import "encoding/json"

// OutcomeString extracts a string outcome value used by compaction and turn
// events. It returns "" for an empty or non-string payload.
func OutcomeString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var word string
	if json.Unmarshal(raw, &word) == nil {
		return word
	}
	return ""
}
