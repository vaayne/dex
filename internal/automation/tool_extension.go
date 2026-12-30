package automation

import (
	"context"
	"errors"

	"github.com/vaayne/dex/internal/engine"

	"github.com/vaayne/dex/harness/durable"
)

// ToolSchedule uses the same variants as the automation service.
type ToolSchedule struct {
	Kind    string `json:"kind"`
	Minutes int    `json:"minutes,omitzero"`
	Time    string `json:"time,omitempty"`
	Days    []int  `json:"days,omitempty"`
	At      int64  `json:"at,omitzero"`
}

// Notification selects no notification, the bot default, or an authorized target.
type Notification struct {
	Mode     string `json:"mode"`
	TargetID string `json:"targetId,omitempty"`
}

// ToolPatch preserves omitted fields, including enabled=false and cwd="".
// Durable calls and their saved results keep the tool JSON keys across HTTP API changes.
type ToolPatch struct {
	Notification    *Notification `json:"notification,omitempty"`
	ID              string        `json:"id,omitempty"`
	Name            *string       `json:"name,omitempty"`
	Prompt          *string       `json:"prompt,omitempty"`
	Schedule        *ToolSchedule `json:"schedule,omitempty"`
	TimeZone        *string       `json:"timeZone,omitempty"`
	Session         *string       `json:"session,omitempty"`
	TargetSessionID *int64        `json:"targetConversationId,omitempty"`
	Enabled         *bool         `json:"enabled,omitempty"`
	Cwd             *string       `json:"cwd,omitempty"`
	// An empty RunnerID selects Local. Only an omitted location can inherit Outbound.
	RunnerID *string `json:"runnerId,omitempty"`
}

