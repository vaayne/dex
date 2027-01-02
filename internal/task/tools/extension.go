package tools

import (
	"context"
	"encoding/json/v2"
	"errors"

	"github.com/vaayne/dex/harness/ai"
	"github.com/vaayne/dex/harness/durable"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/engine"
	tasksvc "github.com/vaayne/dex/internal/task"
)

// TaskTools read and change Tasks and their delivery state.
type TaskTools struct {
	List   func(context.Context, engine.TaskContext, TaskListArgs) ([]TaskInfo, error)
	Read   func(context.Context, engine.TaskContext, TaskReadArgs) (TaskDetail, error)
	New    func(context.Context, engine.TaskContext, TaskNewArgs) (TaskInfo, error)
	Update func(context.Context, engine.TaskContext, TaskUpdateArgs) (TaskInfo, error)
	Post   func(context.Context, engine.TaskContext, TaskPostArgs) (TaskEntryInfo, error)
}

type TaskListArgs struct {
	AssigneeBotID string `json:"assigneeBotId,omitempty"`
	Status        string `json:"status,omitempty"`
}

type TaskAttachmentRequest struct {
	EntryID int64  `json:"entryId"`
	ID      string `json:"id"`
}

type TaskReadArgs struct {
	Attachment *TaskAttachmentRequest `json:"attachment,omitempty"`
	ID         string                 `json:"id"`
	AfterSeq   *int64                 `json:"afterSeq,omitzero"`
	Limit      int64                  `json:"limit,omitzero"`
	Kinds      []string               `json:"kinds,omitempty"`
}

type TaskNewArgs struct {
	Workdir            *tasksvc.Workdir `json:"workdir,omitempty"`
	Project            db.ProjectChoice `json:"projectId,omitzero"`
	AssigneeBotID      *string          `json:"assigneeBotId,omitzero"`
	AcceptanceCriteria string           `json:"acceptanceCriteria,omitempty"`
	Title              string           `json:"title"`
	Note               string           `json:"note,omitempty"`
	Status             string           `json:"status,omitempty"`
}

type TaskUpdateArgs struct {
	Workdir       *tasksvc.Workdir `json:"workdir,omitempty"`
	Review        *tasksvc.Review  `json:"review,omitempty"`
	AssigneeBotID *string          `json:"assigneeBotId,omitzero"`
	Result        string           `json:"result,omitempty"`
	ID            string           `json:"id"`
	Title         string           `json:"title,omitempty"`
	Status        string           `json:"status,omitempty"`
}

type TaskPostArgs struct {
	Review            *tasksvc.Review `json:"review,omitempty"`
	ID                string          `json:"id"`
	Kind              string          `json:"kind,omitempty"`
	Content           string          `json:"content"`
	AnswersQuestionID *string         `json:"answersQuestionId,omitempty"`
}

type TaskSession struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	BotID    string `json:"botId"`
	BotName  string `json:"botName"`
	LinkedAt int64  `json:"linkedAt"`
}

type TaskInfo struct {
	nativeCwd            *string
	Workdir              *tasksvc.Workdir `json:"workdir,omitempty"`
	ProjectID            string           `json:"projectId,omitempty"`
	Revision             int64            `json:"revision"`
	ResponsibleSessionID int64            `json:"responsibleSessionId,omitzero"`
	Goal                 string           `json:"goal,omitempty"`
	AcceptanceCriteria   string           `json:"acceptanceCriteria,omitempty"`
	AcceptanceResult     string           `json:"acceptanceResult,omitempty"`
	WorkState            string           `json:"workState,omitempty"`
	ID                   string           `json:"id"`
	Key                  string           `json:"key"`
	Title                string           `json:"title"`
	Status               string           `json:"status"`
	Blocked              bool             `json:"blocked"`
	OwnerBotID           string           `json:"ownerBotId"`
	AssigneeBotID        string           `json:"assigneeBotId"`
	UpdatedAt            int64            `json:"updatedAt"`
	Sessions             []TaskSession    `json:"sessions,omitzero"`
}

