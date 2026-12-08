// Package dream runs dreaming, as in the Agent Memory Repo spec: from time to time, a bot reads
// the chats since the previous dream, adds what repeats across them to the memory, and cleans the
// memory up.
//
// A dream is a hidden chat with one message (channel key Channel + dream ID), so it gets the durable
// delivery of every message: it survives a restart, and the engine commits its memory changes. The
// dream chat gets Instructions as its system prompt; its message holds only the chats as data. The
// dreams table records which settled messages each dream read; the next dream starts after the
// newest done one.
package dream

import (
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
	"uuid"

	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/prompts"
)

// Channel starts the channel key of a dream. Dreams are chats that the chat list and the API do not
// show.
const Channel = "dream:"

const (
	// One dream reads at most this many messages and bytes of records; the next dream reads the
	// rest.
	maxMessages = 500
	maxBytes    = 100_000
	// A longer text keeps its start and its end, where a correction often is.
	maxHead = 3_000
	maxTail = 1_000
)

// Header starts the message of a dream.
const Header = "Chats since the previous dream, one JSON record per message, oldest first:\n\n"

// Dreamer starts dreams for all bots, one at a time in the shared memory repo.
type Dreamer struct {
	q     *sqlc.Queries
	post  func(ctx context.Context, botID, channelKey, title, id, content string) (int64, error)
	mu    sync.Mutex // serializes checks; pending submissions serialize dreams across checks
	every time.Duration
	now   func() time.Time
}

// New returns a Dreamer that starts at most one dream per bot in each period every.
// The bot must have a model and an unread message that settled at least every ago.
func New(q *sqlc.Queries, post func(ctx context.Context, botID, channelKey, title, id, content string) (int64, error), every time.Duration, now func() time.Time) *Dreamer {
	return &Dreamer{q: q, post: post, every: every, now: now}
}

// Check starts a dream when one is due. Run it at least once an hour; the dreams table, not the
// schedule, decides when a dream is due, so a missed check only delays a dream.
func (d *Dreamer) Check(ctx context.Context) {
	if !d.mu.TryLock() {
		return
	}
	defer d.mu.Unlock()
	bots, err := d.q.ListBotIDs(ctx)
	if err != nil {
		if ctx.Err() == nil {
			slog.Error("list bots for dreams", "err", err)
		}
		return
	}
	for _, botID := range bots {
		if err := d.start(ctx, botID); err != nil && ctx.Err() == nil {
			slog.Error("start a dream", "agent", botID, "err", err)
		}
	}
}

func (d *Dreamer) start(ctx context.Context, botID string) error {
	bot, err := d.q.GetBot(ctx, botID)
	if err != nil || bot.ModelID == "" {
		return err
	}
	// Prefer a quiet moment. This is not a lock: a chat that starts during the dream runs with it,
	// and both change the memory with the edit tool, which fails on a stale file.
	pending, err := d.q.ListPendingSubmissions(ctx, 0)
	if err != nil {
		return err
	}
	for _, p := range pending {
		// All dreams edit one repo. Ordinary work blocks only its own bot.
		if p.BotID == botID || strings.HasPrefix(p.ChannelKey, Channel) {
			return nil
		}
	}
	now := d.now()
	// One dream at a time, and at most one in each period. A failed dream counts too, so a provider
	// that keeps failing costs at most one attempt in each period.
	latest, err := d.q.LatestDream(ctx, botID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	case latest.Status.String == "pending" || now.Sub(time.UnixMilli(latest.CreatedAt)) < d.every:
		return nil
	}

	// Without a done dream, the boundary is zero: read from the first message.
	// The boundary is a settle time, so a clock that goes back can hide a message from all dreams;
	// use a settle sequence if that matters.
	after, err := d.q.DreamBoundary(ctx, botID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	rows, err := d.q.ListDreamInput(ctx, sqlc.ListDreamInputParams{
		BotID:          botID,
		AfterSettledAt: sql.NullInt64{Int64: after.ThroughSettledAt, Valid: true},
		AfterID:        after.ThroughID,
		MaxRows:        maxMessages,
	})
	// Wait until the oldest new message is one period old, so a dream reads a period of chats.
	if err != nil || len(rows) == 0 || now.Sub(time.UnixMilli(rows[0].SettledAt)) < d.every {
		return err
	}
	text, last, err := digest(botID, rows)
	if err != nil {
		return err
	}

	id := uuid.NewV7().String()
	// The row comes first: a crash before the message is stored leaves a dream without a message,
	// which counts as failed.
	err = d.q.CreateDream(ctx, sqlc.CreateDreamParams{
		ID: id, BotID: botID, ThroughSettledAt: last.SettledAt, ThroughID: last.ID,
		CreatedAt: now.UnixMilli(),
	})
	if err != nil {
		return err
	}
	_, err = d.post(ctx, botID, Channel+id, "", id, text)
	return err
}

// record is one message in a dream. JSON keeps the text of a chat inside its fields, whatever the
// text holds; it does not make the text safe to follow, which Instructions forbids.
type record struct {
	MessageID string `json:"message_id"`
	Chat      string `json:"chat"`
	Title     string `json:"title"`
	At        string `json:"at"`
	User      string `json:"user"`
	UserCut   bool   `json:"user_cut,omitzero"`
	Status    string `json:"status"`
	Answer    string `json:"answer,omitempty"`
	AnswerCut bool   `json:"answer_cut,omitzero"`
	Reason    string `json:"reason,omitempty"`
}

// ContainsMessage reports whether a dream digest includes the identified record.
func ContainsMessage(content, id string) bool {
	if !strings.HasPrefix(content, Header) || id == "" {
		return false
	}
	for line := range strings.SplitSeq(strings.TrimPrefix(content, Header), "\n") {
		var entry record
		if json.Unmarshal([]byte(line), &entry) == nil && entry.MessageID == id {
			return true
		}
	}
	return false
}

// digest returns the dream's message for rows, and the last row that it holds.
func digest(botID string, rows []sqlc.ListDreamInputRow) (string, sqlc.ListDreamInputRow, error) {
	var b strings.Builder
	b.WriteString(Header)
	last := rows[0]
	for i, r := range rows {
		rec := record{
			MessageID: r.ID,
			Chat:      sessionSource(botID, r.SessionID),
			Title:     r.Title,
			At:        time.UnixMilli(r.CreatedAt).Format(time.RFC3339),
			Status:    r.Status,
			Reason:    r.Reason.String,
		}
		rec.User, rec.UserCut = cut(r.Content)
		rec.Answer, rec.AnswerCut = cut(r.Answer.String)
		line, err := json.Marshal(rec)
		if err != nil {
			return "", last, err
		}
		// Keep at least one message, so a dream always makes progress.
		if i > 0 && b.Len()+len(line)+1 > maxBytes {
			break
		}
		b.Write(line)
		b.WriteByte('\n')
		last = r
	}
	return b.String(), last, nil
}

func sessionSource(botID string, id int64) string {
	return "dex:" + botID + "/chat/" + strconv.FormatInt(id, 10)
}

// cut keeps the start and the end of a long text. The next dream does not read the rest.
func cut(s string) (string, bool) {
	if utf8.RuneCountInString(s) <= maxHead+maxTail {
		return s, false
	}
	r := []rune(s)
	return string(r[:maxHead]) + "\n[…]\n" + string(r[len(r)-maxTail:]), true
}

// Instructions returns the system prompt of a dream for a bot with the user's instructions
// user.
func Instructions(botID, user string) string {
	return prompts.Dream(botID, user)
}
