package app_test

import (
	"database/sql"
	"net/http"
	"testing"
)

type queuedReceipt struct {
	id, status, sourceKey string
	admitted              bool
}

func queuedReceipts(t *testing.T, conn *sql.DB, sessionID int64) []queuedReceipt {
	t.Helper()
	rows, err := conn.QueryContext(t.Context(), `SELECT id, status, coalesce(source_key, ''), admitted_at IS NOT NULL FROM submissions WHERE session_id = ? ORDER BY rowid`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []queuedReceipt
	for rows.Next() {
		var r queuedReceipt
		if err := rows.Scan(&r.id, &r.status, &r.sourceKey, &r.admitted); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUserMovesQueuedInputFromAnOfflineRunner covers a bot whose default Runner went offline while
// Main had a Web and a Telegram message waiting. Neither reached native execution. The owner moves
// the bot to another online Runner without a withdrawal.
func TestUserWaitsForAnExplicitMachineBeforeAnAPIChat(t *testing.T) {
	for _, action := range []string{"reconnect", "revoke"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			d := startDex(t, t.TempDir(), "")
			d.setModel(t, "echo")
			m := enrollMachine(t, d)
			m.connect(d)
			id := d.newSession(t).ID
			d.must(t, http.MethodPut, sessionPath(id, "runner"), map[string]string{"runnerId": m.envID}, nil)
			m.disconnect()
			m.waitOnline(d, false)
			request := d.send(t, id, "wait here")
			d.must(t, http.MethodPut, sessionPath(id, "runner"), map[string]string{"runnerId": "local"}, nil, http.StatusConflict)
			conn := sessionDB(t, d)
			if rows := queuedReceipts(t, conn, id); len(rows) != 1 || rows[0].admitted || rows[0].status != "pending" {
				t.Fatalf("offline receipts: %+v", rows)
			}
			if action == "revoke" {
				d.must(t, http.MethodDelete, "/api/settings/runners/"+m.envID+"/pairing", nil, nil)
				waitResultSubmission(t, conn, request, "unanswered")
				if rows := queuedReceipts(t, conn, id); len(rows) != 1 || rows[0].admitted {
					t.Fatalf("admitted after revoke: %+v", rows)
				}
				return
			}
			m.connect(d)
			result := waitResultSubmission(t, conn, request, "done")
			if result.answer != "echo: wait here" {
				t.Fatalf("reply=%q", result.answer)
			}
		})
	}
}
