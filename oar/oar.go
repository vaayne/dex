// Package oar implements the provider-independent Open Agent Runtime wire contract.
package oar

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const VoyageFormat = "oar-voyage/3"

type Header struct {
	Runtime     string `json:"runtime"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	ServiceTier string `json:"serviceTier,omitempty"`
	CWD         string `json:"cwd"`
	SessionID   string `json:"sessionId"`
	StartedAt   int64  `json:"startedAt"`
	Recorder    string `json:"recorder"`
}
type Record struct {
	Kind       string                     `json:"kind"`
	Seq        int64                      `json:"seq,omitempty"`
	SessionID  string                     `json:"sessionId,omitempty"`
	AgentPath  []string                   `json:"agentPath,omitempty"`
	ReceivedAt int64                      `json:"receivedAt,omitempty"`
	Type       string                     `json:"type,omitempty"`
	RequestID  string                     `json:"requestId,omitempty"`
	Input      any                        `json:"input,omitempty"`
	Output     any                        `json:"output,omitempty"`
	Native     json.RawMessage            `json:"native,omitempty"`
	Body       json.RawMessage            `json:"body,omitempty"`
	Extra      map[string]json.RawMessage `json:"-"`
}

// UnmarshalJSON keeps provider-specific fields available across a Go round trip.
func (r *Record) UnmarshalJSON(data []byte) error {
	type alias Record
	var v alias
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	for _, key := range []string{"kind", "seq", "sessionId", "agentPath", "receivedAt", "type", "requestId", "input", "output", "native", "body"} {
		delete(raw, key)
	}
	v.Extra = raw
	*r = Record(v)
	return nil
}

func (r Record) MarshalJSON() ([]byte, error) {
	type alias Record
	base, err := json.Marshal(alias(r))
	if err != nil {
		return nil, err
	}
	if len(r.Extra) == 0 {
		return base, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(base, &raw); err != nil {
		return nil, err
	}
	for key, value := range r.Extra {
		if _, exists := raw[key]; !exists {
			raw[key] = value
		}
	}
	return json.Marshal(raw)
}

type Line struct {
	Kind   string  `json:"kind"`
	Format string  `json:"format,omitempty"`
	Header *Header `json:"header,omitempty"`
	Record *Record `json:"record,omitempty"`
	At     int64   `json:"at,omitempty"`
	Reason string  `json:"reason,omitempty"`
}

func HeaderLine(h Header) ([]byte, error) {
	v := map[string]any{"kind": "header", "format": VoyageFormat, "runtime": h.Runtime, "cwd": h.CWD, "sessionId": h.SessionID, "startedAt": h.StartedAt, "recorder": h.Recorder}
	if h.Model != "" {
		v["model"] = h.Model
	}
	if h.Effort != "" {
		v["effort"] = h.Effort
	}
	if h.ServiceTier != "" {
		v["serviceTier"] = h.ServiceTier
	}
	return json.Marshal(v)
}
func RecordLine(r Record) ([]byte, error) {
	return json.Marshal(struct {
		Kind   string `json:"kind"`
		Record Record `json:"record"`
	}{"record", r})
}
func EndLine(at int64, reason string) ([]byte, error) {
	return json.Marshal(Line{Kind: "end", At: at, Reason: reason})
}
func WriteLine(w io.Writer, b []byte) error   { _, err := fmt.Fprintln(w, string(b)); return err }
func EncodeCommand(c Command) ([]byte, error) { return json.Marshal(c) }
func DecodeCommand(b []byte) (Command, error) {
	var c Command
	if err := json.Unmarshal(b, &c); err != nil {
		return c, err
	}
	if c.Action == "" || c.RequestID == "" {
		return c, errors.New("oar: command action and requestId are required")
	}
	return c, nil
}
func DispatchCommand(s *Session, b []byte) ([]byte, error) {
	c, err := DecodeCommand(b)
	if err != nil {
		return nil, err
	}
	return json.Marshal(s.Command(c))
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// ReadVoyage validates the discriminated JSONL envelope and returns its records.
func ReadVoyage(r io.Reader) (Header, []Record, string, error) {
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 4096), 16<<20)
	var h Header
	var out []Record
	ended := false
	first := true
	var reason string
	var lastSeq int64
	for s.Scan() {
		var l Line
		if err := json.Unmarshal(s.Bytes(), &l); err != nil {
			return h, nil, "", err
		}
		if first {
			var raw map[string]json.RawMessage
			if err := json.Unmarshal(s.Bytes(), &raw); err != nil {
				return h, nil, "", err
			}
			var kind, format string
			_ = json.Unmarshal(raw["kind"], &kind)
			_ = json.Unmarshal(raw["format"], &format)
			delete(raw, "kind")
			delete(raw, "format")
			if kind != "header" || format != VoyageFormat || json.Unmarshal(mustJSON(raw), &h) != nil {
				return h, nil, "", errors.New("oar: invalid voyage header")
			}
			first = false
			continue
		}
		if ended {
			return h, out, "", errors.New("oar: line follows end")
		}
		switch l.Kind {
		case "record":
			if l.Record == nil {
				return h, nil, "", errors.New("oar: record is missing")
			}
			if l.Record.Seq <= lastSeq {
				return h, nil, "", errors.New("oar: record seq is not strictly increasing")
			}
			if l.Record.SessionID != h.SessionID {
				return h, nil, "", errors.New("oar: record sessionId differs from header")
			}
			lastSeq = l.Record.Seq
			out = append(out, *l.Record)
		case "end":
			ended = true
			reason = l.Reason
		default:
			return h, nil, "", fmt.Errorf("oar: unknown line kind %q", l.Kind)
		}
	}
	if err := s.Err(); err != nil {
		return h, nil, "", err
	}
	if first {
		return h, nil, "", errors.New("oar: empty voyage")
	}
	if !ended {
		return h, out, "", errors.New("oar: truncated voyage")
	}
	return h, out, reason, nil
}

type Command struct {
	Action    string `json:"action"`
	RequestID string `json:"requestId"`
	Input     any    `json:"input,omitempty"`
}
type Event struct {
	Type      string   `json:"type"`
	Seq       int64    `json:"seq"`
	SessionID string   `json:"sessionId"`
	AgentPath []string `json:"agentPath,omitempty"`
	Text      string   `json:"text,omitempty"`
	Tool      string   `json:"tool,omitempty"`
	RequestID string   `json:"requestId,omitempty"`
	Code      string   `json:"code,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	Data      any      `json:"data,omitempty"`
}
type Result struct {
	Accepted  bool   `json:"accepted"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

func Unsupported(capability string) Result {
	return Result{Code: "unsupported", Reason: "OAR capability is unsupported: " + capability}
}

type Session struct {
	mu        sync.Mutex
	id        string
	seq       int64
	records   []Record
	events    []Event
	cancelled bool
}

func Start(id string) *Session { return &Session{id: id} }
func Resume(id string, records []Record) *Session {
	s := Start(id)
	s.records = append(s.records, records...)
	if len(records) > 0 {
		s.seq = records[len(records)-1].Seq
	}
	return s
}
func (s *Session) ID() string { s.mu.Lock(); defer s.mu.Unlock(); return s.id }
func (s *Session) Append(r Record) Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	r.Seq = s.seq
	r.SessionID = s.id
	if r.ReceivedAt == 0 {
		r.ReceivedAt = time.Now().UnixMilli()
	}
	s.records = append(s.records, r)
	s.events = append(s.events, eventFromRecord(r))
	return r
}
func (s *Session) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record(nil), s.records...)
}
func (s *Session) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Event(nil), s.events...)
}

func eventFromRecord(r Record) Event {
	return Event{Type: r.Type, Seq: r.Seq, SessionID: r.SessionID, AgentPath: append([]string(nil), r.AgentPath...), RequestID: r.RequestID, Data: r.Output, Text: textFromBody(r.Body)}
}
func textFromBody(b json.RawMessage) string {
	var v struct {
		Text string `json:"text"`
	}
	if len(b) > 0 {
		_ = json.Unmarshal(b, &v)
	}
	return v.Text
}

// Transcript returns the durable record stream in wire order. It is a copy and
// can be safely retained by a caller while the session continues.
func (s *Session) Transcript() []Record { return s.Records() }

// EventsFrom projects the small, stable event fields from records. Native
// payloads remain available on the records for runtime-specific consumers.
func EventsFrom(records []Record) []Event {
	out := make([]Event, 0, len(records))
	for _, r := range records {
		out = append(out, eventFromRecord(r))
	}
	return out
}
func (s *Session) Cancel() Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelled {
		return Result{Accepted: false, Code: "already_cancelled", Reason: "session is already cancelled"}
	}
	s.cancelled = true
	return Result{Accepted: true, SessionID: s.id}
}
func (s *Session) Command(c Command) Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelled {
		return Result{Code: "session_cancelled", Reason: "session is cancelled"}
	}
	switch c.Action {
	case "start", "resume", "prompt", "steer", "queue", "withdraw", "stop_task", "abort", "dispose", "compact", "goal_set", "goal_read", "goal_clear", "configure":
		return Result{Accepted: true, SessionID: s.id}
	case "cancel":
		s.cancelled = true
		return Result{Accepted: true, SessionID: s.id}
	default:
		return Unsupported(c.Action)
	}
}

type Adaptor interface {
	Name() string
	Start(id string) (*Session, error)
	Resume(id string) (*Session, error)
	Cancel(*Session) Result
}
type BasicAdaptor struct {
	Runtime      string
	Capabilities map[string]bool
}

func (a BasicAdaptor) Name() string { return a.Runtime }
func (a BasicAdaptor) Start(id string) (*Session, error) {
	if a.Runtime == "" {
		return nil, errors.New("oar: adaptor runtime is required")
	}
	return Start(id), nil
}
func (a BasicAdaptor) Resume(id string) (*Session, error) { return a.Start(id) }
func (a BasicAdaptor) Cancel(s *Session) Result           { return s.Cancel() }

type CodexAdaptor struct{ BasicAdaptor }

func NewCodexAdaptor() CodexAdaptor {
	return CodexAdaptor{BasicAdaptor{Runtime: "codex", Capabilities: map[string]bool{"resume": true, "cancel": true, "prompt": true, "steer": true, "queue": true, "withdraw": true, "stop_task": true, "abort": true, "dispose": true, "compact": true, "goal_set": true, "goal_read": true, "goal_clear": true, "configure": true}}}
}

// SessionCapabilities reports the native Codex control surface.
func (a CodexAdaptor) SessionCapabilities() SessionCapabilities {
	return SessionCapabilities{
		QueueDurable: true, Attribution: "attributed", Images: true,
		Controls: a.Capabilities, Compaction: &CompactionEvents{Started: "compaction_started", Ended: "compaction_ended"},
	}
}
func (a CodexAdaptor) Command(c Command) ([]byte, error) { return EncodeCommand(c) }
func (a CodexAdaptor) ParseProviderLine(b []byte) (Record, error) {
	return parseProviderLine(b, "codex.notification")
}

type AgyAdaptor struct{ BasicAdaptor }

func NewAgyAdaptor() AgyAdaptor {
	controls := map[string]bool{"resume": true, "cancel": true, "prompt": true, "steer": true, "queue": true, "withdraw": true, "stop_task": true, "abort": true, "dispose": true, "configure": true}
	return AgyAdaptor{BasicAdaptor{Runtime: "agy", Capabilities: controls}}
}

// SessionCapabilities reports Agy support and explicit provider refusals.
func (a AgyAdaptor) SessionCapabilities() SessionCapabilities {
	return SessionCapabilities{
		QueueDurable: true, Attribution: "opaque", Images: false,
		Controls: a.Capabilities,
		Refused:  map[string]string{"compact": "unsupported", "goal_set": "unsupported", "goal_read": "unsupported", "goal_clear": "unsupported"},
	}
}
func (a AgyAdaptor) Command(c Command) ([]byte, error) { return EncodeCommand(c) }
func (a AgyAdaptor) ParseProviderLine(b []byte) (Record, error) {
	return parseProviderLine(b, "agy.event")
}

func parseProviderLine(b []byte, defaultType string) (Record, error) {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(b, &object); err != nil || object == nil {
		return Record{}, errors.New("oar: provider line must be a JSON object")
	}
	r := Record{Kind: "frame", Type: defaultType, Native: json.RawMessage(append([]byte(nil), b...))}
	if v, ok := object["type"]; ok {
		_ = json.Unmarshal(v, &r.Type)
	}
	if v, ok := object["requestId"]; ok {
		_ = json.Unmarshal(v, &r.RequestID)
	}
	if v, ok := object["body"]; ok {
		r.Body = append([]byte(nil), v...)
	}
	return r, nil
}