// TaskEntryInfo omits content for entries from Event Plugins.
type TaskEntryInfo struct {
	tasksvc.ReviewMeta
	tasksvc.EntryAttachments
	ID          int64   `json:"id,omitzero"`
	Seq         int64   `json:"seq"`
	Kind        string  `json:"kind"`
	Trust       string  `json:"trust"`
	CreatedAt   int64   `json:"createdAt"`
	Content     *string `json:"content,omitzero"`
	EventType   string  `json:"eventType,omitempty"`
	AuthorClass string  `json:"authorClass,omitempty"`
	SourceURL   string  `json:"sourceUrl,omitempty"`
}

type TaskQuestionInfo struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// TaskLinkInfo is an external object linked to a Task. The source that owns the namespace gives
// the meaning of type and key.
type TaskLinkInfo struct {
	Namespace string `json:"namespace"`
	Type      string `json:"type"`
	Key       string `json:"key"`
}

type TaskDetail struct {
	AttachmentPath string `json:"attachmentPath,omitempty"`
	TaskInfo
	Blockers   []tasksvc.Blocker  `json:"blockers"`
	Entries    []TaskEntryInfo    `json:"entries"`
	Questions  []TaskQuestionInfo `json:"openQuestions"`
	Links      []TaskLinkInfo     `json:"links"`
	NextCursor int64              `json:"nextCursor"`
	HasMore    bool               `json:"hasMore"`
}

func taskIDSchema() map[string]any {
	return map[string]any{"type": "string", "minLength": 1, "description": "A Task UUID or key such as T-42."}
}

func taskEnum(values ...string) map[string]any {
	return map[string]any{"type": "string", "enum": values}
}

func readTool(handlers TaskTools) engine.ContextJSONTool {
	return engine.NewContextJSONTool("task_read", "Read Task details and Timeline entries for any Bot. Omit afterSeq for a compact selection. Set afterSeq to 0 to start a full Timeline scan, then use nextCursor for each next page. External entries have no text. In the current Delivery Session, pass attachment with an Owner entry ID and upload ID to copy that file to your Runner and get attachmentPath.",
		engine.ObjectSchema([]string{"id"}, map[string]any{
			"attachment": engine.ObjectSchema([]string{"entryId", "id"}, map[string]any{
				"entryId": map[string]any{"type": "integer", "minimum": 1},
				"id":      map[string]any{"type": "string", "minLength": 1},
			}),
			"id": taskIDSchema(), "afterSeq": map[string]any{"type": "integer", "minimum": 0},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
			"kinds": map[string]any{"type": "array", "items": taskEnum("note", "brief", "decision", "handoff", "update", "artifact", "status", "assign", "execution", "external")},
		}), handlers.Read != nil, handlers.Read)
}

