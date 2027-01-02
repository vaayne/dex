package server

import (
	"database/sql"
	"testing"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/session"
)

func TestBoardOpenQuestionNeedDeduplicatesByTaskKey(t *testing.T) {
	t.Parallel()
	sessions := []session.Session{
		{ID: 10, BotID: "coder", TaskKey: "T-1"},
		{ID: 11, BotID: "helper", TaskKey: "T-1"},
		{ID: 12, BotID: "reviewer", TaskKey: "T-1"},
		{ID: 13, BotID: "coder"},
	}
	needs := make(map[string]bool)
	for _, c := range sessions {
		needs[openQuestionNeedKey(c)] = true
	}
	if len(needs) != 2 || !needs["T-1"] || !needs["session:13"] {
		t.Fatalf("question needs = %+v, want one Task key plus the unresolved Session", needs)
	}
	if needs["session:10"] || needs["session:11"] || needs["session:12"] {
		t.Fatalf("child or fork question counted separately from its Task: %+v", needs)
	}
}

func TestProjectMainOpenQuestionCarriesProjectID(t *testing.T) {
	t.Parallel()
	sessions := []session.Session{
		{
			ID: 20, BotID: "coordinator", ProjectID: "project-a", ChannelKey: "project:project-a", Title: "Alpha", UpdatedAt: 200,
			Question:    &session.Question{ID: "q-main", Text: "Which account?", Options: []string{"A", "B"}, Status: "open", CreatedAt: 120},
			Attribution: session.Attribution{SessionID: 20, RootKind: session.RootProject, ProjectID: "project-a", IsProjectMain: true},
		},
		{
			ID: 21, BotID: "coordinator", ProjectID: "project-a", ChannelKey: "chat:project-child", Title: "Child", UpdatedAt: 210,
			Question:    &session.Question{ID: "q-child", Status: "open", CreatedAt: 130},
			Attribution: session.Attribution{SessionID: 21, RootKind: session.RootProject, ProjectID: "project-a"},
		},
		{
			ID: 22, BotID: "default", ChannelKey: session.MainKey, Title: "Main", UpdatedAt: 220,
			Question:    &session.Question{ID: "q-bot", Status: "open", CreatedAt: 140},
			Attribution: session.Attribution{SessionID: 22, RootKind: session.RootBot},
		},
		{
			ID: 23, BotID: "coordinator", ProjectID: "project-a", ChannelKey: "project:project-a", Title: "Alpha", UpdatedAt: 230,
			Question:    &session.Question{ID: "q-closed", Status: "answered", CreatedAt: 150},
			Attribution: session.Attribution{SessionID: 23, RootKind: session.RootProject, ProjectID: "project-a", IsProjectMain: true},
		},
	}
	items := projectMainQuestions(sessions)
	if len(items) != 1 {
		t.Fatalf("project main question items = %+v, want 1", items)
	}
	item := items[0]
	if item.Key != "coordinator:20" || item.BotId != "coordinator" || item.Session == nil {
		t.Fatalf("project main item = %+v", item)
	}
	if item.Session.ProjectId == nil || *item.Session.ProjectId != "project-a" {
		t.Fatalf("project main item ProjectId = %v, want project-a", item.Session.ProjectId)
	}
	if item.Session.Main {
		t.Fatal("Project Main must not set the Bot Main flag")
	}
	if item.Session.Question == nil || item.Session.Question.Id != "q-main" {
		t.Fatalf("project main question = %+v", item.Session.Question)
	}
	if item.Session.Activity == nil || item.Session.Activity.State != api.SessionActivityStateAttention {
		t.Fatalf("project main activity = %+v", item.Session.Activity)
	}
	if item.attentionAt != 120 || item.UpdatedAt != 120 {
		t.Fatalf("project main attention time = %d/%d, want 120", item.attentionAt, item.UpdatedAt)
	}
}

