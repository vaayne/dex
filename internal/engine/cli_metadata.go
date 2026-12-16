package engine

// CLIUsage is the last reported use and size of the CLI context window.
type CLIUsage struct {
	Used int64 `json:"used"`
	Size int64 `json:"size"`
}
