package api

import "encoding/json/v2"

// A Session determines its context. Never discard an unsupported override.
func (m *MessageInput) UnmarshalJSON(data []byte) error {
	type input MessageInput
	return json.Unmarshal(data, (*input)(m), json.RejectUnknownMembers(true))
}

func (m *ClearContextJSONRequestBody) UnmarshalJSON(data []byte) error {
	type input ClearContextJSONRequestBody
	return json.Unmarshal(data, (*input)(m), json.RejectUnknownMembers(true))
}

func (m *ContinueSessionJSONRequestBody) UnmarshalJSON(data []byte) error {
	type input ContinueSessionJSONRequestBody
	return json.Unmarshal(data, (*input)(m), json.RejectUnknownMembers(true))
}

func (m *CompactSessionJSONRequestBody) UnmarshalJSON(data []byte) error {
	type input CompactSessionJSONRequestBody
	return json.Unmarshal(data, (*input)(m), json.RejectUnknownMembers(true))
}

func (m *ForkSessionJSONRequestBody) UnmarshalJSON(data []byte) error {
	type input ForkSessionJSONRequestBody
	return json.Unmarshal(data, (*input)(m), json.RejectUnknownMembers(true))
}