func TestWorkSessionTaskLinkFailsClosedOnConflict(t *testing.T) {
	t.Parallel()
	tasks := []sqlc.ListWorkTasksRow{
		{ProjectID: sql.NullString{String: "project-a", Valid: true}, Number: 1, Title: "First", AssigneeBotID: "coder", DeliveryID: 10, ResponsibleSessionID: sql.NullInt64{Int64: 10, Valid: true}},
		{ProjectID: sql.NullString{String: "project-b", Valid: true}, Number: 2, Title: "Second", AssigneeBotID: "coder", DeliveryID: 99},
	}
	byKey := map[string]int{"T-1": 0, "T-2": 1}
	delivery := map[int64]int{10: 0}

	// A conflicting attribution must ignore raw parent, raw TaskKey, and delivery history.
	conflictSource := session.Session{
		ID: 10, BotID: "coder", ParentID: 5, TaskKey: "T-1", TaskTitle: "Raw title",
		Attribution: session.Attribution{SessionID: 10, RootKind: session.RootConflict, Conflict: true, ConflictReason: "cross_project_parent", TaskKey: "T-1"},
	}
	conflictItem := api.Session{Id: 10, ParentId: new(int64(5)), ParentBotId: new("other"), ParentBotName: new("Other"), TaskKey: new("T-1"), TaskTitle: new("Raw title")}
	if key, isDelivery := workSessionTaskLink(conflictSource, &conflictItem, delivery, tasks, byKey); key != "" || isDelivery {
		t.Fatalf("conflict linked to task: key=%q delivery=%v", key, isDelivery)
	}
	if conflictItem.ParentId != nil || conflictItem.ParentBotId != nil || conflictItem.ParentBotName != nil || conflictItem.TaskKey != nil || conflictItem.TaskTitle != nil {
		t.Fatalf("conflict item kept raw links: %+v", conflictItem)
	}

	// Non-conflicting attribution wins over the historical delivery map.
	attributed := session.Session{
		ID: 10, BotID: "coder",
		Attribution: session.Attribution{SessionID: 10, RootKind: session.RootTask, TaskID: "task-2", TaskKey: "T-2", ActiveDelivery: true},
	}
	attributedItem := api.Session{Id: 10}
	if key, isDelivery := workSessionTaskLink(attributed, &attributedItem, delivery, tasks, byKey); key != "T-2" || isDelivery {
		t.Fatalf("attributed task link = %q delivery=%v, want T-2 false", key, isDelivery)
	}
}

func TestDeliveryTasksKeepsFirstRecordedTask(t *testing.T) {
	t.Parallel()
	tasks := []sqlc.ListWorkTasksRow{
		{Number: 1, DeliveryID: 0, ResponsibleSessionID: sql.NullInt64{Int64: 1, Valid: true}},
		{Number: 2, DeliveryID: 10, ResponsibleSessionID: sql.NullInt64{Int64: 10, Valid: true}},
		{Number: 3, DeliveryID: 10, ResponsibleSessionID: sql.NullInt64{Int64: 10, Valid: true}},
		{Number: 4, DeliveryID: 11},
	}
	got := deliveryTasks(tasks)
	if len(got) != 2 {
		t.Fatalf("delivery map = %+v, want only nonzero delivery IDs", got)
	}
	if got[10] != 1 {
		t.Fatalf("delivery 10 = %d, want first recorded task index 1", got[10])
	}
	if got[11] != 3 {
		t.Fatalf("delivery 11 = %d, want 3", got[11])
	}
}

func TestWorkOwnerBotIDFilterUsesResolvedRootOwnerWithoutVisibleMain(t *testing.T) {
	t.Parallel()
	// Alpha Main (101) has no open question, so it is absent from items.
	// It delegated to Beta child (102), which delegated to Gamma grandchild (103).
	// Resolved Attribution carries OwnerBotID="alpha" while BotId keeps each actual executor.
	child := workItem{
		Key:        "beta:102",
		BotId:      "beta",
		UpdatedAt:  200,
		ownerBotID: "alpha",
		endedAt:    200,
		Session: &api.Session{
			Id: 102, BotId: new("beta"), ParentId: new(int64(101)), ParentBotId: new("alpha"), Title: "Delegated child",
		},
	}
	grandchild := workItem{
		Key:        "gamma:103",
		BotId:      "gamma",
		UpdatedAt:  210,
		ownerBotID: "alpha",
		endedAt:    210,
		Session: &api.Session{
			Id: 103, BotId: new("gamma"), ParentId: new(int64(102)), ParentBotId: new("beta"), Title: "Delegated grandchild",
		},
	}
	items := []workItem{child, grandchild}

	var forAlpha api.WorkPage
	groupWork(&forAlpha, items, workOptions{ownerBotID: "alpha", limit: 10})
	if len(forAlpha.Recent) != 1 {
		t.Fatalf("ownerBotId=alpha branches = %+v, want 1", forAlpha.Recent)
	}
	branch := forAlpha.Recent[0]
	if branch.Root.Key != "beta:102" || branch.Root.BotId != "beta" {
		t.Fatalf("ownerBotId=alpha root = %+v, want executor beta:102", branch.Root)
	}
	if len(branch.Children) != 1 || branch.Children[0].Key != "gamma:103" || branch.Children[0].BotId != "gamma" {
		t.Fatalf("ownerBotId=alpha children = %+v, want executor gamma:103", branch.Children)
	}

	for _, nonOwner := range []string{"beta", "gamma"} {
		var page api.WorkPage
		groupWork(&page, items, workOptions{ownerBotID: nonOwner, limit: 10})
		if len(page.Needs)+len(page.Pinned)+len(page.Active)+len(page.Recent) != 0 {
			t.Fatalf("ownerBotId=%s unexpectedly included alpha-owned delegation: %+v", nonOwner, page)
		}
	}
}
