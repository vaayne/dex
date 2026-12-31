package channel

import (
	"math"
	"net/http"
	"strconv"
	"time"
)

// RichMessage is frozen Telegram rich HTML. Version 1 has no embedded media.
type RichMessage struct {
	Version int    `json:"version"`
	HTML    string `json:"html"`
}

// Part is one frozen platform payload. Text holds WeChat text or the Feishu
// plain-text fallback. Card holds a frozen Feishu card.
type Part struct {
	// SingleAttempt disables transport replay when the sender owns a durable claim.
	SingleAttempt bool         `json:"-"`
	Rich          *RichMessage `json:"rich,omitempty"`
	Buttons       []Button     `json:"buttons,omitempty"`
	Text          string       `json:"text,omitempty"`
	Card          string       `json:"card,omitempty"`
	File          *File        `json:"file,omitempty"`
}

// File identifies a temporary outbox snapshot, not an artifact entry.
// The JSON fields describe the snapshot. Body is transient and never stored
// as JSON: Manager loads it from the outbox before sending.
type File struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size"`
	Body     []byte `json:"-"`
}

// Receipt describes one confirmed platform message. WeChat does not return a message ID.
type Receipt struct {
	MessageID string
	Kind      string
}

// RemoteMessage is one recorded platform receipt.
type RemoteMessage struct {
	ID   string `json:"id"`
	Kind string `json:"kind,omitempty"`
}

// RetryError means the adapter has evidence that another attempt is safe.
// After is zero for a pre-send failure or a rejection without a deadline.
type RetryError struct {
	After time.Duration
	Err   error
}

func (e *RetryError) Error() string { return e.Err.Error() }
func (e *RetryError) Unwrap() error { return e.Err }

// Button is a Telegram action reference. The adapter signs it with the current bot token.
type Button struct {
	Text string `json:"text"`
	Data string `json:"data"`
}

// RetryAfter reads the HTTP delay in seconds or as a date. Invalid or expired values return zero.
func RetryAfter(header string) time.Duration {
	if seconds, err := strconv.ParseUint(header, 10, 64); err == nil {
		return time.Duration(min(seconds, math.MaxInt64/uint64(time.Second))) * time.Second
	}
	if at, err := http.ParseTime(header); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}
