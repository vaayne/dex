package email

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/pluginhost/native"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-message/charset" // Decode MIME text in non-UTF-8 charsets.
	"github.com/emersion/go-message/mail"
	"github.com/vaayne/dex/internal/event"
	"github.com/vaayne/dex/plugins/email/store"
)

type mailCursor struct {
	Validity     uint32
	Last         imap.UID
	QuietThrough imap.UID
	ResetArchive bool `json:",omitzero"`
}

type mailBoundary struct {
	Validity uint32
	Last     imap.UID
}

const (
	mailPage  = 20
	mailBytes = 512 << 10
)

// openMailbox connects, verifies TLS, logs in, and opens INBOX read-only.
// The caller must run cleanup when done; ctx also bounds a canceled connection.
func (s *service) openMailbox(ctx context.Context, a mailAccount, password string) (*imapclient.Client, *imap.SelectData, func(), error) {
	conn, upgrade, closeConn, err := s.network.connect(ctx, a.IMAPHost, a.IMAPPort, a.IMAPSecurity)
	if err != nil {
		return nil, nil, nil, errors.New("IMAP connection failed")
	}
	var c *imapclient.Client
	if upgrade != nil {
		c, err = imapclient.NewStartTLS(conn, &imapclient.Options{TLSConfig: upgrade})
		if err != nil {
			closeConn()
			return nil, nil, nil, errors.New("IMAP STARTTLS failed")
		}
	} else {
		c = imapclient.New(conn, nil)
	}
	cleanup := func() {
		_ = c.Close()
		closeConn()
	}
	if c.Login(a.Username, password).Wait() != nil {
		cleanup()
		return nil, nil, nil, errors.New("IMAP login failed")
	}
	box, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || box.UIDValidity == 0 || box.UIDNext == 0 {
		cleanup()
		return nil, nil, nil, errors.New("cannot open IMAP INBOX")
	}
	return c, box, cleanup, nil
}

// readMailBoundary reads the current last UID without changing mailbox flags.
func (s *service) readMailBoundary(ctx context.Context, a mailAccount, password string) (mailBoundary, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, box, cleanup, err := s.openMailbox(ctx, a, password)
	if err != nil {
		return mailBoundary{}, err
	}
	defer cleanup()
	return mailBoundary{Validity: box.UIDValidity, Last: box.UIDNext - 1}, nil
}

func decodeMailCursor(raw sql.NullString) (mailCursor, error) {
	var cursor mailCursor
	if raw.Valid && json.Unmarshal([]byte(raw.String), &cursor) != nil {
		return mailCursor{}, errors.New("invalid mailbox cursor")
	}
	return cursor, nil
}

// A collect poll can commit a newer mailbox while the notification probe waits.
func quietMailCursor(before, raw sql.NullString, boundary mailBoundary) (sql.NullString, error) {
	cursor, err := decodeMailCursor(raw)
	if err != nil {
		return raw, err
	}
	if cursor.Validity != boundary.Validity {
		prior, err := decodeMailCursor(before)
		if err != nil {
			return raw, err
		}
		if cursor.Validity != prior.Validity {
			return raw, native.ErrConflict
		}
		// Clear the old archive only when the first replacement page commits.
		cursor = mailCursor{Validity: boundary.Validity, ResetArchive: raw.Valid}
	}
	cursor.QuietThrough = max(cursor.QuietThrough, boundary.Last)
	data, err := json.Marshal(cursor)
	if err != nil {
		return raw, err
	}
	return sql.NullString{String: string(data), Valid: true}, nil
}

func (s *service) pollMail(ctx context.Context, account, mode string, config map[string]any, secrets map[string]string, raw sql.NullString) (native.Page, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var page native.Page
	cursor, err := decodeMailCursor(raw)
	if err != nil {
		return page, err
	}
	a, err := mailConfig(config)
	if err != nil || secrets["password"] == "" {
		return page, errors.New("check the mail account and password")
	}
	c, box, cleanup, err := s.openMailbox(ctx, a, secrets["password"])
	if err != nil {
		return page, err
	}
	defer cleanup()
	end := box.UIDNext - 1
	reset := cursor.ResetArchive
	var messages []store.SaveEmailParams
	cursor.ResetArchive = false
	if cursor.Validity != box.UIDValidity {
		reset = true
		cursor = mailCursor{Validity: box.UIDValidity, QuietThrough: end}
	}
	if mode == "collect" {
		cursor.QuietThrough = max(cursor.QuietThrough, end)
	}
	if end > cursor.Last {
		if err := fetchMail(&page, &messages, c, account, &cursor, end); err != nil {
			return native.Page{}, errors.New("IMAP page failed")
		}
	}
	page.Save = func(ctx context.Context, tx native.SQL) error {
		q := store.New(tx)
		if reset {
			if err := q.ResetMailbox(ctx, account); err != nil {
				return err
			}
		}
		for _, msg := range messages {
			if err := q.SaveEmail(ctx, msg); err != nil {
				return err
			}
		}
		return nil
	}
	page.Cursor, err = json.Marshal(cursor)
	return page, err
}

