package bridge

import (
	"net/http"
	"strings"
	"testing"
)

func TestUserCannotOpenLegacyDesktopSocket(t *testing.T) {
	b := New(http.NotFoundHandler())
	var event string
	b.HandleMessage(t.Context(), `{"op":"desktopOpen","id":"legacy","url":"/api/settings/runners/local/desktop/ws"}`, false, func(_ string, payload any) { event, _ = payload.(string) })
	if !strings.Contains(event, `"desktopOpen","legacy","Use TailRemote"`) {
		t.Fatal("expected the local bridge to refuse the legacy desktop socket")
	}
}
