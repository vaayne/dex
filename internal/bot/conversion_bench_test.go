package bot_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/internal/bot"
	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
)

// BenchmarkConversion keeps the source fixed while unrelated history and live
// queues grow. Run one iteration per size to measure the first transfer.
func BenchmarkConversion(b *testing.B) {
	for _, size := range []int{100, 1000000} {
		b.Run(fmt.Sprintf("entries-%d", size), func(b *testing.B) {
			ctx := b.Context()
			path := filepath.Join(b.TempDir(), "control.sqlite")
			conn, err := db.Open(ctx, path)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			exec := func(query string, args ...any) {
				b.Helper()
				if _, err := conn.ExecContext(ctx, query, args...); err != nil {
					b.Fatal(err)
				}
			}
			exec(`CREATE TEMP TABLE numbers(id INTEGER PRIMARY KEY);
 WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO numbers SELECT i FROM n`, size)
			exec(`BEGIN;
 INSERT INTO bots(id,name,model_provider,model_id,created_at) VALUES ('default','Default','','',0);
 INSERT INTO exec_record_ids VALUES(1,'conversation');
 INSERT INTO conversation_owners VALUES (1,'default',0);
 INSERT INTO exec_conversations(id,record) VALUES(1,'{"id":1}');
 INSERT INTO exec_record_ids SELECT 10000000+id,'entry' FROM numbers;
 INSERT INTO exec_entries(id,conversation_id,commit_seq,record) SELECT 10000000+id,1,id,json_object('id',10000000+id,'text',printf('%0512d',id)) FROM numbers;
 INSERT INTO exec_record_ids SELECT 20000000+id,'task' FROM numbers WHERE id%10=0;
 INSERT INTO exec_tasks SELECT 20000000+id,1,'test','running',0,0,'{}' FROM numbers WHERE id%10=0;
 INSERT INTO exec_record_ids SELECT 30000000+id,'submission' FROM numbers WHERE id%10=0;
 INSERT INTO exec_submissions(id,conversation_id,status,record) SELECT 30000000+id,1,'queued','{}' FROM numbers WHERE id%10=0;
 INSERT INTO sessions(id,bot_id,channel_key,created_at) SELECT 10000000+id,'default','chat:'||id,0 FROM numbers WHERE id%10=0;
 COMMIT;`)
			service := bot.New(sqlc.New(conn), conn, new(sync.Mutex), nil)
			var started, committed time.Time
			service.HoldIdle = func(context.Context, string) (func(), error) { started = time.Now(); return func() {}, nil }
			service.RefreshConverted = func(_ context.Context, _ string, ids []int64) error {
				committed = time.Now()
				if len(ids) != 100 {
					b.Fatalf("transferred %d", len(ids))
				}
				return nil
			}
			bytes := func(suffix string) int64 {
				f, err := os.Stat(path + suffix)
				if os.IsNotExist(err) {
					return 0
				}
				if err != nil {
					b.Fatal(err)
				}
				return f.Size()
			}
			b.StopTimer()
			b.ResetTimer()
			for i := range b.N {
				source, err := service.CreateBot(ctx, bot.Patch{Name: new(fmt.Sprintf("Source %d", i))})
				if err != nil {
					b.Fatal(err)
				}
				start := 100 + i*100
				exec("INSERT INTO exec_record_ids SELECT ?+id,'conversation' FROM numbers WHERE id<=100", start)
				exec("INSERT INTO exec_conversations(id,record) SELECT ?+id,json_object('id',?+id) FROM numbers WHERE id<=100", start, start)
				exec("INSERT INTO conversation_owners SELECT ?+id,?,0 FROM numbers WHERE id<=100", start, source.ID)
				exec(`INSERT INTO sessions(id,bot_id,channel_key,execution_id,created_at) SELECT 20000000+?+id,?,CASE WHEN id=1 THEN 'main' ELSE 'chat:'||id END,?+id,0 FROM numbers WHERE id<=100`, start, source.ID, start)
				exec("PRAGMA wal_checkpoint(TRUNCATE)")
				before := bytes("")
				b.StartTimer()
				t := time.Now()
				p, err := service.PreviewConversion(ctx, source.ID)
				if err != nil {
					b.Fatal(err)
				}
				preview := time.Now()
				job, err := service.ConfirmConversion(ctx, source.ID, uuid.NewV7().String(), p.Digest)
				if err != nil {
					b.Fatal(err)
				}
				claim := time.Now()
				if err := service.ResumeConversions(ctx); err != nil {
					b.Fatal(err)
				}
				end := time.Now()
				b.StopTimer()
				if got, err := service.Conversion(ctx, job.RequestID); err != nil || got.Phase != "complete" {
					b.Fatalf("phase %s %v", got.Phase, err)
				}
				b.Logf("db=%d wal=%d dbGrowth=%d preview=%v confirm=%v transfer=%v release=%v held=%v total=%v", before, bytes("-wal"), bytes("")-before, preview.Sub(t), claim.Sub(preview), committed.Sub(started), end.Sub(committed), end.Sub(started), end.Sub(t))
			}
		})
	}
}
