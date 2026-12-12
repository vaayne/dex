package wechat

import (
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/channel"
)

func TestUserWeChatReadsSpacedBlocksWithOriginalCode(t *testing.T) {
	t.Parallel()
	// Given a reply with a standalone section, a reference, and three code styles.
	code := []string{"    ###### keep\n    ![keep](code)", "~~~~md\n~~~\n##### code\n![keep](code)\n~~~~", "````md\n```\n###### preserve\n````"}
	raw := "[guide]: /path\n\n**1. 章节**\n\n查看 [guide]。\n\n![drop](https://example.test/image)\n\n" + strings.Join(code, "\n\n")
	// When the answer is rendered, each code block and the one definition survive.
	parts := new(Bot).Parts(channel.Reply{Status: "done", Answer: raw})
	want := "### 1. 章节\n\n查看 [guide]。\n\n" + strings.Join(code, "\n\n") + "\n\n[guide]: /path"
	if len(parts) != 1 || parts[0].Text != want {
		t.Fatalf("want %q; got %+v", want, parts)
	}
	for _, n := range []int{2000, 2001} {
		parts := new(Bot).Parts(channel.Reply{Status: "done", Answer: strings.Repeat("😀", n)})
		if (len(parts) == 1) != (n == 2000) {
			t.Fatalf("capacity at %d runes: %d parts", n, len(parts))
		}
	}
}
