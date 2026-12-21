package session_test

import (
	"strings"
	"testing"

	"github.com/vaayne/dex/oar/session"
)

func TestDispatchCommandUsesControlSemantics(t *testing.T) {
	s := session.Start("s-1")
	line, err := session.DispatchCommand(s, []byte(`{"action":"prompt","requestId":"r-1","input":"hello"}`))
	if err != nil || !strings.Contains(string(line), `"accepted":true`) {
		t.Fatalf("dispatch prompt = %s (%v)", line, err)
	}
	if _, err := session.DecodeCommand([]byte(`{}`)); err == nil {
		t.Fatal("invalid command accepted")
	}
	bad, err := session.DispatchCommand(s, []byte(`{"action":"mystery","requestId":"r-2"}`))
	if err != nil || !strings.Contains(string(bad), `"code":"unsupported"`) {
		t.Fatalf("unknown action = %s (%v)", bad, err)
	}
	unsupported := session.Unsupported("steer")
	if unsupported.Accepted || unsupported.Code != "unsupported" || unsupported.Reason == "" {
		t.Fatalf("unsupported = %+v", unsupported)
	}
}
