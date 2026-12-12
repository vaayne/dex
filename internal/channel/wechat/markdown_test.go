package wechat

import (
	"slices"
	"strings"

	"github.com/recally-io/dex/internal/channel/markdown"
	"github.com/yuin/goldmark/ast"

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

func TestUserWeChatKeepsReferenceTargetsAfterFiltering(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in      string
		targets []string
		wanted  string
	}{
		{"[r]: https://first.example\n\n> [r]: https://second.example\n\n[查看][r]", []string{"https://first.example"}, "> [r]: https://second.example"},
		{"看[指南][恢复_说明_]。\n\n[恢复_说明_]: https://example.com/recover", []string{"https://example.com/recover"}, "[指南][恢复_说明_]"},
		{"*[恢复_说明_][]*、[恢复_说明_]、![图][恢复_说明_]，以及 *中文*。\n\n[恢复_说明_]: /guide", []string{"/guide", "/guide", "/guide"}, "[恢复_说明_][]、"},
		{"[ref]: /guide\n\n[查看][ref]\n\n```\ncode", []string{"/guide"}, "```\ncode\n```\n\n[ref]: /guide"},
	} {
		// Given known references, when WeChat applies its markup rules, then the targets are unchanged.
		got, ok := layoutMarkdown(tc.in)
		if !ok || !strings.Contains(got, tc.wanted) || strings.Contains(got, "*中文*") {
			t.Fatalf("bad layout: %q", got)
		}
		doc := markdown.Parse(got)
		var targets []string
		_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
			if entering {
				switch n := n.(type) {
				case *ast.Link:
					targets = append(targets, string(n.Destination))
				case *ast.Image:
					targets = append(targets, string(n.Destination))
				}
			}
			return ast.WalkContinue, nil
		})
		if !slices.Equal(targets, tc.targets) {
			t.Fatalf("targets %v, want %v in %q", targets, tc.targets, got)
		}
	}
}
