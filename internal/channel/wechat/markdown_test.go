package wechat

import (
	"slices"
	"strings"
	"unicode/utf8"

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

func TestUserWeChatKeepsTargetsAndFormattingAcrossParts(t *testing.T) {
	t.Parallel()
	target := "https://example.test/" + strings.Repeat("z", 16<<10)
	input := strings.Repeat("[可见标签][恢复_说明_] ", 1000) + "\n\n[恢复_说明_]: " + target
	parts := layoutMarkdown(input)
	joined := strings.Join(parts, "")
	if strings.Count(joined, "可见标签〔1〕") != 1000 || strings.Count(joined, target) != 1 || len(joined) > 2*len(input) {
		t.Fatalf("large repeated reference missing or multiplied: %d parts / %d bytes", len(parts), len(joined))
	}
	for _, p := range parts {
		if n := utf8.RuneCountInString(p); n == 0 || n > 2000 {
			t.Fatalf("invalid part size %d", n)
		}
	}
	for _, raw := range []string{
		strings.Repeat("![图][恢复_说明_] 段落填充。\n\n", 300) + "[恢复_说明_]: /guide",
		"> [恢复_说明_]: /first\n\n" + strings.Repeat("正文。", 2100) + "\n\n![图][恢复_说明_]\n\n[恢复_说明_]: /second",
	} {
		parts = layoutMarkdown(raw)
		if len(parts) < 2 {
			t.Fatalf("expected multiple parts, got %d", len(parts))
		}
		last := parts[len(parts)-1]
		if strings.Contains(raw, "/first") {
			if !strings.Contains(last, "图 (/first)") || strings.Contains(last, "/second") {
				t.Fatalf("conflicting image lost its first target: %q", last)
			}
		} else {
			for _, p := range parts {
				if strings.Count(p, "[恢复_说明_]: /guide") != 1 || len(markdown.EffectiveLinkTargets(p)) == 0 {
					t.Fatalf("missing or duplicate used definition: %q", p)
				}
			}
		}
	}
}

func TestUserWeChatKeepsBareURLWholeAtPartBoundary(t *testing.T) {
	t.Parallel()
	url := "https://example.com/v1." + strings.Repeat("x", 32)
	prefix := "*中文* `" + url + "` "
	filtered := strings.TrimPrefix(strings.Replace(prefix, "中文*", "中文", 1), "*")
	for _, lead := range []string{strings.Repeat("甲", 1975) + " ", prefix + strings.Repeat("甲", 1975-utf8.RuneCountInString(filtered)) + " "} {

		read := func(source string) []string {
			doc := markdown.Parse(source)
			var targets []string
			_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
				if link, ok := n.(*ast.AutoLink); entering && ok {
					targets = append(targets, string(link.URL(doc.Source)))
				}
				return ast.WalkContinue, nil
			})
			return targets
		}
		input := lead + url
		want := read(input)
		if !slices.Equal(want, []string{url}) {
			t.Fatalf("original AutoLink targets = %q", want)
		}
		parts := layoutMarkdown(input)
		var got []string
		for _, part := range parts {
			if n := utf8.RuneCountInString(part); n == 0 || n > 2000 {
				t.Fatalf("part has %d runes", n)
			}
			got = append(got, read(part)...)
		}
		if !slices.Equal(got, want) {
			t.Errorf("sent AutoLink targets = %q, want %q", got, want)
		}
		wantText := strings.Replace(input, "*中文*", "中文", 1)
		if len(parts) != 2 || strings.Join(parts, "") != wantText {
			t.Errorf("body changed or lost order: %d parts", len(parts))
		}
	}
}

func TestUserWeChatKeepsQuotedCodeLiteralInEveryPart(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1988, 1964} {
		code := strings.Repeat("甲", n) + "\n![keep](/code)"
		input := "> ```txt\n> " + strings.ReplaceAll(code, "\n", "\n> ") + "\n> ```\n\n正文尾部"
		if n == 1964 {
			input = "# 操作示例\n\n" + input
		}
		parts := layoutMarkdown(input)
		var seen strings.Builder
		var finalText string
		for _, part := range parts {
			if n := utf8.RuneCountInString(part); n == 0 || n > 2000 {
				t.Fatalf("part has %d runes", n)
			}
			doc := markdown.Parse(part)
			_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
				if !entering {
					return ast.WalkContinue, nil
				}
				switch n := n.(type) {
				case *ast.FencedCodeBlock:
					if n.Parent().Kind() != ast.KindBlockquote {
						t.Error("code lost its quote")
					}
					seen.Write(n.Lines().Value(doc.Source))
				case *ast.Image:
					t.Errorf("code became image %q", n.Destination)
				}
				return ast.WalkContinue, nil
			})
			if last := doc.AST.LastChild(); last != nil && last.Kind() == ast.KindParagraph {
				finalText = string(last.Lines().Value(doc.Source))
			}
		}
		if len(parts) != 2 || strings.TrimSuffix(seen.String(), "\n") != code || finalText != "正文尾部" {
			t.Errorf("quote/body changed or lost order: %d parts, %d code runes, tail %q", len(parts), utf8.RuneCountInString(seen.String()), finalText)
		}
	}
}
