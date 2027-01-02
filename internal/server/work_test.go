package server

import (
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func makeTestWorkItem(key, botID string, session *api.Session, task *api.WorkTask) workItem {
	var item workItem
	item.Key = key
	item.BotId = botID
	item.Session = session
	item.Task = task
	return item
}

func TestBoardRanksBranchesByStableBusinessTimes(t *testing.T) {
	t.Parallel()
	item := func(key string, id int64, attentionAt, activeAt, endedAt int64) workItem {
		w := makeTestWorkItem(key, "dex", &api.Session{Id: id}, nil)
		w.attentionAt, w.activeAt, w.endedAt = attentionAt, activeAt, endedAt
		return w
	}
	parent := item("parent", 1, 0, 0, 99)
	activeChild := item("child", 2, 0, 40, 4)
	activeChild.Session.ParentId = new(int64(1))
	items := []workItem{
		parent, activeChild,
		item("active", 3, 0, 30, 120),
		item("later", 4, 20, 0, 200),
		item("second", 5, 10, 0, 50),
		item("first", 6, 10, 0, 70),
		item("old", 7, 0, 0, 10),
		item("new", 8, 0, 0, 20),
	}
	var page api.WorkPage
	groupWork(&page, items, workOptions{pins: map[string]bool{"first": true}, limit: 5})
	getKeys := func(rows []api.WorkBranch) []string {
		keys := make([]string, 0, len(rows))
		for _, row := range rows {
			keys = append(keys, row.Root.Key)
		}
		return keys
	}
	for name, group := range map[string]struct {
		got  []api.WorkBranch
		want []string
	}{
		"needs":  {page.Needs, []string{"first", "second", "later"}},
		"active": {page.Active, []string{"parent", "active"}},
		"recent": {page.Recent, []string{"new", "old"}},
		"pinned": {page.Pinned, nil},
	} {
		if got := getKeys(group.got); !slices.Equal(got, group.want) {
			t.Errorf("%s = %v, want %v", name, got, group.want)
		}
	}
}

func TestBoardGroupsTaskSessionsUnderTaskRoot(t *testing.T) {
	t.Parallel()
	taskRoot := makeTestWorkItem("T-20", "dex", nil, &api.WorkTask{Key: "T-20", Title: "Optimize FTS5", Status: api.TaskStatusInProgress})
	taskRoot.activeAt, taskRoot.endedAt = 100, 100

	delivery := makeTestWorkItem("dex:10", "dex", &api.Session{Id: 10, Title: "Delivery"}, nil)
	delivery.UpdatedAt, delivery.parentTaskKey, delivery.isDelivery, delivery.endedAt, delivery.unreadAt = 80, "T-20", true, 80, 80

	worker := makeTestWorkItem("atlas:11", "atlas", &api.Session{Id: 11, ParentId: new(int64(10)), Title: "Benchmark"}, nil)
	worker.UpdatedAt, worker.parentTaskKey, worker.endedAt, worker.unreadAt = 95, "T-20", 95, 95

	standalone := makeTestWorkItem("dex:20", "dex", &api.Session{Id: 20, Title: "Chat"}, nil)
	standalone.endedAt = 50

	standaloneChild := makeTestWorkItem("atlas:21", "atlas", &api.Session{Id: 21, ParentId: new(int64(20)), Title: "Helper"}, nil)
	standaloneChild.endedAt = 60

	var page api.WorkPage
	groupWork(&page, []workItem{taskRoot, delivery, worker, standalone, standaloneChild}, workOptions{
		pins: map[string]bool{}, limit: 5,
	})
	if len(page.Active) != 1 || page.Active[0].Root.Key != "T-20" {
		t.Fatalf("active = %+v, want [T-20]", page.Active)
	}
	if len(page.Active[0].Children) != 2 || page.Active[0].Children[0].Key != "dex:10" || page.Active[0].Children[1].Key != "atlas:11" {
		t.Fatalf("task children = %+v, want delivery dex:10 then worker atlas:11", page.Active[0].Children)
	}
	if len(page.Unread) != 2 {
		t.Fatalf("unread = %+v, want 2 child sessions", page.Unread)
	}
	if len(page.Recent) != 1 || page.Recent[0].Root.Key != "dex:20" || len(page.Recent[0].Children) != 1 || page.Recent[0].Children[0].Key != "atlas:21" {
		t.Fatalf("recent = %+v, want standalone dex:20 with child atlas:21", page.Recent)
	}
}

func TestBoardFiltersRecentAndUnreadByBranch(t *testing.T) {
	t.Parallel()
	readNew := makeTestWorkItem("dex:1", "dex", &api.Session{Id: 1, Title: "Read newer"}, nil)
	readNew.endedAt = 200

	unreadOld := makeTestWorkItem("T-2", "dex", nil, &api.WorkTask{Key: "T-2", Title: "Done task", Status: api.TaskStatusDone})
	unreadOld.endedAt = 50

	unreadChild := makeTestWorkItem("dex:2", "dex", &api.Session{Id: 2, Title: "Child done"}, nil)
	unreadChild.parentTaskKey, unreadChild.endedAt, unreadChild.unreadAt = "T-2", 60, 60

	var recentPage api.WorkPage
	groupWork(&recentPage, []workItem{readNew, unreadOld, unreadChild}, workOptions{limit: 1})
	if len(recentPage.Recent) != 1 || recentPage.Recent[0].Root.Key != "dex:1" || recentPage.Remaining != 1 {
		t.Fatalf("recent = %+v remaining=%d, want newest dex:1 first with remaining=1", recentPage.Recent, recentPage.Remaining)
	}

	var unreadPage api.WorkPage
	groupWork(&unreadPage, []workItem{readNew, unreadOld, unreadChild}, workOptions{unreadOnly: true, limit: 5})
	if len(unreadPage.Recent) != 1 || unreadPage.Recent[0].Root.Key != "T-2" || len(unreadPage.Recent[0].Children) != 1 {
		t.Fatalf("unreadOnly = %+v, want T-2 with its unread child", unreadPage.Recent)
	}
}

func TestBoardMultiLevelCrossBotTreeOwnerFilterSearchAndCycles(t *testing.T) {
	t.Parallel()
	ownerA := "owner-a"
	assigneeB := "coder"
	projectID := "proj-1"

	// Task owned by owner-a (or project-1/coordinator), executed by coder, with multi-hop cross-Bot children.
	taskItem := makeTestWorkItem("T-30", assigneeB, nil, &api.WorkTask{
		Key: "T-30", Title: "Ship unified board", Status: api.TaskStatusInProgress,
		OwnerBotId: &ownerA, AssigneeBotId: &assigneeB,
	})
	taskItem.endedAt = 100
	delivery := makeTestWorkItem("coder:10", assigneeB, &api.Session{Id: 10, Title: "Delivery"}, nil)
	delivery.parentTaskKey, delivery.isDelivery, delivery.endedAt, delivery.UpdatedAt = "T-30", true, 100, 100
	workerB := makeTestWorkItem("advisor:11", "advisor", &api.Session{Id: 11, ParentId: new(int64(10)), Title: "Advisor review"}, nil)
	workerB.parentTaskKey, workerB.endedAt, workerB.UpdatedAt, workerB.unreadAt = "T-30", 110, 110, 110
	workerC := makeTestWorkItem("reviewer:12", "reviewer", &api.Session{Id: 12, ParentId: new(int64(11)), Title: "Deep match needle"}, nil)
	workerC.parentTaskKey, workerC.activeAt, workerC.endedAt, workerC.UpdatedAt = "T-30", 120, 120, 120
	sibling := makeTestWorkItem("helper:13", "helper", &api.Session{Id: 13, ParentId: new(int64(10)), Title: "Unrelated sibling"}, nil)
	sibling.parentTaskKey, sibling.endedAt, sibling.UpdatedAt, sibling.unreadAt = "T-30", 130, 130, 130

	projTask := makeTestWorkItem("T-31", assigneeB, nil, &api.WorkTask{
		Key: "T-31", Title: "Project task", Status: api.TaskStatusReady,
		ProjectId: &projectID, OwnerBotId: new("coordinator"), AssigneeBotId: &assigneeB,
	})
	projTask.endedAt = 50
	projChild := makeTestWorkItem("coder:20", assigneeB, &api.Session{Id: 20, Title: "Proj child"}, nil)
	projChild.parentTaskKey, projChild.endedAt, projChild.UpdatedAt = "T-31", 55, 55

	// Pure 2-node cycle with no external root.
	cycA := makeTestWorkItem("bot:91", "bot", &api.Session{Id: 91, ParentId: new(int64(92)), Title: "Cycle A"}, nil)
	cycA.endedAt = 20
	cycB := makeTestWorkItem("bot:92", "bot", &api.Session{Id: 92, ParentId: new(int64(91)), Title: "Cycle B"}, nil)
	cycB.endedAt = 21

	all := []workItem{taskItem, delivery, workerB, workerC, sibling, projTask, projChild, cycA, cycB}

	// Owner filter matches T-30 and keeps entire 3-level cross-Bot subtree without severing.
	var byOwner api.WorkPage
	groupWork(&byOwner, all, workOptions{ownerBotID: ownerA, limit: 5})
	if len(byOwner.Active) != 1 || byOwner.Active[0].Root.Key != "T-30" {
		t.Fatalf("owner filter active = %+v, want [T-30]", byOwner.Active)
	}
	// Pre-order follows sibling UpdatedAt descending: helper:13 (130) precedes advisor:11 (110).
	wantOrder := []string{"coder:10", "helper:13", "advisor:11", "reviewer:12"}
	gotOrder := make([]string, 0, len(byOwner.Active[0].Children))
	for _, c := range byOwner.Active[0].Children {
		gotOrder = append(gotOrder, c.Key)
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("owner filter children = %v, want pre-order %v", gotOrder, wantOrder)
	}

	// Search matching deep node C keeps ancestors (T-30 -> coder:10 -> advisor:11 -> reviewer:12),
	// prunes unrelated sibling helper:13, and excludes helper:13 from Unread.
	var searched api.WorkPage
	groupWork(&searched, all, workOptions{term: "needle", limit: 5})
	if len(searched.Active) != 1 || searched.Active[0].Root.Key != "T-30" {
		t.Fatalf("search active = %+v, want [T-30]", searched.Active)
	}
	gotSearch := make([]string, 0, len(searched.Active[0].Children))
	for _, c := range searched.Active[0].Children {
		gotSearch = append(gotSearch, c.Key)
	}
	if !slices.Equal(gotSearch, []string{"coder:10", "advisor:11", "reviewer:12"}) {
		t.Fatalf("search children = %v, want ancestors + deep match only", gotSearch)
	}
	if len(searched.Unread) != 1 || searched.Unread[0].Id != 11 {
		t.Fatalf("search unread = %+v, want only kept advisor:11 (not pruned sibling 13)", searched.Unread)
	}

	// Project filter keeps only T-31 and its subtree; coordinator owner also matches T-31.
	var byProject api.WorkPage
	groupWork(&byProject, all, workOptions{projectID: projectID, limit: 5})
	if len(byProject.Recent) != 1 || byProject.Recent[0].Root.Key != "T-31" || len(byProject.Recent[0].Children) != 1 {
		t.Fatalf("project filter = %+v, want T-31 with child", byProject.Recent)
	}
	var byCoord api.WorkPage
	groupWork(&byCoord, all, workOptions{ownerBotID: "coordinator", limit: 5})
	if len(byCoord.Recent) != 1 || byCoord.Recent[0].Root.Key != "T-31" {
		t.Fatalf("coordinator owner filter = %+v, want T-31", byCoord.Recent)
	}

	// Unfiltered call recovers pure cycle nodes without looping or dropping them.
	var unfiltered api.WorkPage
	groupWork(&unfiltered, all, workOptions{limit: 10})
	foundCycle := false
	for _, br := range unfiltered.Recent {
		if br.Root.Key == "bot:91" || br.Root.Key == "bot:92" {
			foundCycle = true
			if len(br.Children) != 1 {
				t.Fatalf("cycle branch = %+v, want 1 child", br)
			}
		}
	}
	if !foundCycle {
		t.Fatalf("pure cycle nodes were dropped: %+v", unfiltered.Recent)
	}
}
