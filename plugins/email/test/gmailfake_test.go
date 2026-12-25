package emailtest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMessage struct {
	ID           string
	ThreadID     string
	From         string
	FromAddress  string
	ReplyTo      string
	ReplyToAddr  string
	To           string
	Cc           string
	Subject      string
	Body         string
	Date         string
	MessageID    string
	References   string
	InReplyTo    string
	InternalDate int64
	Snippet      string
	Labels       []string
}

type fakeHistoryEntry struct {
	ID      uint64
	Added   []string
	Deleted []string
}

// fakeGmail is a synthetic Gmail HTTP upstream. It holds no real mail and
// records every request so tests can prove only the fixed Gmail origin is used.
type fakeGmail struct {
	mu           sync.Mutex
	tokens       map[string]string
	messages     map[string]map[string]*fakeMessage
	order        map[string][]string
	history      map[string][]fakeHistoryEntry
	historyID    map[string]uint64
	expireBefore map[string]uint64
	historyCap   int
	failMessage  map[string]int
	oversized    map[string]bool
	hiddenGet    map[string]bool
	listSnapshot map[string][]string
	onFirstList  map[string]func(*fakeGmail, string)
	listSeen     map[string]bool
	requestCount map[string]int
	authTokens   []string
	sendCalls    int
	requestPaths []string
}

func newFakeGmail() *fakeGmail {
	return &fakeGmail{
		tokens:       map[string]string{},
		messages:     map[string]map[string]*fakeMessage{},
		order:        map[string][]string{},
		history:      map[string][]fakeHistoryEntry{},
		historyID:    map[string]uint64{},
		expireBefore: map[string]uint64{},
		failMessage:  map[string]int{},
		oversized:    map[string]bool{},
		hiddenGet:    map[string]bool{},
		listSnapshot: map[string][]string{},
		onFirstList:  map[string]func(*fakeGmail, string){},
		listSeen:     map[string]bool{},
		requestCount: map[string]int{},
	}
}

func (f *fakeGmail) addAccount(token, account string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokens[token] = account
	if _, ok := f.messages[account]; !ok {
		f.messages[account] = map[string]*fakeMessage{}
		f.order[account] = nil
		f.history[account] = nil
	}
}

func (f *fakeGmail) seed(account string, msg fakeMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedLocked(account, msg)
}

func (f *fakeGmail) seedLocked(account string, msg fakeMessage) {
	if msg.ThreadID == "" {
		msg.ThreadID = "thread-" + msg.ID
	}
	if msg.From == "" {
		msg.From = "Sender <sender@example.test>"
	}
	if msg.FromAddress == "" {
		msg.FromAddress = "sender@example.test"
	}
	if msg.To == "" {
		msg.To = account
	}
	if msg.Date == "" {
		msg.Date = "Mon, 01 Jan 2024 00:00:00 +0000"
	}
	if msg.InternalDate == 0 {
		msg.InternalDate = 1704067200000
	}
	if msg.MessageID == "" {
		msg.MessageID = "<" + msg.ID + "@example.test>"
	}
	if msg.Snippet == "" {
		msg.Snippet = msg.Body
		if len(msg.Snippet) > 160 {
			msg.Snippet = msg.Snippet[:160]
		}
	}
	if len(msg.Labels) == 0 {
		msg.Labels = []string{"INBOX", "UNREAD"}
	}
	f.messages[account][msg.ID] = &msg
	f.order[account] = append(f.order[account], msg.ID)
	f.historyID[account]++
	f.history[account] = append(f.history[account], fakeHistoryEntry{ID: f.historyID[account], Added: []string{msg.ID}})
}

//nolint:unparam // helper keeps the account explicit for synthetic multi-account fixtures.
func (f *fakeGmail) addMessage(account, id, subject, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seedLocked(account, fakeMessage{ID: id, Subject: subject, Body: body})
}

