package upgrade

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vaayne/dex/harness/durable"
	storage "github.com/vaayne/dex/harness/durable/storage/sqlite"
)

// Reserve each Bot's complete allocator range, including holes left by
// abandoned reservations. A constant translation preserves all order tests.
type splitStore struct {
	bot, path                         string
	offset, sequence, nextID, nextSeq int64
}

func planImports(ctx context.Context, c *sql.DB, backup string, bots []string) ([]splitStore, error) {
	if err := requireSQL(ctx, c, "not exists(select 1 from bot_deletions join bots on bots.id=bot_id)"); err != nil {
		return nil, err
	}
	// Speech receipts are keyed by platform input, independent of native tool IDs.
	if err := requireSQL(ctx, c, "not exists(select 1 from telegram_effects where kind<>'stt' or operation_key<>'stt:'||source_key)"); err != nil {
		return nil, err
	}
	var stores []splitStore
	// An unused Bot may have no database. Any stored execution reference
	// requires a source, even if its Session no longer has an active binding.
	rows, err := c.QueryContext(ctx, `select bot_id from sessions where execution_id is not null
 union select bot_id from monitors where target_execution_id<>0
 union select s.bot_id from telegram_callbacks t left join sessions s on s.id=t.session_id where t.execution_id<>0
 union select s.bot_id from cli_bindings b left join sessions s on s.id=b.session_id where b.seen_input<>0
 union select s.bot_id from submissions u left join sessions s on s.id=u.result_child_id where u.native_answer_id<>0
 union select bot_id from operations where action='fork' and result->>'entryId'<>0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var bot string
		if err = rows.Scan(&bot); err != nil {
			return nil, err
		}
		if _, ok := slices.BinarySearch(bots, bot); !ok {
			return nil, fmt.Errorf("missing state.sqlite for %s", bot)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var offset, seq int64
	for _, bot := range bots {
		var live, deleted bool
		if err := c.QueryRowContext(ctx, "select exists(select 1 from bots where id=?),exists(select 1 from bot_deletions where bot_id=?)", bot, bot).Scan(&live, &deleted); err != nil {
			return nil, err
		}
		if deleted {
			continue
		}
		if !live {
			return nil, fmt.Errorf("unknown Bot database %s", bot)
		}
		folder := filepath.Join(backup, "agents", bot)
		src := splitStore{bot: bot, path: filepath.Join(folder, "work"), offset: offset, sequence: seq}
		if err := src.prepare(ctx, c); err != nil {
			return nil, fmt.Errorf("%s: %w", bot, err)
		}
		stores = append(stores, src)
		offset, seq = src.nextID-1, src.nextSeq-1
	}
	return stores, nil
}

func (s *splitStore) prepare(ctx context.Context, c *sql.DB) error {
	if err := snapshot(ctx, filepath.Join(filepath.Dir(s.path), stateFile), s.path); err != nil {
		return err
	}
	legacy, err := openExisting(s.path)
	if err != nil {
		return err
	}
	defer legacy.Close()
	if err = requireSQL(ctx, legacy, `(select count(*) from sqlite_schema where type='table')=9 and
 (select version from durable_schema where singleton=1) between 1 and 3 and
 (select count(*) from durable_schema)=1 and (select count(*) from durable_metadata)=1`); err != nil {
		return err
	}
	if err = legacy.Close(); err != nil {
		return err
	}
	// Reuse the original v2/v3 migrations, including indexed string decoding.
	st, err := storage.OpenUpTo(ctx, s.path, storage.Options{}, 4)
	if err != nil {
		return err
	}
	if err = st.Close(ctx); err != nil {
		return err
	}
	if _, err = c.ExecContext(ctx, "attach ? as old", s.path); err != nil {
		return err
	}
	var raw string
	var seq int64
	if err = c.QueryRowContext(ctx, "select next_id,next_seq from old.durable_metadata where singleton=1").Scan(&raw, &seq); err != nil {
		return err
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || strconv.FormatInt(id, 10) != raw || id < 2 || seq < 1 || id > durable.MaxID-s.offset || seq > durable.MaxID-s.sequence {
		return errors.New("invalid or exhausted allocator")
	}
	s.nextID, s.nextSeq = id+s.offset, seq+s.sequence
	if err = requireSQL(ctx, c, `not exists(select 1 from old.exec_record_ids where id<1 or id>=?)
 and not exists(select 1 from old.exec_entries where commit_seq<1 or commit_seq>=?2)
 and not exists(select 1 from old.exec_documents where created_at<1 or created_at>=?2 or retired_at>=?2 or retired_at<created_at)
 and not exists(select 1 from old.exec_document_revisions where seq<1 or seq>=?2)`, id, seq); err != nil {
		return err
	}
	if err = s.control(ctx, c); err != nil {
		return err
	}
	_, err = c.ExecContext(ctx, "detach old")
	return err
}

func (s splitStore) control(ctx context.Context, c *sql.DB) error {
	// Validate against the original Bot namespace, before any shifted number can
	// accidentally resolve to a different Bot's record.
	for _, ref := range []struct{ from, field, kind string }{
		{"sessions", "execution_id", "conversations"},
		{"monitors", "target_execution_id", "conversations"},
		{"telegram_callbacks t join sessions s on s.id=t.session_id", "t.execution_id", "conversations"},
		{"cli_bindings join sessions on sessions.id=session_id", "seen_input", "entries"},
		{"submissions join sessions on sessions.id=result_child_id", "native_answer_id", "entries"},
		{"operations where action='fork' and", "json_extract(result,'$.entryId')", "entries"},
	} {
		from := ref.from
		if !strings.HasSuffix(from, " and") {
			from += " where"
		}
		if err := requireSQL(ctx, c, "not exists(select 1 from "+from+" bot_id=? and "+ref.field+"<>0 and "+ref.field+" not in(select id from old.exec_"+ref.kind+"))", s.bot); err != nil {
			return err
		}
	}
	// Match the original child answer before remapping. A result:<request>
	// receipt also identifies the specific input. Older keys only identify
	// the child. copyRecords validates the execution chain before publication.
	if err := requireSQL(ctx, c, `not exists(
 with answers as materialized (
   select conversation_id,request_id,record->>'answer' as answer from old.exec_submissions
   where status='done' and record->>'type'='input' and record->>'answer' is not null
 )
 select 1 from submissions u left join sessions c on c.id=u.result_child_id
 left join answers a on a.conversation_id=c.execution_id and a.answer=u.native_answer_id
 and (u.id not glob 'result:*' or u.id='result:'||a.request_id)
 where u.native_answer_id>0 and (c.id is null or (c.bot_id=? and a.answer is null)))`, s.bot); err != nil {
		return err
	}
	// Stage unique columns outside the positive range to avoid update-order collisions.
	for _, q := range []string{
		"update sessions set execution_id=-(execution_id+?2) where bot_id=?1 and execution_id>0",
		"update sessions set execution_id=-execution_id where bot_id=?1 and execution_id<0",
		"update monitors set target_execution_id=target_execution_id+?2 where bot_id=?1 and target_execution_id>0",
		"update telegram_callbacks set execution_id=execution_id+?2 where execution_id>0 and session_id in(select id from sessions where bot_id=?1)",
		"update cli_bindings set seen_input=seen_input+?2 where seen_input>0 and session_id in(select id from sessions where bot_id=?1)",
		"update submissions set native_answer_id=-(native_answer_id+?2) where native_answer_id>0 and result_child_id in(select id from sessions where bot_id=?1)",
		"update submissions set native_answer_id=-native_answer_id where native_answer_id<0 and result_child_id in(select id from sessions where bot_id=?1)",
		"update operations set result=json_replace(result,'$.entryId',(result->>'entryId')+?2) where bot_id=?1 and action='fork' and result->>'entryId'>0",
	} {
		if _, err := c.ExecContext(ctx, q, s.bot, s.offset); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}
	for table, col := range map[string]string{"operations": "key", "questions": "tool_operation_key", "monitors": "operation_key", "outbox_files": "operation_key"} {
		// Other keys (Web request UUIDs, for example) are business identifiers.
		prefix := "bot_id||'/'"
		suffix := "substr(" + col + ",length(bot_id)+2)"
		where := " where bot_id=?1 and " + col + "=" + prefix + "||cast(" + suffix + " as integer)"
		if err := requireSQL(ctx, c, "not exists(select 1 from "+table+where+" and cast("+suffix+" as integer) not in(select id from old.exec_tasks where kind='pi.tool'))", s.bot); err != nil {
			return err
		}
	}
	return nil
}

func (s splitStore) merge(ctx context.Context, c *sql.DB) error {
	if _, err := c.ExecContext(ctx, "attach ? as old", s.path); err != nil {
		return err
	}
	if err := s.copyRecords(ctx, c); err != nil {
		return err
	}
	// Verify each import before detaching its source.
	if err := requireSQL(ctx, c, `(select count(*) from exec_record_ids where bot_id=?1)=(select count(*) from old.exec_record_ids)
 and (select count(*) from exec_document_revisions d join exec_record_ids r on r.id=d.document_id where r.bot_id=?1)=(select count(*) from old.exec_document_revisions)
 and (select next_id from durable_metadata)=cast(?2 as text) and (select next_seq from durable_metadata)=?3`, s.bot, s.nextID, s.nextSeq); err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, "detach old"); err != nil {
		return err
	}
	return os.Remove(s.path)
}
