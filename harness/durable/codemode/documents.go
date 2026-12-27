package codemode

import (
	"encoding/json"

	cm "github.com/vaayne/dex/harness/codemode"
	"github.com/vaayne/dex/harness/durable"
)

const ModuleVersion = 3

type startState struct {
	Version         int                        `json:"version"`
	StartedAt       float64                    `json:"startedAt"`
	Seed            uint32                     `json:"seed"`
	Fingerprint     string                     `json:"fingerprint,omitempty"`
	Deadline        *float64                   `json:"deadline,omitempty"`
	Tools           []cm.Declaration           `json:"tools"`
	Globals         []cm.Global                `json:"globals"`
	MaxOutputTokens int64                      `json:"maxOutputTokens"`
	Store           map[string]json.RawMessage `json:"store"`
	Catalog         catalog                    `json:"catalog"`
}

type runState struct {
	Start  *startState   `json:"start,omitempty"`
	Result *storedResult `json:"result,omitempty"`
}

var RunDoc = durable.DefineDoc(durable.DocDefinition[runState]{
	Kind: "pi.codemode.run", Version: 1, Scope: durable.ScopeTask,
	Initial:        func() runState { return runState{} },
	CheckpointWhen: func(durable.JSONObject, []durable.Op, durable.CheckpointInfo) bool { return false },
})

type issuedCall struct {
	Name   string          `json:"name"`
	Args   json.RawMessage `json:"args,omitempty"`
	Global bool            `json:"global,omitempty"`
}

type storedResult struct {
	Result cm.Result    `json:"result"`
	Calls  []callDetail `json:"calls,omitempty"`
}

type journalEntry struct {
	ID          int         `json:"id"`
	At          float64     `json:"at"`
	IssuedAfter *int        `json:"issuedAfter,omitempty"`
	Outcome     *cm.Outcome `json:"outcome,omitempty"`
	Detail      *callDetail `json:"detail,omitempty"`
}

type journalState struct {
	Issued      []issuedCall   `json:"issued,omitempty"`
	Entries     []journalEntry `json:"entries"`
	FirstIssued *int           `json:"firstIssued,omitempty"`
}

var JournalDoc = durable.DefineDoc(durable.DocDefinition[journalState]{
	Kind: "pi.codemode.journal", Version: 1, Scope: durable.ScopeTask,
	Initial:        func() journalState { return journalState{Entries: []journalEntry{}} },
	CheckpointWhen: func(durable.JSONObject, []durable.Op, durable.CheckpointInfo) bool { return false },
})

type StoreState struct {
	Values map[string]json.RawMessage `json:"values"`
}

var StoreDoc = durable.DefineDoc(durable.DocDefinition[StoreState]{
	Kind: "pi.codemode.store", Version: 1, Scope: durable.ScopeConversation,
	Initial: func() StoreState { return StoreState{Values: map[string]json.RawMessage{}} },
	History: durable.HistoryRewindable, Fork: durable.ForkAsOf,
})
