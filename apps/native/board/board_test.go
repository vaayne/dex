package board

import (
	"testing"

	"github.com/vaayne/dex/internal/apitypes"
)

func TestGroupTasks(t *testing.T) {
	t.Parallel()
	reason := "needs_approval"
	tasks := []apitypes.TaskSummary{
		{Key: "T-1", Title: "Review patch", Status: apitypes.TaskStatusInReview, AssigneeBotId: "coder"},
		{Key: "T-2", Title: "Blocked deploy", Status: apitypes.TaskStatusInProgress, Blocked: true, AssigneeBotId: "default"},
		{Key: "T-3", Title: "Waiting input", Status: apitypes.TaskStatusInProgress, AttentionReason: &reason, AssigneeBotId: "coder"},
		{Key: "T-4", Title: "Running task", Status: apitypes.TaskStatusInProgress, AssigneeBotId: "default"},
		{Key: "T-5", Title: "Finished", Status: apitypes.TaskStatusDone, AssigneeBotId: "coder"},
		{Key: "T-6", Title: "Cancelled", Status: apitypes.TaskStatusCancelled, AssigneeBotId: "default"},
	}

	all := GroupTasks(tasks, "")
	if len(all.NeedsYou) != 3 || len(all.Active) != 1 || len(all.Done) != 2 {
		t.Fatalf("all groups = (%d, %d, %d), want (3, 1, 2)", len(all.NeedsYou), len(all.Active), len(all.Done))
	}

	coder := GroupTasks(tasks, "coder")
	if len(coder.NeedsYou) != 2 || len(coder.Active) != 0 || len(coder.Done) != 1 {
		t.Fatalf("coder groups = (%d, %d, %d), want (2, 0, 1)", len(coder.NeedsYou), len(coder.Active), len(coder.Done))
	}
}
