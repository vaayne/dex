// Package oar implements the provider-independent Open Agent Runtime wire contract.
package oar

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// Record is the durable oar-voyage/3 line record. Its native/body payloads keep
// the exact provider JSON so deferred contract fields still round trip.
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

// Command is the small JSON control envelope accepted by DispatchCommand.
type Command struct {
	Action    string `json:"action"`
	RequestID string `json:"requestId"`
	Input     any    `json:"input,omitempty"`
}

// Result is the legacy accepted/rejected summary returned by Command.
type Result struct {
	Accepted  bool   `json:"accepted"`
	Code      string `json:"code,omitempty"`
	Reason    string `json:"reason,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

func Unsupported(capability string) Result {
	return Result{Code: "unsupported", Reason: "OAR capability is unsupported: " + capability}
}

// Bytes converts a json.RawMessage to an Event producer helper without copying.
func rawCopy(b json.RawMessage) json.RawMessage {
	if b == nil {
		return nil
	}
	return append(json.RawMessage(nil), b...)
}

var _ = time.Now
