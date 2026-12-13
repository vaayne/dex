package session

import (
	"strings"

	"github.com/recally-io/dex/internal/db/sqlc"
)

const (
	// ProducerUser identifies direct human messages from Web or a paired channel.
	ProducerUser = "user"
	// ProducerSubSession identifies child delegations and child-to-parent results/reports.
	ProducerSubSession = "sub_session"
	// ProducerScheduler identifies Automations, dreams, Monitor wake-ups, and Process wake-ups.
	ProducerScheduler = "scheduler"
)

// inboxIdentity splits a submission origin into its producer identity and
// optional direct-channel reply address. Non-user inputs carry no direct
// channel reply address.
func inboxIdentity(origin string) (producer, replyChannel, replyPeer string) {
	switch origin {
	case "task":
		return ProducerSubSession, "", ""
	case "automation", "dream":
		return ProducerScheduler, "", ""
	case "", "web":
		return ProducerUser, "", ""
	default:
		if ch, peer, ok := strings.Cut(origin, ":"); ok && ch != "" && peer != "" {
			return ProducerUser, ch, peer
		}
		return ProducerUser, "", ""
	}
}

// InputSource classifies a durable receipt, independently of its destination.
// Origin is a route, not proof of who sent an input: wakes can inherit web.
type InputSource uint8

const (
	OtherInput InputSource = iota
	UserInput
	ChildInput
	AutomationInputSource
	TaskInput
	WakeInput
)

func SourceOf(r sqlc.Submission) InputSource {
	switch r.Kind {
	case "task_wake":
		return TaskInput
	case "wake":
		return WakeInput
	case "session_result":
		if r.Producer == ProducerSubSession {
			return ChildInput
		}
	case "message":
		switch r.Producer {
		case ProducerSubSession:
			if r.ParentRequestID.Valid {
				return ChildInput
			}
		case ProducerScheduler:
			if r.Origin == "automation" {
				return AutomationInputSource
			}
		case ProducerUser:
			if !r.ParentRequestID.Valid && (r.Origin == "web" || isChannelOrigin(r.Origin)) {
				return UserInput
			}
		}
	}
	return OtherInput
}

// UserMessage requires both a direct human receipt and a recognized user route.
// With no channel policy only Web is a trusted route.
func UserMessage(r sqlc.Submission, userOrigin func(string) bool) bool {
	return SourceOf(r) == UserInput && (r.Origin == "web" || userOrigin != nil && userOrigin(r.Origin))
}

func (s *Service) ownerInput(r sqlc.Submission) bool {
	return SourceOf(r) == UserInput && s.ownerOrigin(r.Origin)
}
