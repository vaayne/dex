package engine

import (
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

// AcpMetadata contains reports for one CLI session. A nil field leaves the prior report intact.
type AcpMetadata struct {
	Usage    *ACPUsage
	Commands []ACPCommand
}

func (u acpNotification) metadata() AcpMetadata {
	switch u.Type {
	case "usage_update":
		if u.Size > 0 && u.Used >= 0 {
			return AcpMetadata{Usage: &u.ACPUsage}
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
