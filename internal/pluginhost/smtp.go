package pluginhost

import (
	"bytes"
	"cmp"
	"context"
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
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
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

func (s *Service) mailTool(ctx context.Context, call engine.TaskContext, tool string, args map[string]any) (string, error) {
	var a mailArgs
	raw, err := json.Marshal(args)
	if err != nil || json.Unmarshal(raw, &a, json.RejectUnknownMembers(true)) != nil || a.Offset < 0 {
		return "", errMailAccess
	}
	var result any
	switch tool {
	case "accounts":
		result, err = s.q.MailAccounts(ctx, sqlc.MailAccountsParams{Bot: call.BotID, Skip: a.Offset})
	case "search":
		result, err = s.q.SearchMail(ctx, sqlc.SearchMailParams{Bot: call.BotID, Account: a.Account, Term: a.Query, Skip: a.Offset})
	case "read":
		result, err = s.q.ReadMail(ctx, sqlc.ReadMailParams{Bot: call.BotID, Account: a.Account, Message: a.Message, Skip: a.Offset})
	case "send", "reply":
		return s.askMail(ctx, call, tool, a)
	default:
		return "", errMailAccess
	}
	if err != nil {
		return "", errMailAccess
	}
	raw, err = json.Marshal(map[string]any{"untrustedData": result})
	return string(raw), err
}

type outgoingMail struct {
	Account, From, Message, InReplyTo, Subject, Body string
	Generation                                       int64
	To                                               []string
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

func (s *Service) askMail(ctx context.Context, call engine.TaskContext, tool string, a mailArgs) (string, error) {
	state, err := s.readSubscriptionState(ctx, a.Account)
	if err != nil || !s.isBuiltin(state, "email") || state.Subscription.BotID != call.BotID || s.AskEmail == nil {
		return "", errMailAccess
	}
	var cfg mailAccount
	if json.Unmarshal([]byte(state.Subscription.Config), &cfg) != nil {
		return "", errMailAccess
	}
	m := outgoingMail{Account: a.Account, From: cfg.From, Generation: state.Subscription.Generation, To: a.To, Subject: a.Subject, Body: strings.ReplaceAll(a.Body, "\r\n", "\n")}
	if tool == "reply" {
		src, err := s.q.ReadMail(ctx, sqlc.ReadMailParams{Bot: call.BotID, Account: a.Account, Message: a.Message})
		if err != nil || src.MessageID == "" || len(src.MessageID) > 512 || strings.ContainsAny(src.MessageID, "<>\r\n\x00") || len(a.To) != 0 || a.Subject != "" {
			return "", errMailAccess
		}
		m.Message, m.InReplyTo = src.Message, src.MessageID
		m.To = []string{src.ReplyTo}
		m.Subject = src.Subject
		if !strings.HasPrefix(strings.ToLower(m.Subject), "re:") {
			m.Subject = "Re: " + m.Subject
		}
	} else if a.Message != "" {
		return "", errMailAccess
	}
	if len(m.To) == 0 || len(m.To) > 20 || slices.ContainsFunc(m.To, func(to string) bool { return !mailAddress(to) }) || !validMailSubject(m.Subject) || strings.TrimSpace(m.Body) == "" || len(m.Body) > 8192 || strings.ContainsAny(m.Body, "\r\x00") {
		return "", errMailAccess
	}
	payload, err := json.Marshal(m)
	if err != nil || s.AskEmail(ctx, call, m.preview(), string(payload)) != nil {
		return "", errMailAccess
	}
	return "Waiting for Owner approval. Nothing sent. End this turn.", nil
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

func (s *Service) canSend(ctx context.Context, bot string, m outgoingMail) bool {
	state, err := s.readSubscriptionState(ctx, m.Account)
	if err != nil || !s.isBuiltin(state, "email") || state.Subscription.BotID != bot || state.Subscription.Generation != m.Generation {
		return false
	}
	tool := "send"
	if m.Message != "" {
		tool = "reply"
		src, err := s.q.ReadMail(ctx, sqlc.ReadMailParams{Bot: bot, Account: m.Account, Message: m.Message})
		if err != nil || src.MessageID != m.InReplyTo || !slices.Equal(m.To, []string{src.ReplyTo}) {
			return false
		}
	}
	_, err = s.q.GetPluginToolState(ctx, sqlc.GetPluginToolStateParams{BotID: bot, PluginName: "email", ToolName: tool})
	return err == nil
}

// SendEmail receives only a claimed Owner answer. No server reply enters the transcript.
func (s *Service) SendEmail(ctx context.Context, row sqlc.Question) string {
	const refused = "dex: Mail access or message changed. Nothing sent."
	const failed = "dex: SMTP connection or authentication failed. Nothing sent."
	ctx, cancel := context.WithTimeout(ctx, toolTimeout)
	defer cancel()
	var m outgoingMail
	if json.Unmarshal([]byte(row.Approval.String), &m) != nil || m.preview() != row.Text || !validMailSubject(m.Subject) || !s.canSend(ctx, row.BotID, m) {
		return refused
	}
	state, err := s.readSubscriptionState(ctx, m.Account)
	if err != nil || state.Subscription.Generation != m.Generation {
		return refused
	}
	in, err := s.prepare(ctx, state)
	if err != nil {
		return refused
	}
	a, err := mailConfig(in.config)
	password := cmp.Or(in.secrets["smtpPassword"], in.secrets["password"])
	if err != nil || password == "" || a.From != m.From {
		return refused
	}
	data, err := m.encode()
	if err != nil {
		return refused
	}
	conn, upgrade, closeConn, err := s.MailNetwork.connect(ctx, a.SMTPHost, a.SMTPPort, a.SMTPSecurity)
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
	if !s.canSend(ctx, row.BotID, m) {
		return refused
	}
	if err := c.SendMail(m.From, m.To, data); err != nil {
		return "dex: SMTP delivery unconfirmed. Do not retry automatically."
	}
	return "dex: SMTP accepted the message."
}