func (f *fakeGmail) addMessageRecord(account string, msgs ...fakeMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.historyID[account]++
	entry := fakeHistoryEntry{ID: f.historyID[account]}
	for _, msg := range msgs {
		if msg.ThreadID == "" {
			msg.ThreadID = "thread-" + msg.ID
		}
		if msg.From == "" {
			msg.From = "Sender <sender@example.test>"
		}
		if msg.FromAddress == "" {
			msg.FromAddress = "sender@example.test"
		}
		if msg.To == "" {
			msg.To = account
		}
		if msg.Date == "" {
			msg.Date = "Mon, 01 Jan 2024 00:00:00 +0000"
		}
		if msg.InternalDate == 0 {
			msg.InternalDate = 1704067200000
		}
		if msg.MessageID == "" {
			msg.MessageID = "<" + msg.ID + "@example.test>"
		}
		if msg.Snippet == "" {
			msg.Snippet = msg.Body
		}
		if len(msg.Labels) == 0 {
			msg.Labels = []string{"INBOX"}
		}
		copyMsg := msg
		f.messages[account][copyMsg.ID] = &copyMsg
		f.order[account] = append(f.order[account], copyMsg.ID)
		entry.Added = append(entry.Added, copyMsg.ID)
	}
	f.history[account] = append(f.history[account], entry)
}

func (f *fakeGmail) deleteMessage(account, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.messages[account], id)
	kept := f.order[account][:0]
	for _, existing := range f.order[account] {
		if existing != id {
			kept = append(kept, existing)
		}
	}
	f.order[account] = kept
	f.historyID[account]++
	f.history[account] = append(f.history[account], fakeHistoryEntry{ID: f.historyID[account], Deleted: []string{id}})
}

func (f *fakeGmail) addHistoryAddedOnly(account, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.historyID[account]++
	f.history[account] = append(f.history[account], fakeHistoryEntry{ID: f.historyID[account], Added: []string{id}})
}

func (f *fakeGmail) setHistoryCap(limit int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.historyCap = limit
}

func (f *fakeGmail) setExpireBefore(account string, value uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.expireBefore[account] = value
}

func (f *fakeGmail) setHistoryError(account, id string, status int, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if count <= 0 {
		delete(f.failMessage, account+"/"+id)
		return
	}
	f.failMessage[account+"/"+id] = status*100 + count
}

func (f *fakeGmail) setOversized(account, id string, oversized bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if oversized {
		f.oversized[account+"/"+id] = true
	} else {
		delete(f.oversized, account+"/"+id)
	}
}

func (f *fakeGmail) setOnFirstList(account string, fn func(*fakeGmail, string)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.onFirstList[account] = fn
}

func (f *fakeGmail) sendCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sendCalls
}

func (f *fakeGmail) snapshot() (requests map[string]int, tokens []string, paths []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	requests = map[string]int{}
	maps.Copy(requests, f.requestCount)
	tokens = append([]string(nil), f.authTokens...)
	paths = append([]string(nil), f.requestPaths...)
	return
}

func (f *fakeGmail) authorize(r *http.Request) (string, bool) {
	auth := r.Header.Get("Authorization")
	token, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok {
		return "", false
	}
	f.authTokens = append(f.authTokens, token)
	account, ok := f.tokens[token]
	return account, ok
}

func (f *fakeGmail) pathKey(r *http.Request) string {
	return r.Method + " " + r.URL.Path
}

