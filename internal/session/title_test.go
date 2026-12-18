package session

import "testing"

func TestTitleSkipsPayloadFirstMessages(t *testing.T) {
	for _, content := range []string{
		`{"Title":"Fix the build","Goal":"…"}`,
		`["run", "bun", "test"]`,
		"Dex Task: {\"Title\":\"Fix the build\"}",
		"```json\n{\"a\":1}\n```",
		`<tool_call>{"name":"bash"}</tool_call>`,
		`<invoke name="bash">cat file</invoke>`,
		"   \n\t  ",
	} {
		if got := title(content); got != "" {
			t.Errorf("title(%q) = %q, want empty so the position stays open", content, got)
		}
	}
}

func TestTitleKeepsReadableFirstMessages(t *testing.T) {
	cases := map[string]string{
		"Fix the build please":        "Fix the build please",
		"  spaced   out\n\tmessage ":  "spaced out message",
		"Dex Task: build the sidebar": "Dex Task: build the sidebar",
	}
	for content, want := range cases {
		if got := title(content); got != want {
			t.Errorf("title(%q) = %q, want %q", content, got, want)
		}
	}
}
