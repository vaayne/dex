package scheduler_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/recally-io/dex/internal/scheduler"
)

func TestUserDueWorkSurvivesSiblingFailureAndStopsAtCancellation(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	failed := errors.New("first target unavailable")
	var seen []int
	err := scheduler.DispatchDue(ctx, []int{1, 2, 3}, func(_ context.Context, id int) error {
		seen = append(seen, id)
		if id == 1 {
			return failed
		}
		cancel()
		return nil
	})
	if !errors.Is(err, failed) || !slices.Equal(seen, []int{1, 2}) {
		t.Fatalf("dispatch %v, error %v", seen, err)
	}
}
