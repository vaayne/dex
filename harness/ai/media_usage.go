package ai

import "encoding/json/v2"

// Decode billing separately. A malformed payload can still carry valid usage.
func reportedMediaUsage(raw []byte) *Usage {
	var reply struct {
		Usage mediaUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &reply) != nil {
		return nil
	}
	return reply.Usage.reported()
}

// OpenAI returns token counts for image and some transcription models.
// A duration alone cannot be added to the token ledger.
type mediaUsage struct {
	Input  *int     `json:"input_tokens"`
	Output *int     `json:"output_tokens"`
	Total  *int     `json:"total_tokens"`
	Cost   *float64 `json:"cost"`
}

func (u mediaUsage) reported() *Usage {
	if u.Input == nil && u.Output == nil && u.Total == nil && u.Cost == nil {
		return nil
	}
	var out Usage
	if u.Input != nil {
		out.Input = *u.Input
	}
	if u.Output != nil {
		out.Output = *u.Output
	}
	if u.Total != nil {
		out.TotalTokens = *u.Total
	}
	if u.Cost != nil {
		out.Cost.Total = *u.Cost
	}
	if out.Input < 0 || out.Output < 0 || out.TotalTokens < 0 || out.Cost.Total < 0 {
		return nil
	}
	return &out
}