type ToolRun struct {
	Outcome   string `json:"outcome"`
	Summary   string `json:"summary"`
	ChangeKey string `json:"changeKey,omitempty"`
	Duplicate bool   `json:"repeatedFinding"`
	ID        string `json:"id"`
	DueAt     int64  `json:"dueAt,omitzero"`
	CreatedAt int64  `json:"createdAt"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	SessionID int64  `json:"chatId,omitzero"`
}

type ToolInfo struct {
	ProjectID       string        `json:"projectId,omitempty"`
	Notification    *Notification `json:"notification,omitempty"`
	ID              string        `json:"id"`
	Name            string        `json:"name"`
	Prompt          string        `json:"prompt,omitempty"`
	Schedule        ToolSchedule  `json:"schedule"`
	TimeZone        string        `json:"timeZone"`
	Session         string        `json:"session"`
	TargetSessionID int64         `json:"targetConversationId,omitzero"`
	Enabled         bool          `json:"enabled"`
	Cwd             string        `json:"cwd"`
	RunnerID        string        `json:"runnerId"`
	NextRuns        []int64       `json:"nextRuns"`
	LastRun         *ToolRun      `json:"lastRun,omitempty"`
	CreatedAt       int64         `json:"createdAt"`
	UpdatedAt       int64         `json:"updatedAt"`
	Runs            []ToolRun     `json:"runs,omitempty"`
}

// ToolHandlers binds tool calls to business services without a transport.
type ToolHandlers struct {
	List   func(context.Context, engine.TaskContext) ([]ToolInfo, error)
	Get    func(context.Context, engine.TaskContext, string) (ToolInfo, error)
	Create func(context.Context, engine.TaskContext, ToolPatch) (ToolInfo, error)
	Update func(context.Context, engine.TaskContext, ToolPatch) (ToolInfo, error)
	Run    func(context.Context, engine.TaskContext, string) (ToolRun, error)
}

func ToolExtension(botID string, cli engine.CLITools, handlers ToolHandlers) *engine.Extension {
	str := func() map[string]any { return map[string]any{"type": "string"} }
	variant := func(kind string, props map[string]any, required ...string) map[string]any {
		props["kind"] = map[string]any{"type": "string", "enum": []string{kind}}
		return map[string]any{"type": "object", "properties": props, "required": append([]string{"kind"}, required...), "additionalProperties": false}
	}
	schedule := map[string]any{"oneOf": []any{
		variant("every", map[string]any{"minutes": map[string]any{"type": "integer", "minimum": 5, "maximum": 10080}}, "minutes"),
		variant("daily", map[string]any{"time": map[string]any{"type": "string", "pattern": "^([01][0-9]|2[0-3]):[0-5][0-9]$"}}, "time"),
		variant("weekly", map[string]any{"time": str(), "days": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "integer", "minimum": 1, "maximum": 7}}}, "time", "days"),
		variant("once", map[string]any{"at": map[string]any{"type": "integer", "minimum": 1, "description": "Unix milliseconds."}}, "at"),
	}}
	props := func() map[string]any {
		return map[string]any{"notification": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"mode"}, "properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"none", "default", "target"}}, "targetId": str()}}, "name": str(), "prompt": str(), "schedule": schedule, "timeZone": map[string]any{"type": "string", "description": "Explicit IANA time zone, for example Asia/Shanghai or UTC."}, "session": map[string]any{"type": "string", "enum": []string{"new", "reuse", "session"}}, "targetConversationId": map[string]any{"type": "integer", "minimum": 1, "description": "Required in session mode. An existing writable session of this bot."}, "enabled": map[string]any{"type": "boolean"}, "cwd": map[string]any{"type": "string", "description": "Absolute directory on the Runner. Empty uses its Bot workspace. A Runner change clears the directory unless you supply one. Bound schedules use the target Session."}, "runnerId": map[string]any{"type": "string", "description": "Use local, an SSH Machine ID or a unique SSH name from runner_list. Empty selects Local. On create, omit both runnerId and cwd to copy the calling Session location, including Outbound. On update, omitted fields keep their values. Bound schedules use the target Session. A missing Runner skips the run."}}
	}
	create := map[string]any{"type": "object", "properties": props(), "required": []string{"name", "prompt", "schedule", "timeZone"}, "additionalProperties": false}
	updateProps := props()
	updateProps["id"] = str()
	update := map[string]any{"type": "object", "properties": updateProps, "required": []string{"id"}, "additionalProperties": false}
	idSchema := map[string]any{"type": "object", "properties": map[string]any{"id": str()}, "required": []string{"id"}, "additionalProperties": false}
	var tools []*durable.ToolRegistration
	add := func(readOnly bool, name, desc string, schema map[string]any, invoke func(context.Context, engine.TaskContext, ToolPatch) (any, error)) {
		tools = append(tools, engine.NewContextJSONTool(name, desc, schema, true, invoke).CLINative(botID, cli, readOnly))
	}
	unavailable := errors.New("automation service is unavailable")
	add(true, "automation_list", "List this bot's automations and latest results. Resolve an existing automation before changing it.", map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false}, func(ctx context.Context, c engine.TaskContext, _ ToolPatch) (any, error) {
		if handlers.List == nil {
			return nil, unavailable
		}
		rows, err := handlers.List(ctx, c)
		return struct {
			Automations []ToolInfo `json:"automations"`
		}{rows}, err
	})
	add(true, "automation_get", "Read an existing automation, recent run results, and chatId transcript references.", idSchema, func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
		if handlers.Get == nil {
			return nil, unavailable
		}
		return handlers.Get(ctx, c, a.ID)
	})
	add(false, "automation_create", "Create an automation only when the user requests one. The default is an enabled schedule with a new Session. Omit both location fields to copy the calling Session location. Return the saved schedule and next execution times. Only on authorized user input in Main or a writable session.", create, func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
		if handlers.Create == nil {
			return nil, unavailable
		}
		return handlers.Create(ctx, c, a)
	})
	add(false, "automation_update", "Partially update an existing automation. Use enabled=false to pause, enabled=true to resume. Omitted fields stay unchanged. Resolve its ID with automation_list/automation_get; never recreate it. Only on authorized user input in Main or a writable session.", update, func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
		if handlers.Update == nil {
			return nil, unavailable
		}
		return handlers.Update(ctx, c, a)
	})
	add(false, "automation_run", "Run an existing automation now when the user requests it, including a paused automation. Does not change its schedule. Inspect returned status and reason. Only on authorized user input in Main or a writable session.", idSchema, func(ctx context.Context, c engine.TaskContext, a ToolPatch) (any, error) {
		if handlers.Run == nil {
			return nil, unavailable
		}
		return handlers.Run(ctx, c, a.ID)
	})
	return &engine.Extension{Name: "automations", Tools: tools}
}
