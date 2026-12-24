package session

import (
	"strconv"

	"github.com/vaayne/dex/internal/db"
	"github.com/vaayne/dex/internal/db/sqlc"
	"github.com/vaayne/dex/internal/engine"
)

// ToolInput applies channel policy to direct messages. It returns the source of
// the input, or "" for a channel message that the policy does not accept as the
// user. Without that policy only Web can supply a user input.
func ToolInput(r sqlc.Submission, userOrigin func(string) bool) string {
	if r.Source == db.SourceUser && r.Origin != "web" && (userOrigin == nil || !userOrigin(r.Origin)) {
		return ""
	}
	return r.Source
}

func (s *Service) ownerInput(r sqlc.Submission) bool {
	return ToolInput(r, s.UserOrigin) == db.SourceUser
}

// nativeKind maps a source to the input kind of the native execution store.
// That store keeps its own entry kinds, so the mapping stays at this boundary.
func nativeKind(source string) string {
	switch source {
	case db.SourceChild:
		return "session_result"
	case db.SourceWake:
		return "wake"
	case db.SourceTask:
		return "task_wake"
	case db.SourceReset:
		return "context_reset"
	}
	return "message"
}

// nativeOrigin is the merge key of the native follow-up queue. Inputs with
// one route can join one run. An input without a route uses its source, so an
// Automation run never joins a run of another producer.
func nativeOrigin(r sqlc.Submission) string {
	if r.SessionSenderID.Valid {
		return engine.IndependentRequestOrigin + strconv.FormatInt(r.SessionSenderID.Int64, 10) + ":" + r.ID
	}
	if r.Origin != "" {
		return r.Origin
	}
	return r.Source
}
