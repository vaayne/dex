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
