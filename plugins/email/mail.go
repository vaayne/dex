package email

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json/v2"
	"errors"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/pluginhost/native"

	"github.com/vaayne/dex/internal/publichttp"
)

// Network lets integration tests route both protocols to a local TLS server.
// The zero value uses public addresses and the system trust store.
type Network struct {
	DialContext func(context.Context, string, string) (net.Conn, error)
	Roots       *x509.CertPool
}

type mailAccount struct {
	IMAPHost     string `json:"imapHost"`
	IMAPPort     int    `json:"imapPort"`
	IMAPSecurity string `json:"imapSecurity"`
	SMTPHost     string `json:"smtpHost"`
	SMTPPort     int    `json:"smtpPort"`
	SMTPSecurity string `json:"smtpSecurity"`
	Username     string `json:"username"`
	From         string `json:"from"`
}

func mailConfig(cfg map[string]any) (mailAccount, error) {
	var a mailAccount
	raw, err := json.Marshal(cfg)
	if err != nil || json.Unmarshal(raw, &a, json.RejectUnknownMembers(true)) != nil || !mailAddress(a.From) {
		return a, fmt.Errorf("%w: use a single email address for the sender", native.ErrInvalid)
	}
	return a, nil
}

func mailAddress(value string) bool {
	a, err := mail.ParseAddress(value)
	return err == nil && a.Address == value && len(value) <= 254 && !strings.ContainsAny(value, "\r\n\x00")
}

// Protocol clients can change deadlines. Close the socket on cancellation too.
func (n Network) connect(ctx context.Context, host string, port int, security string) (net.Conn, *tls.Config, func(), error) {
	dial := n.DialContext
	if dial == nil {
		dial = publichttp.DialContext(&net.Dialer{Timeout: 10 * time.Second})
	}
	raw, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return nil, nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	closeConn := func() { stop(); _ = raw.Close() }
	conf := &tls.Config{ServerName: host, RootCAs: n.Roots, MinVersion: tls.VersionTLS12}
	if security == "starttls" {
		return raw, conf, closeConn, nil
	}
	conn := tls.Client(raw, conf)
	if err := conn.HandshakeContext(ctx); err != nil {
		closeConn()
		return nil, nil, nil, err
	}
	return conn, nil, closeConn, nil
}

var errMailAccess = errors.New("mail account or message unavailable")
