//go:build !js

package api

import (
	"encoding/json/v2"
	"reflect"
	"testing"

	"github.com/vaayne/dex/internal/apitypes"
	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	"github.com/vaayne/dex/internal/session"
)

func TestAPITypesWireParity(t *testing.T) {
	t.Parallel()

	t.Run("Bot", func(t *testing.T) {
		t.Parallel()
		src := Bot{
			ID:               "default",
			Name:             "Dex",
			Provider:         "anthropic",
			ModelID:          "claude-sonnet-4-5",
			ThinkingLevel:    "medium",
			FallbackProvider: "openai",
			FallbackModelID:  "gpt-5",
			Instructions:     "Be concise.",
			Avatar:           "bloub:plush:nexo",
			MainInstructions: "Watch the board.",
			WorkInstructions: "Focus on one task.",
			Workdir:          bot.Workdir{RunnerID: "local", Path: "/workspace"},
			ContextWindow:    new(128000),
			Activity: &bot.Activity{
				AutomationFailed:   true,
				ActiveSessions:     2,
				RunningChannels:    1,
				EnabledAutomations: 3,
			},
		}
		assertWireParity[Bot, apitypes.Bot](t, src)
	})

	t.Run("Session", func(t *testing.T) {
		t.Parallel()
		src := Session{
			Id:             42,
			Title:          "Migration plan",
			Channel:        SessionChannelWeb,
			Main:           true,
			Busy:           true,
			Cwd:            "/workspace",
			RunnerEditable: false,
			RunnerId:       new("local"),
			CreatedAt:      1700000000000,
			UpdatedAt:      1700000005000,
			TaskKey:        new("T-7"),
			TaskTitle:      new("Split API types"),
			Activity: &SessionActivity{
				State: SessionActivityStateRunning,
				Since: new(int64(1700000001000)),
			},
			CliUsage: &engine.CLIUsage{
				Used: 4096,
				Size: 200000,
			},
			Settings: session.Settings{
				Provider:      "anthropic",
				ModelID:       "claude-sonnet-4-5",
				ThinkingLevel: "high",
			},
		}
		assertWireParity[Session, apitypes.Session](t, src)
	})

	t.Run("BoardAttention", func(t *testing.T) {
		t.Parallel()
		src := BoardAttention{
			Automations: []BoardAttentionAutomation{{
				Id:              "auto-1",
				BotId:           "default",
				Name:            "Nightly digest",
				Setup:           false,
				TargetSessionId: new(int64(9)),
			}},
			Recent: []BoardRecentSession{{
				BotId:     "default",
				Id:        42,
				Title:     "Migration plan",
				UpdatedAt: 1700000005000,
			}},
			Results: []AutomationResultSummary{},
			Sessions: []BoardAttentionSession{{
				Id:             42,
				BotId:          "default",
				Title:          "Migration plan",
				Main:           true,
				Busy:           false,
				State:          BoardAttentionSessionStateAttention,
				Since:          new(int64(1700000002000)),
				ActiveMonitors: new(1),
				Question: &BoardAttentionQuestion{
					Id:      "q-1",
					Text:    "Ship Layer 1?",
					Options: []string{"Yes", "No"},
				},
			}},
			TaskAttention: &[]BoardAttentionTaskReview{{
				Key:           "T-7",
				Title:         "Split API types",
				AssigneeBotId: "default",
			}},
		}
		assertWireParity[BoardAttention, apitypes.BoardAttention](t, src)
	})

	t.Run("TaskSummary", func(t *testing.T) {
		t.Parallel()
		src := TaskSummary{
			Id:                   "task-uuid-1",
			Key:                  "T-7",
			Number:               7,
			Title:                "Split API types",
			Status:               TaskStatusInProgress,
			AssigneeBotId:        "default",
			Blocked:              true,
			BlockerCount:         1,
			Blockers:             &[]TaskBlocker{{Kind: Question, QuestionId: new("q-1"), Question: new("Ship Layer 1?"), SessionId: new(int64(42))}},
			Goal:                 new("Compile DTOs for js/wasm"),
			AcceptanceCriteria:   new("GOOS=js GOARCH=wasm go build ./internal/apitypes"),
			ResponsibleSessionId: new(int64(42)),
			Revision:             3,
			CreatedAt:            1700000000000,
			UpdatedAt:            1700000005000,
			WorkState:            new(TaskWorkStateWorking),
		}
		assertWireParity[TaskSummary, apitypes.TaskSummary](t, src)
	})

	t.Run("ProviderGroup", func(t *testing.T) {
		t.Parallel()
		src := db.ProviderGroup{
			Runtime:   "claude",
			Members:   []string{"claude-a", "claude-b"},
			Threshold: 85,
		}
		assertWireParity[ProviderGroup, apitypes.ProviderGroup](t, src)
	})

	t.Run("RunnerInfo", func(t *testing.T) {
		t.Parallel()
		src := BotRunners{
			Runners: []engine.RunnerInfo{{
				ID:          "local",
				Name:        "Local",
				Description: "Built-in runner",
				Kind:        "local",
				Default:     true,
				Status:      "available",
			}},
		}
		assertWireParity[BotRunners, apitypes.BotRunners](t, src)
	})
}

// assertWireParity verifies that src marshals to JSON, unmarshals strictly into Target
// without unknown fields, marshals back to the exact same JSON object, and round-trips
// cleanly back into Source.
func assertWireParity[Source, Target any](t *testing.T, src Source) {
	t.Helper()

	srcBytes, err := json.Marshal(src)
	if err != nil {
		t.Fatalf("marshal %T: %v", src, err)
	}

	var dst Target
	if err := json.Unmarshal(srcBytes, &dst, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("unmarshal %T -> %T: %v\njson: %s", src, dst, err, srcBytes)
	}

	dstBytes, err := json.Marshal(dst)
	if err != nil {
		t.Fatalf("marshal %T: %v", dst, err)
	}

	var wantObj, gotObj any
	if err := json.Unmarshal(srcBytes, &wantObj); err != nil {
		t.Fatalf("decode source json: %v", err)
	}
	if err := json.Unmarshal(dstBytes, &gotObj); err != nil {
		t.Fatalf("decode target json: %v", err)
	}
	if !reflect.DeepEqual(wantObj, gotObj) {
		t.Fatalf("wire JSON mismatch between %T and %T:\nwant: %s\ngot:  %s", src, dst, srcBytes, dstBytes)
	}

	var roundTripped Source
	if err := json.Unmarshal(dstBytes, &roundTripped, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("unmarshal %T -> %T: %v\njson: %s", dst, roundTripped, err, dstBytes)
	}
	if !reflect.DeepEqual(src, roundTripped) {
		t.Fatalf("round-trip %T mismatch:\nwant: %#v\ngot:  %#v", src, src, roundTripped)
	}
}
