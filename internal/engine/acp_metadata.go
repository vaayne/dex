package engine

import "encoding/json/v2"

// ACPCost is the cumulative cost that the CLI reports in its own currency.
type ACPCost struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
}

// ACPUsage is the last reported use and size of the CLI context window.
type ACPUsage struct {
	Used int64    `json:"used"`
	Size int64    `json:"size"`
	Cost *ACPCost `json:"cost,omitzero"`
}

// AcpMetadata contains partial reports for one CLI session.
type AcpMetadata struct {
	Usage        *ACPUsage
	costReported bool
}

// Merge applies fields that the CLI reported. An omitted cost keeps the last known cost.
func (m *AcpMetadata) Merge(update AcpMetadata) {
	if update.Usage != nil {
		usage := *update.Usage
		if !update.costReported && usage.Cost == nil && m.Usage != nil {
			usage.Cost = m.Usage.Cost
		}
		m.Usage = &usage
		m.costReported = m.costReported || update.costReported
	}
}

func (u acpNotification) metadata() AcpMetadata {
	if u.Type != "usage_update" || u.Size <= 0 || u.Used < 0 {
		return AcpMetadata{}
	}
	report := AcpMetadata{Usage: &u.ACPUsage}
	if len(u.Cost) != 0 {
		var cost *ACPCost
		if json.Unmarshal(u.Cost, &cost) == nil {
			report.Usage.Cost, report.costReported = cost, true
		}
	}
	return report
}