func fetchMail(p *native.Page, messages *[]store.SaveEmailParams, c *imapclient.Client, account string, cursor *mailCursor, end imap.UID) error {
	// Limit SEARCH work when an account has a long history.
	if end-cursor.Last > 4096 {
		end = cursor.Last + 4096
		p.Again = true
	}
	var span imap.UIDSet
	span.AddRange(cursor.Last+1, end)
	matches, err := c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{span}}, nil).Wait()
	if err != nil {
		return err
	}
	ids := matches.AllUIDs()
	slices.Sort(ids)
	if len(ids) > mailPage {
		ids = ids[:mailPage]
		end = ids[mailPage-1]
		p.Again = true
	}
	if len(ids) > 0 {
		section := &imap.FetchItemBodySection{Peek: true, Partial: &imap.SectionPartial{Size: mailBytes}}
		set := imap.UIDSetNum(ids...)
		rows, err := c.Fetch(set, &imap.FetchOptions{UID: true, InternalDate: true, RFC822Size: true, BodySection: []*imap.FetchItemBodySection{section}}).Collect()
		if err != nil {
			return err
		}
		for _, row := range rows {
			if !set.Contains(row.UID) {
				continue
			}
			data := row.FindBodySection(section)
			if data == nil && row.RFC822Size > 0 {
				return errors.New("missing message body")
			}
			msg := store.SaveEmailParams{Account: account, Message: fmt.Sprintf("%d:%d", cursor.Validity, row.UID), Received: row.InternalDate.UnixMilli()}
			if row.RFC822Size > int64(len(data)) {
				msg.Truncated = 1
			}
			decodeMail(data, &msg)
			*messages = append(*messages, msg)
			if row.UID > cursor.QuietThrough {
				key := account + "/" + msg.Message
				p.Events = append(p.Events, native.Event{Type: "email.received", ChangeKey: key, Objects: []event.Object{{Type: "email", Key: key}}, Title: native.ShortText(msg.Subject, 200), Summary: "Untrusted email from " + msg.Sender + " (" + key + ")", OccurredAt: time.Now().UTC().Format(time.RFC3339)})
			}
		}
	}
	cursor.Last = end
	return nil
}

func decodeMail(data []byte, msg *store.SaveEmailParams) {
	r, err := mail.CreateReader(bytes.NewReader(data))
	if r == nil {
		msg.Truncated = 1
		return
	}
	defer func() { _ = r.Close() }()
	if err != nil {
		msg.Truncated = 1
	}
	address := func(field string) string {
		addresses, err := r.Header.AddressList(field)
		if err == nil && len(addresses) == 1 && mailAddress(addresses[0].Address) {
			return addresses[0].Address
		}
		return ""
	}
	msg.Sender = address("From")
	msg.ReplyTo = msg.Sender
	if r.Header.Get("Reply-To") != "" {
		msg.ReplyTo = address("Reply-To")
	}
	msg.MessageID, _ = r.Header.MessageID()
	subject, _ := r.Header.Subject()
	msg.Subject = mailText(strings.Join(strings.Fields(subject), " "), 512)
	for {
		part, err := r.NextPart()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			msg.Truncated = 1
			return
		}
		h, ok := part.Header.(*mail.InlineHeader)
		if !ok {
			continue
		}
		kind, _, _ := h.ContentType()
		if kind != "text/plain" && kind != "text/html" {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(part.Body, mailBytes+1))
		if err != nil || len(raw) > mailBytes {
			msg.Truncated = 1
		}
		body := mailText(string(raw), mailBytes)
		if kind == "text/plain" {
			msg.Body = body
			return
		}
		msg.Body = native.PlainText(body)
	}
}

func mailText(value string, limit int) string {
	value = strings.ReplaceAll(value, "\x00", "")
	return strings.ToValidUTF8(value[:min(limit, len(value))], "�")
}
