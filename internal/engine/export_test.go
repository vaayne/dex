package engine

import "github.com/recally-io/dex/internal/vault"

func BuiltInSchemaExtensions() []*Extension {
	coding := codingTools(nil, 0, vault.Snapshot{})
	return []*Extension{
		toolSearchExtension(),
		coding,
		runnerCodingTools("bot", AcpTools{}, nil, coding),
		(&memoryRepo{}).Extension("bot", AcpTools{}, nil),
	}
}
