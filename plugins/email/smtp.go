package email

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/vaayne/dex/internal/pluginhost/native"
	"github.com/vaayne/dex/plugins/email/store"
)

type mailArgs struct {
	Account string   `json:"account"`
	Message string   `json:"message"`
	Query   string   `json:"query"`
	Offset  int64    `json:"offset"`
	To      []string `json:"to"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
}

func mailTool(ctx context.Context, access native.Access, tool string, args map[string]any) (native.Result, error) {
	var a mailArgs
	raw, err := json.Marshal(args)
	if err != nil || json.Unmarshal(raw, &a, json.RejectUnknownMembers(true)) != nil || a.Offset < 0 {
		return native.Result{}, errMailAccess
	}
	var result any
	if tool == "accounts" {
		accounts, err := access.List(a.Offset)
		if err != nil {
			return native.Result{}, err
		}
		list := make([]map[string]string, len(accounts))
		for i, account := range accounts {
			var cfg mailAccount
			if err := json.Unmarshal([]byte(account.Config), &cfg); err != nil {
				return native.Result{}, err
			}
			list[i] = map[string]string{"account": account.ID, "name": account.Name, "sender": cfg.From}
		}
		result = list
	} else {
		account, tx, err := access.Open(a.Account)
		if err != nil {
			return native.Result{}, err
		}
		q := store.New(tx)
		switch tool {
		case "search":
			result, err = q.SearchMail(ctx, store.SearchMailParams{Account: account.ID, Term: a.Query, Skip: a.Offset})
		case "read":
			result, err = q.ReadMail(ctx, store.ReadMailParams{Account: account.ID, Message: a.Message, Skip: a.Offset})
		case "send", "reply":
			return askMail(ctx, q, account, tool, a)
		default:
			return native.Result{}, errMailAccess
		}
		if err != nil {
			return native.Result{}, err
		}
	}
	raw, err = json.Marshal(map[string]any{"untrustedData": result})
	return native.Result{Content: string(raw)}, err
}

type outgoingMail struct {
	Account, From, Message, InReplyTo, Subject, Body string

	To []string
}

func (m outgoingMail) preview() string {
	reply := ""
	if m.Message != "" {
		reply = fmt.Sprintf("Reply to: %s <%s>\n", m.Message, m.InReplyTo)
	}
	return fmt.Sprintf("Send one email? Approval expires in 10 minutes.\nAccount: %s\nFrom: %s\nTo: %s\n%sSubject: %s\n\n%s", m.Account, m.From, strings.Join(m.To, ", "), reply, m.Subject, m.Body)
}

// Header folding and MIME decoding can change the subject after approval.
func validMailSubject(subject string) bool {
	if len(subject) > 600 || strings.ContainsFunc(subject, unicode.IsControl) {
		return false
	}
	var h mail.Header
	h.SetSubject(subject)
	raw, err := h.Raw("Subject")
	if err != nil {
		return false
	}
	var received mail.Header
	received.AddRaw(raw)
	decoded, err := received.Subject()
	return err == nil && decoded == subject
}

func askMail(ctx context.Context, q *store.Queries, account native.Account, tool string, a mailArgs) (native.Result, error) {
	var cfg mailAccount
	if json.Unmarshal([]byte(account.Config), &cfg) != nil {
		return native.Result{}, errMailAccess
	}
	m := outgoingMail{Account: account.ID, From: cfg.From, To: a.To, Subject: a.Subject, Body: strings.ReplaceAll(a.Body, "\r\n", "\n")}
	if tool == "reply" {
		src, err := q.ReadMail(ctx, store.ReadMailParams{Account: account.ID, Message: a.Message})
		if err != nil || src.MessageID == "" || len(src.MessageID) > 512 || strings.ContainsAny(src.MessageID, "<>\r\n\x00") || len(a.To) != 0 || a.Subject != "" {
			return native.Result{}, errMailAccess
		}
		m.Message, m.InReplyTo = src.Message, src.MessageID
		m.To = []string{src.ReplyTo}
		m.Subject = src.Subject
		if !strings.HasPrefix(strings.ToLower(m.Subject), "re:") {
			m.Subject = "Re: " + m.Subject
		}
	} else if a.Message != "" {
		return native.Result{}, errMailAccess
	}
	if len(m.To) == 0 || len(m.To) > 20 || slices.ContainsFunc(m.To, func(to string) bool { return !mailAddress(to) }) || !validMailSubject(m.Subject) || strings.TrimSpace(m.Body) == "" || len(m.Body) > 8192 || strings.ContainsAny(m.Body, "\r\x00") {
		return native.Result{}, errMailAccess
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return native.Result{}, err
	}
	return native.Result{Preview: m.preview(), Payload: payload, Content: "Waiting for Owner approval. Nothing sent. End this turn."}, nil
}

func (m outgoingMail) encode() (*bytes.Buffer, error) {
	var h mail.Header
	h.SetDate(time.Now())
	if err := h.GenerateMessageID(); err != nil {
		return nil, err
	}
	h.SetAddressList("From", []*mail.Address{{Address: m.From}})
	var recipients []*mail.Address
	for _, to := range m.To {
		recipients = append(recipients, &mail.Address{Address: to})
	}
	h.SetAddressList("To", recipients)
	h.SetSubject(m.Subject)
	if m.InReplyTo != "" {
		h.SetMsgIDList("In-Reply-To", []string{m.InReplyTo})
		h.SetMsgIDList("References", []string{m.InReplyTo})
	}
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	var data bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&data, h)
	if err != nil {
		return nil, err
	}
	_, err = io.WriteString(w, m.Body)
	return &data, cmp.Or(err, w.Close())
}

// send receives only a claimed Owner answer. No server reply enters the transcript.
func (s *service) send(ctx context.Context, preview string, payload jsontext.Value, authorize native.Authorize) string {
	const refused = "dex: Mail access or message changed. Nothing sent."
	const failed = "dex: SMTP connection or authentication failed. Nothing sent."
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var m outgoingMail
	if json.Unmarshal(payload, &m) != nil || m.preview() != preview || !validMailSubject(m.Subject) {
		return refused
	}
	var a mailAccount
	check := func(account native.Account, tx native.SQL) error {
		if account.ID != m.Account || json.Unmarshal([]byte(account.Config), &a) != nil || a.From != m.From {
			return errMailAccess
		}
		if m.Message != "" {
			src, err := store.New(tx).ReadMail(ctx, store.ReadMailParams{Account: account.ID, Message: m.Message})
			if err != nil || src.MessageID != m.InReplyTo || !slices.Equal(m.To, []string{src.ReplyTo}) {
				return errMailAccess
			}
		}
		return nil
	}
	secrets, err := authorize(ctx, check)
	password := cmp.Or(secrets["smtpPassword"], secrets["password"])
	if err != nil || password == "" {
		return refused
	}
	data, err := m.encode()
	if err != nil {
		return refused
	}
	conn, upgrade, closeConn, err := s.network.connect(ctx, a.SMTPHost, a.SMTPPort, a.SMTPSecurity)
	if err != nil {
		return failed
	}
	defer closeConn()
	var c *smtp.Client
	if upgrade != nil {
		c, err = smtp.NewClientStartTLS(conn, upgrade)
		if err != nil {
			return failed
		}
	} else {
		c = smtp.NewClient(conn)
	}
	defer func() { _ = c.Close() }()
	if c.Auth(sasl.NewPlainClient("", a.Username, password)) != nil {
		return failed
	}
	if current, err := authorize(ctx, check); err != nil || cmp.Or(current["smtpPassword"], current["password"]) != password {
		return refused
	}
	if err := c.SendMail(m.From, m.To, data); err != nil {
		return "dex: SMTP delivery unconfirmed. Do not retry automatically."
	}
	return "dex: SMTP accepted the message."
}
