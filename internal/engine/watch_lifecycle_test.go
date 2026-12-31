package engine

import (
	"errors"
	"testing"
	"time"
)

func waitWatchClosed(t *testing.T, w *Watch) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case _, ok := <-w.Events:
			if !ok {
				return
			}
		case <-timer.C:
			t.Fatal("watch stream did not close")
		}
	}
}

func assertWatchOpen(t *testing.T, w *Watch) {
	t.Helper()
	select {
	case _, ok := <-w.Events:
		if !ok {
			t.Fatal("watch stream closed unexpectedly")
		}
		t.Fatal("unexpected watch event")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestUserBotReleaseClosesItsWatchGeneration(t *testing.T) {
	for _, mode := range []string{"reload", "close", "delete", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			a := coreEngine(t, Config{})
			alpha := coreCreate(t, a, "alpha", coreOptions("echo"))
			beta := coreCreate(t, a, "beta", coreOptions("echo"))
			alphaWatch, err := a.Watch(ctx, alpha)
			if err != nil {
				t.Fatal(err)
			}
			betaWatch, err := a.Watch(ctx, beta)
			if err != nil {
				t.Fatal(err)
			}
			switch mode {
			case "reload":
				if err := a.Reload(ctx, "alpha"); err != nil {
					t.Fatal(err)
				}
			case "close":
				if err := a.CloseBot(ctx, "alpha"); err != nil {
					t.Fatal(err)
				}
			case "delete":
				lease, err := a.ReserveDelete(ctx, "alpha")
				if err != nil {
					t.Fatal(err)
				}
				if err := lease.CommitClose(ctx); err != nil {
					t.Fatal(err)
				}
			case "shutdown":
				if err := a.Close(ctx); err != nil {
					t.Fatal(err)
				}
			}
			waitWatchClosed(t, alphaWatch)
			if mode != "shutdown" {
				assertWatchOpen(t, betaWatch)
			}
			betaWatch.Close()

			if mode == "delete" {
				if _, err := a.Watch(ctx, alpha); !errors.Is(err, ErrItemNotFound) && !errors.Is(err, ErrNotFound) {
					t.Fatalf("deleted bot watch error = %v", err)
				}
				return
			}
			if mode == "shutdown" {
				if _, err := a.Watch(ctx, alpha); !errors.Is(err, ErrClosed) {
					t.Fatalf("closed engine watch error = %v", err)
				}
				return
			}
			fresh, err := a.Watch(ctx, alpha)
			if err != nil {
				t.Fatal(err)
			}
			defer fresh.Close()
			assertWatchOpen(t, fresh)
			if mode == "reload" {
				if err := a.Reload(ctx, "alpha"); err != nil {
					t.Fatal(err)
				}
				waitWatchClosed(t, fresh)
			}
		})
	}
}
