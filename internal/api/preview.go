package api

import "encoding/json/v2"

// The generated decoder accepts unknown fields by default. Reject address overrides.
func (p *PreviewInput) UnmarshalJSON(data []byte) error {
	type input PreviewInput
	return json.Unmarshal(data, (*input)(p), json.RejectUnknownMembers(true))
}