func (f *fakeGmail) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requestCount[f.pathKey(r)]++
	f.requestPaths = append(f.requestPaths, r.Method+" "+r.URL.Path)

	account, ok := f.authorize(r)
	if !ok {
		writeJSONStatus(w, http.StatusUnauthorized, map[string]any{"error": map[string]any{"code": 401, "message": "invalid token"}})
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/gmail/v1/users/me/messages/send" {
		f.sendCalls++
		writeJSONStatus(w, http.StatusOK, map[string]any{"id": "captured"})
		return
	}
	if r.Method != http.MethodGet {
		writeJSONStatus(w, http.StatusMethodNotAllowed, map[string]any{"error": map[string]any{"code": 405}})
		return
	}
	base := "/gmail/v1/users/me"
	switch {
	case r.URL.Path == base+"/profile":
		f.writeProfile(w, account)
	case r.URL.Path == base+"/messages":
		f.writeMessageList(w, r, account)
	case strings.HasPrefix(r.URL.Path, base+"/messages/"):
		id := strings.TrimPrefix(r.URL.Path, base+"/messages/")
		f.writeMessage(w, account, id)
	case r.URL.Path == base+"/history":
		f.writeHistory(w, r, account)
	default:
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404}})
	}
}

func (f *fakeGmail) writeProfile(w http.ResponseWriter, account string) {
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"emailAddress":  account,
		"historyId":     strconv.FormatUint(f.historyID[account], 10),
		"messagesTotal": len(f.messages[account]),
		"threadsTotal":  len(f.messages[account]),
	})
}

func (f *fakeGmail) writeMessageList(w http.ResponseWriter, r *http.Request, account string) {
	if !f.listSeen[account] {
		f.listSeen[account] = true
		f.listSnapshot[account] = append([]string(nil), f.order[account]...)
		if hook := f.onFirstList[account]; hook != nil {
			hook(f, account)
		}
	}
	ids := f.listSnapshot[account]
	maxResults := 100
	if raw := r.URL.Query().Get("maxResults"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			maxResults = parsed
		}
	}
	offset := 0
	if token := r.URL.Query().Get("pageToken"); token != "" {
		if parsed, err := strconv.Atoi(token); err == nil && parsed >= 0 {
			offset = parsed
		}
	}
	if offset > len(ids) {
		offset = len(ids)
	}
	end := min(offset+maxResults, len(ids))
	messages := make([]map[string]any, 0, end-offset)
	for _, id := range ids[offset:end] {
		messages = append(messages, map[string]any{"id": id, "threadId": "thread-" + id})
	}
	body := map[string]any{"messages": messages, "resultSizeEstimate": len(messages)}
	next := ""
	if end < len(ids) {
		next = strconv.Itoa(end)
		body["nextPageToken"] = next
	}
	if next == "" {
		// A completed list snapshot behaves like a new list on a later baseline.
		delete(f.listSnapshot, account)
		f.listSeen[account] = false
	}
	writeJSONStatus(w, http.StatusOK, body)
}

func (f *fakeGmail) writeMessage(w http.ResponseWriter, account, id string) {
	key := account + "/" + id
	if packed := f.failMessage[key]; packed > 0 {
		status := packed / 100
		count := packed % 100
		if count <= 1 {
			delete(f.failMessage, key)
		} else {
			f.failMessage[key] = status*100 + count - 1
		}
		writeJSONStatus(w, status, map[string]any{"error": map[string]any{"code": status, "message": "injected failure"}})
		return
	}
	if f.oversized[key] {
		body := strings.Repeat("x", 2<<20+4096)
		writeJSONStatus(w, http.StatusOK, map[string]any{"id": id, "threadId": "thread-" + id, "snippet": body[:160], "payload": map[string]any{
			"mimeType": "text/plain",
			"headers":  []map[string]any{{"name": "Subject", "value": "Oversized"}},
			"body":     map[string]any{"data": base64.RawURLEncoding.EncodeToString([]byte(body))},
		}})
		return
	}
	msg, ok := f.messages[account][id]
	if !ok {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "message not found"}})
		return
	}
	headers := []map[string]any{
		{"name": "From", "value": msg.From},
		{"name": "To", "value": msg.To},
		{"name": "Subject", "value": msg.Subject},
		{"name": "Date", "value": msg.Date},
		{"name": "Message-ID", "value": msg.MessageID},
	}
	if msg.Cc != "" {
		headers = append(headers, map[string]any{"name": "Cc", "value": msg.Cc})
	}
	if msg.ReplyTo != "" {
		headers = append(headers, map[string]any{"name": "Reply-To", "value": msg.ReplyTo})
	}
	if msg.References != "" {
		headers = append(headers, map[string]any{"name": "References", "value": msg.References})
	}
	if msg.InReplyTo != "" {
		headers = append(headers, map[string]any{"name": "In-Reply-To", "value": msg.InReplyTo})
	}
	writeJSONStatus(w, http.StatusOK, map[string]any{
		"id":           msg.ID,
		"threadId":     msg.ThreadID,
		"labelIds":     msg.Labels,
		"snippet":      msg.Snippet,
		"internalDate": strconv.FormatInt(msg.InternalDate, 10),
		"historyId":    strconv.FormatUint(f.historyID[account], 10),
		"payload": map[string]any{
			"mimeType": "text/plain",
			"headers":  headers,
			"body":     map[string]any{"data": base64.RawURLEncoding.EncodeToString([]byte(msg.Body))},
		},
	})
}

