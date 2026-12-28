package server

import (
	"slices"
	"testing"

	"github.com/vaayne/dex/internal/api"
)

func TestBoardRanksBranchesByStableBusinessTimes(t *testing.T) {
	t.Parallel()
	item := func(key string, id int64, attentionAt, activeAt, endedAt int64) workItem {
		return workItem{
			Key: key, BotId: "dex", Session: &api.Session{Id: id},
			attentionAt: attentionAt, activeAt: activeAt, endedAt: endedAt,
		}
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
	groupWork(&page, items, map[string]bool{"first": true}, false, 5)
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
