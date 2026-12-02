package telegram

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/recally-io/dex/internal/channel"
)

// Parts freezes all text as Rich Messages.
func (b *Bot) Parts(reply channel.Reply) []channel.Part {
	text := reply.Answer
	if reply.Status != "done" {
		text = "No answer: " + reply.Reason
	}
	if strings.TrimSpace(text) == "" {
		text = "(empty answer)"
	}
	return renderRich(text)
}

// NotificationWithArtifact selects the notice text and native file part without
// a running Bot. Telegram receives no upload for an empty snapshot.
func NotificationWithArtifact(text, url string, size int) (string, bool) {
	if size == 0 {
		return channel.ArtifactReference(text, url), false
	}
	return text, true
}

// peerID accepts only positive private Telegram destinations.
func peerID(key string) (int64, error) {
	remote, ok := strings.CutPrefix(key, channelPrefix)
	id, err := strconv.ParseInt(remote, 10, 64)
	if !ok || err != nil || id <= 0 || strconv.FormatInt(id, 10) != remote {
		return 0, fmt.Errorf("%w: invalid private Telegram peer", channel.ErrPermanent)
	}
	return id, nil
}
