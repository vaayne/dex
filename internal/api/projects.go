package api

import "encoding/json/v2"

// Reject attempts to supply or replace the server-owned Main or Bot.
func (p *CreateProjectInput) UnmarshalJSON(data []byte) error {
	type input CreateProjectInput
	return json.Unmarshal(data, (*input)(p), json.RejectUnknownMembers(true))
}

func (p *UpdateProjectInput) UnmarshalJSON(data []byte) error {
	type input UpdateProjectInput
	return json.Unmarshal(data, (*input)(p), json.RejectUnknownMembers(true))
}
