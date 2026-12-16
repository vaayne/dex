package engine

import "github.com/recally-io/dex/internal/vault"

func BuiltInSchemaExtensions() []*Extension {
	coding := codingTools(nil, 0, vault.Snapshot{})
	return []*Extension{
		toolSearchExtension(),
		coding,
		runnerCodingTools(CLITools{}, nil, coding),
		(&memoryRepo{}).Extension("bot", CLITools{}, nil),
	}
}
