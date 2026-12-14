package session

import (
	"context"
	"errors"
	"strings"

	"github.com/recally-io/dex/internal/dream"
	"github.com/recally-io/dex/internal/engine"
)

// ToolReadDreamMessage reads a page of one record included in the active dream.
func (s *Service) ToolReadDreamMessage(ctx context.Context, caller engine.TaskContext, args DreamMessageRequest) (DreamMessagePage, error) {
	denied := errors.New("memory source is unavailable")
	if args.Offset < 0 || (args.Field != "user" && args.Field != "answer") {
		return DreamMessagePage{}, denied
	}
	conv, source, err := liveToolSource(ctx, s.q, caller)
	if err != nil || !strings.HasPrefix(conv.ChannelKey, dream.Channel) || !dream.ContainsMessage(source.Content, args.MessageID) {
		return DreamMessagePage{}, denied
	}
	message, err := s.q.GetSubmission(ctx, args.MessageID)
	if err != nil || nativeKind(message.Source) != "message" || message.Status == "pending" {
		return DreamMessagePage{}, denied
	}
	owner, err := s.q.GetSession(ctx, message.SessionID)
	if err != nil || owner.BotID != caller.BotID || strings.HasPrefix(owner.ChannelKey, dream.Channel) || owner.IsChild != 0 {
		return DreamMessagePage{}, denied
	}
	text := message.Content
	if args.Field == "answer" {
		text = message.Answer.String
	}
	runes := []rune(text)
	if args.Offset > len(runes) {
		return DreamMessagePage{}, denied
	}
	end := min(args.Offset+4000, len(runes))
	return DreamMessagePage{Text: string(runes[args.Offset:end]), NextOffset: end, HasMore: end < len(runes)}, nil
}
