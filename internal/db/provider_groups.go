package db

import (
	"context"
	"encoding/json/v2"

	"github.com/vaayne/dex/internal/db/sqlc"
)

const DefaultProviderGroupThreshold = 95

// ProviderGroup lists OAR providers in selection order for one runtime.
type ProviderGroup struct {
	Runtime   string   `json:"runtime"`
	Members   []string `json:"members"`
	Threshold int      `json:"threshold"`
}

func (g *ProviderGroup) UnmarshalJSON(data []byte) error {
	type group ProviderGroup
	value := group{Threshold: DefaultProviderGroupThreshold}
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*g = ProviderGroup(value)
	return nil
}

func ReadProviderGroups(ctx context.Context, q *sqlc.Queries) ([]ProviderGroup, error) {
	raw, err := q.GetProviderGroups(ctx)
	if err != nil {
		return nil, err
	}
	var groups []ProviderGroup
	err = json.Unmarshal([]byte(raw), &groups)
	return groups, err
}