func (f *fakeGmail) writeHistory(w http.ResponseWriter, r *http.Request, account string) {
	startRaw := r.URL.Query().Get("startHistoryId")
	start, err := strconv.ParseUint(startRaw, 10, 64)
	if err != nil {
		writeJSONStatus(w, http.StatusBadRequest, map[string]any{"error": map[string]any{"code": 400}})
		return
	}
	if expire := f.expireBefore[account]; expire > 0 && start < expire {
		writeJSONStatus(w, http.StatusNotFound, map[string]any{"error": map[string]any{"code": 404, "message": "history expired"}})
		return
	}
	var matching []fakeHistoryEntry
	for _, entry := range f.history[account] {
		if entry.ID > start {
			matching = append(matching, entry)
		}
	}
	limit := 100
	if raw := r.URL.Query().Get("maxResults"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if f.historyCap > 0 && f.historyCap < limit {
		limit = f.historyCap
	}
	offset := 0
	if token := r.URL.Query().Get("pageToken"); token != "" {
		if parsed, err := strconv.Atoi(token); err == nil && parsed >= 0 {
			offset = parsed
		}
	}
	if offset > len(matching) {
		offset = len(matching)
	}
	end := min(offset+limit, len(matching))
	records := make([]map[string]any, 0, end-offset)
	for _, entry := range matching[offset:end] {
		record := map[string]any{"id": strconv.FormatUint(entry.ID, 10)}
		if len(entry.Added) > 0 {
			added := make([]map[string]any, 0, len(entry.Added))
			for _, id := range entry.Added {
				added = append(added, map[string]any{"message": map[string]any{"id": id, "threadId": "thread-" + id}})
			}
			record["messagesAdded"] = added
		}
		if len(entry.Deleted) > 0 {
			deleted := make([]map[string]any, 0, len(entry.Deleted))
			for _, id := range entry.Deleted {
				deleted = append(deleted, map[string]any{"message": map[string]any{"id": id, "threadId": "thread-" + id}})
			}
			record["messagesDeleted"] = deleted
		}
		records = append(records, record)
	}
	body := map[string]any{"history": records, "historyId": strconv.FormatUint(f.historyID[account], 10)}
	if end < len(matching) {
		body["nextPageToken"] = strconv.Itoa(end)
	}
	writeJSONStatus(w, http.StatusOK, body)
}

func writeJSONStatus(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "encode failure", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// gmailClient routes https://gmail.googleapis.com requests to the local TLS test server.
func gmailClient(t *testing.T, srv *httptest.Server) *http.Client {
	t.Helper()
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	addr := srv.Listener.Addr().String()
	var dialer net.Dialer
	return &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, ServerName: "example.com", MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, addr)
			},
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
