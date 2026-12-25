package api

import (
	"encoding/json/v2"
	"errors"
)

// Require an explicit empty domain to turn previews off.
func (p *PreviewSettings) UnmarshalJSON(data []byte) error {
	var v struct {
		Domain *string `json:"domain"`
	}
	if err := json.Unmarshal(data, &v, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if v.Domain == nil {
		return errors.New("missing preview domain")
	}
	p.Domain = *v.Domain
	return nil
}
