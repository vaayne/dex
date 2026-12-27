package ai

import "time"

type Transport string
type CacheRetention string

type ThinkingBudgets map[ThinkingLevel]int

type DeferredOption struct {
	Enabled bool
}

type DeferredCancelOptions struct {
	APIKey  string
	Headers ProviderHeaders
}

type DeferredFetchOptions struct {
	DeferredCancelOptions
	Wait time.Duration
}