func TaskExtension(botID string, cli engine.CLITools, handlers TaskTools) *durable.Extension {
	str := map[string]any{"type": "string", "minLength": 1}
	id := taskIDSchema()
	enum := taskEnum
	item := engine.ObjectSchema([]string{"number", "change", "sample", "after"}, map[string]any{"number": map[string]any{"type": "integer", "minimum": 1}, "change": str, "sample": str, "before": str, "after": str, "beforeUrl": str, "afterUrl": str, "mobileBeforeUrl": str, "mobileAfterUrl": str})
	review := engine.ObjectSchema([]string{"type", "summary", "gap", "next", "items"}, map[string]any{"type": enum("plan", "delivery", "diagnostic"), "summary": str, "gap": str, "next": str, "details": str, "previousEntryId": map[string]any{"type": "integer"}, "planEntryId": map[string]any{"type": "integer"}, "items": map[string]any{"type": "array", "minItems": 1, "maxItems": 3, "items": item}})
	statuses := []string{"ready", "in_progress", "in_review", "done", "cancelled"}
	path := map[string]any{"type": "string"}
	workdir := engine.ObjectSchema([]string{"runnerId", "path"}, map[string]any{"runnerId": path, "path": path})
	tools := []*durable.ToolRegistration{
		readTool(handlers).CLINative(botID, cli, false),
		engine.NewContextJSONTool("task_post", "Post a note, decision, or artifact on any Task. Posts from the Task Owner Main on user, wake, or child input steer active delivery and return in_review to in_progress. On those inputs, use answersQuestionId from task_read to answer an ordinary question.",
			engine.ObjectSchema([]string{"id", "content"}, map[string]any{"id": id, "content": str, "review": review, "kind": enum("note", "decision", "artifact"), "answersQuestionId": str}), handlers.Post != nil, handlers.Post).CLINative(botID, cli, false),
	}
	tools = append(tools,
		engine.NewContextJSONTool("task_list", "List up to 50 Tasks across Bots, newest update first. The default status filter is open. Set assigneeBotId to filter by Bot.",
			engine.ObjectSchema(nil, map[string]any{"status": enum(append([]string{"open", "all"}, statuses...)...), "assigneeBotId": str}), handlers.List != nil, handlers.List).CLINative(botID, cli, true),
		engine.NewContextJSONTool("task_new", "Create a Task. Supply workdir to pin runnerId and path for delivery and its children. Omit projectId to inherit. A different Project is forbidden. Project Main or the initial Executor Main owns acceptance across reassignments. The assignee defaults to this Bot. Set assigneeBotId to assign it to another active Bot. Use status=\"in_progress\" to start delivery under the assignee. Use ready to leave delivery idle.",
			engine.ObjectSchema([]string{"title"}, map[string]any{"workdir": workdir, "projectId": str, "title": map[string]any{"type": "string", "minLength": 1, "maxLength": 160}, "note": str, "acceptanceCriteria": str, "status": enum(statuses[:2]...), "assigneeBotId": str}), handlers.New != nil, handlers.New).CLINative(botID, cli, false),
		taskUpdateTool(botID, cli,
			engine.ObjectSchema([]string{"id"}, map[string]any{
				"workdir": workdir, "id": id,
				"title":  map[string]any{"type": "string", "minLength": 1, "maxLength": 160},
				"status": enum(statuses...), "result": str, "review": review, "assigneeBotId": str,
			}), handlers.Update),
	)
	return &durable.Extension{Name: "tasks", Tools: tools}
}

func taskUpdateTool(botID string, cli engine.CLITools, parameters map[string]any, update func(context.Context, engine.TaskContext, TaskUpdateArgs) (TaskInfo, error)) *durable.ToolRegistration {
	const name = "task_update"
	const description = "Update any Task title, Executor (assigneeBotId), or status. Reassignment keeps the Task Owner. Only the Task Owner Main can set done. Set in_progress to start delivery, ready to leave it idle, or cancelled to cancel it. The responsible delivery Session submits in_review on an input bound to the current Task generation. Supply verified evidence in result after all blockers and other live work clear. Submit done and in_review separately from title or assignee changes. Set workdir (runnerId and path) separately to bind a worktree. Children inherit it. Stop delivery before changing Runner."
	cliTool := engine.NewContextJSONTool(name, description, parameters, update != nil, update).WithRunInputs()
	native := &durable.ToolRegistration{
		Name: name, Description: description, Parameters: parameters,

		Replay: durable.ReplaySafe,
		Execute: engine.BindTool(botID, func(ctx context.Context, raw any, invocation engine.ToolCall) (durable.ToolExecutionResult, error) {
			if update == nil {
				return durable.ToolExecutionResult{}, errors.New("task service is unavailable")
			}
			args, err := durable.FromJSONValue[TaskUpdateArgs](raw)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			source, err := invocation.Context(ctx)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			result, err := update(ctx, source, args)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			if result.nativeCwd != nil {
				if err := invocation.SetCwd(ctx, *result.nativeCwd); err != nil {
					return durable.ToolExecutionResult{}, err
				}
			}
			data, err := json.Marshal(result)
			if err != nil {
				return durable.ToolExecutionResult{}, err
			}
			return durable.ToolExecutionResult{Output: []ai.ToolResultMessageContent{ai.TextContent{Text: string(data)}}}, nil
		}),
	}
	return cli.Expose(native, cliTool, false)
}
