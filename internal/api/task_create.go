package api

import "encoding/json/v2"

// UnmarshalJSON rejects unknown execution options. Ignoring an option can
// start a Task on a machine that the caller did not select.
func (t *TaskCreate) UnmarshalJSON(data []byte) error {
	type input TaskCreate
	return json.Unmarshal(data, (*input)(t), json.RejectUnknownMembers(true))
}
