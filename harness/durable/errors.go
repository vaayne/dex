package durable

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

type StorageRequestError struct{ Message string }

func (e *StorageRequestError) Error() string { return e.Message }

type SessionFailedError struct{ Cause error }

func (e *SessionFailedError) Error() string { return "session failed: " + e.Cause.Error() }
func (e *SessionFailedError) Unwrap() error { return e.Cause }

type ReadOnlySessionError struct{}

func (*ReadOnlySessionError) Error() string { return "session is read-only" }

type ReadAfterWriteError struct{}

func (*ReadAfterWriteError) Error() string { return "table read after first table write" }

type ConversationBusyError struct{ ConversationID ConversationID }

func (e *ConversationBusyError) Error() string {
	return fmt.Sprintf("conversation %d is busy", e.ConversationID)
}
func NewConversationBusy(id ConversationID) *ConversationBusyError {
	return &ConversationBusyError{ConversationID: id}
}

type ConversationIdleError struct{ ConversationID ConversationID }

func (e *ConversationIdleError) Error() string {
	return fmt.Sprintf("conversation %d is idle", e.ConversationID)
}

func CheckIdentity(what, value string) error {
	if !utf8.ValidString(value) || strings.ContainsRune(value, 0) || ((what == "Request ID" || what == "Document key") && value == "") {
		return fmt.Errorf("invalid %s: %q", what, value)
	}
	return nil
}

const MaxID = 1<<53 - 1

func NewConversationIdle(id ConversationID) *ConversationIdleError {
	return &ConversationIdleError{ConversationID: id}
}

type Report struct {
	Kind  string
	Error error
}
