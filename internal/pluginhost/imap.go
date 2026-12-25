package pluginhost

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

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	_ "github.com/emersion/go-message/charset" // Decode MIME text in non-UTF-8 charsets.
	"github.com/emersion/go-message/mail"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/event"
)

type mailCursor struct {
	Validity     uint32
	Last         imap.UID
	QuietThrough imap.UID
}

const (
	mailPage  = 20
	mailBytes = 512 << 10
)

func (s *Service) pollMail(ctx context.Context, sub sqlc.EventSubscription, in callInput, raw sql.NullString) (pollEffect, error) {
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()
	var page pollEffect
	var cursor mailCursor
	if raw.Valid && json.Unmarshal([]byte(raw.String), &cursor) != nil {
		return page, errors.New("invalid mailbox cursor")
	}
	a, err := mailConfig(in.config)
	if err != nil || in.secrets["password"] == "" {
		return page, errors.New("check the mail account and password")
	}
	conn, upgrade, closeConn, err := s.MailNetwork.connect(ctx, a.IMAPHost, a.IMAPPort, a.IMAPSecurity)
	if err != nil {
		return page, errors.New("IMAP connection failed")
	}
	defer closeConn()
	var c *imapclient.Client
	if upgrade != nil {
		c, err = imapclient.NewStartTLS(conn, &imapclient.Options{TLSConfig: upgrade})
		if err != nil {
			return page, errors.New("IMAP STARTTLS failed")
		}
	} else {
		c = imapclient.New(conn, nil)
	}
	defer func() { _ = c.Close() }()
	if c.Login(a.Username, in.secrets["password"]).Wait() != nil {
		return page, errors.New("IMAP login failed")
	}
	box, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil || box.UIDValidity == 0 || box.UIDNext == 0 {
		return page, errors.New("cannot open IMAP INBOX")
	}
	end := box.UIDNext - 1
	if cursor.Validity != box.UIDValidity {
		page.resetMailbox = true
		cursor = mailCursor{Validity: box.UIDValidity, QuietThrough: end}
	}
	if sub.Mode == "collect" {
		cursor.QuietThrough = max(cursor.QuietThrough, end)
	}
	if end > cursor.Last {
		if err := page.fetchMail(c, sub.ID, &cursor, end); err != nil {
			return pollEffect{}, errors.New("IMAP page failed")
		}
	}
	page.Cursor, err = json.Marshal(cursor)
	return page, err
}

func (p *pollEffect) fetchMail(c *imapclient.Client, account string, cursor *mailCursor, end imap.UID) error {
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
			msg := sqlc.SaveEmailParams{Account: account, Message: fmt.Sprintf("%d:%d", cursor.Validity, row.UID), Received: row.InternalDate.UnixMilli(), Truncated: flag(row.RFC822Size > int64(len(data)))}
			decodeMail(data, &msg)
			p.emails = append(p.emails, msg)
			if row.UID > cursor.QuietThrough {
				key := account + "/" + msg.Message
				p.Events = append(p.Events, triggerEvent{Type: "email.received", ChangeKey: key, Objects: []event.Object{{Type: "email", Key: key}}, Title: feedText(msg.Subject, 200), Summary: "Untrusted email from " + msg.Sender + " (" + key + ")", OccurredAt: time.Now().UTC().Format(time.RFC3339)})
			}
		}
	}
	cursor.Last = end
	return nil
}

func decodeMail(data []byte, msg *sqlc.SaveEmailParams) {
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
		msg.Body = plainSummary(body)
	}
}

func mailText(value string, limit int) string {
	value = strings.ReplaceAll(value, "\x00", "")
	return strings.ToValidUTF8(value[:min(limit, len(value))], "�")
}
