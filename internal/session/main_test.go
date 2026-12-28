package session

import "testing"

func TestUserReopensMainWithoutWriting(t *testing.T) {
	t.Parallel()
	r := startNative(t, "echo")
	ctx := t.Context()

	// Given two concurrent first visits to the same Bot.
	type result struct {
		session Session
		err     error
	}
	opened := make(chan result, 2)
	for range 2 {
		go func() {
			main, err := r.service.Main(ctx, "bot")
			opened <- result{main, err}
		}()
	}
	first, second := <-opened, <-opened
	if first.err != nil || second.err != nil || first.session.ID != second.session.ID {
		t.Fatalf("concurrent opens: %+v, %+v", first, second)
	}

	// When updates are unavailable, an existing Main still opens.
	if _, err := r.conn.ExecContext(ctx, "CREATE TRIGGER reject_update BEFORE UPDATE ON sessions BEGIN SELECT RAISE(ABORT, 'unexpected session write'); END"); err != nil {
		t.Fatal(err)
	}
	main, err := r.service.Main(ctx, "bot")
	if err != nil || main.ID != first.session.ID {
		t.Fatalf("reopen Main: id=%d err=%v", main.ID, err)
	}
}
