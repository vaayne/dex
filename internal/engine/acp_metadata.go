package engine

import (
	"encoding/json/v2"
	"strings"
	"unicode"
)

// ACPCommand is a slash command advertised by the CLI, without a leading slash.
type ACPCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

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
	ProtocolVersion int
	ImagePrompt     bool
	Usage           *ACPUsage
	Commands        []ACPCommand
	Config          *AcpCurrentConfig
	costReported    bool
}

// AcpCurrentConfig reports the CLI's current model and mode, not the saved Dex choices.
type AcpCurrentConfig struct {
	ModelID string
	Mode    string
}

// Merge applies fields that the CLI reported. An omitted cost keeps the last known cost.
func (m *AcpMetadata) Merge(update AcpMetadata) {
	if update.ProtocolVersion != 0 {
		m.ProtocolVersion, m.ImagePrompt = update.ProtocolVersion, update.ImagePrompt
	}
	if update.Usage != nil {
		usage := *update.Usage
		if !update.costReported && usage.Cost == nil && m.Usage != nil {
			usage.Cost = m.Usage.Cost
		}
		m.Usage = &usage
		m.costReported = m.costReported || update.costReported
	}
	if update.Commands != nil {
		m.Commands = update.Commands
	}
	if update.Config != nil {
		m.Config = update.Config
	}
}

func (u acpNotification) metadata() AcpMetadata {
	switch u.Type {
	case "usage_update":
		if u.Size > 0 && u.Used >= 0 {
			report := AcpMetadata{Usage: &u.ACPUsage}
			if len(u.Cost) != 0 {
				var cost *ACPCost
				if json.Unmarshal(u.Cost, &cost) == nil {
					report.Usage.Cost, report.costReported = cost, true
				}
			}
			return report
		}
	case "available_commands_update":
		if u.Commands != nil {
			commands := make([]ACPCommand, 0, min(len(u.Commands), 128))
			for _, cmd := range u.Commands[:min(len(u.Commands), 128)] {
				if cmd.Name == "" || len(cmd.Name) > 128 || strings.HasPrefix(cmd.Name, "/") || strings.ContainsFunc(cmd.Name, unicode.IsSpace) {
					continue
				}
				cmd.Description = acpPrefix(cmd.Description, 512)
				commands = append(commands, cmd)
			}
			return AcpMetadata{Commands: commands}
		}
	}
	return AcpMetadata{}
}
