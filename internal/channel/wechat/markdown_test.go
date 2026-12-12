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
		parts := layoutMarkdown(tc.in)
		got := strings.Join(parts, "\n\n")
		if len(parts) != 1 || !strings.Contains(got, tc.wanted) || strings.Contains(got, "*中文*") {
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

func TestUserWeChatReceivesCompleteLongReply(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("界", 2000) + "终"
	parts := new(Bot).Parts(channel.Reply{Status: "done", Answer: raw})
	if len(parts) != 2 || parts[0].Text+parts[1].Text != raw {
		t.Fatalf("want two complete parts, got %d", len(parts))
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

func TestUserWeChatExtremeWrappersAdvanceWithoutLosingBody(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		strings.Repeat("`", 10001) + "\n开头\n" + strings.Repeat("码", 3000) + "末尾\n" + strings.Repeat("`", 10001),
		"```" + strings.Repeat("lang", 1100) + "\n开头\n末尾\n```",
		"```\n开头\n```\u00a0\n" + strings.Repeat("码", 3000) + "末尾",
		strings.Repeat("> ", 200) + "开头\n" + strings.Repeat("> 引述\n", 3000) + "> 末尾",
		"| 开头" + strings.Repeat("宽", 2300) + " | second |\n| --- | --- |\n| 行 | 末尾 |",
		"| 开头 | second |\n| --- | --- |\n| " + strings.Repeat("行", 1500) + " | 内 |\n| " + strings.Repeat("宽", 2800) + " | 末尾 |",
	} {
		parts := layoutMarkdown(raw)
		for _, text := range parts {
			if n := utf8.RuneCountInString(text); n == 0 || n > 2000 {
				t.Fatalf("part has %d runes", n)
			}
		}
		if len(parts) > 18 || !strings.Contains(strings.Join(parts, ""), "开头") || !strings.Contains(strings.Join(parts, ""), "末尾") {
			t.Fatalf("wrapper handling did not preserve body: %d parts (%d bytes)", len(parts), len(raw))
		}
	}
}

func TestUserWeChatSparseWideTablesRemainVisibleRows(t *testing.T) {
	t.Parallel()
	for _, cols := range []int{30, 300} {
		raw := "|" + strings.Repeat("h|", cols) + "\n|" + strings.Repeat("-|", cols) + "\n" + strings.Repeat("|a|\n", 499) + "|末尾|"
		parts := layoutMarkdown(raw)
		for _, p := range parts {
			if utf8.RuneCountInString(p) > 2000 {
				t.Fatal("over-budget sparse table part")
			}
		}
		if strings.Join(parts, "") != raw {
			t.Fatalf("sparse table damaged: %d columns", cols)
		}
	}
}

func TestUserWeChatRetainsEscapedLinkAndTitleAfterFiltering(t *testing.T) {
	t.Parallel()
	raw := `看 [指南][恢复_说明_] 和 [行内](<https://example.test/路径_中文_> 'inline title')。

[恢复_说明_]: <https://example.test/guide_(v1)> "标题带 \"引号\""`
	parts := layoutMarkdown(raw)
	if len(parts) != 1 {
		t.Fatalf("unexpected parts: %d", len(parts))
	}
	before, after := markdown.EffectiveLinkTargets(raw), markdown.EffectiveLinkTargets(parts[0])
	if len(before) != 2 || len(after) != 2 || *before[0].Target != *after[0].Target || *before[1].Target != *after[1].Target {
		t.Fatalf("targets changed after filtering: %q", parts[0])
	}
}

func TestUserWeChatNeverReparsesSparseTableSlicesBesideReferences(t *testing.T) {
	t.Parallel()
	table := "|" + strings.Repeat("h|", 30) + "\n|" + strings.Repeat("-|", 30) + "\n" + strings.Repeat("|a|\n", 499) + "|末尾|"
	parts := layoutMarkdown("[前引][ref]\n\n" + table + "\n\n[后引][ref]\n\n[ref]: /guide")
	var rows int
	var alongside bool
	for _, part := range parts {
		if utf8.RuneCountInString(part) > wechatTextRunes {
			t.Fatal("over-budget WeChat part")
		}
		rows += strings.Count(part, "|a|")
		if strings.Contains(part, "|a|") && strings.Contains(part, "[ref]: /guide") {
			alongside = true
			if !strings.Contains(part, "~~~\n|") {
				t.Fatal("table slice was not protected for reference validation")
			}
			links := markdown.EffectiveLinkTargets(part)
			if len(links) != 1 || links[0].Target.Destination != "/guide" {
				t.Fatal("reference target changed beside literal table")
			}
		}
	}
	if !alongside || rows != 499 {
		t.Fatalf("fixture did not preserve all rows beside a reference: %d (%v)", rows, alongside)
	}
}

func TestUserWeChatReadsTailHeadingsAndRulesWithFollowingText(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, tail string
		length     int
	}{
		{"short paragraph", "## 第二节", 50},
		{"rule before heading", "---\n\n## 第二节", 50},
		{"split paragraph", "## 第二节", 2200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			lead := strings.Repeat("甲", 2000-2-utf8.RuneCountInString(tc.tail))
			parts := layoutMarkdown(lead + "\n\n" + tc.tail + "\n\n" + strings.Repeat("乙", tc.length))
			if len(parts) < 2 || parts[0] != lead || !strings.HasPrefix(parts[1], tc.tail+"\n\n乙") {
				t.Fatalf("tail must move from the first part and stay with its following paragraph (%d parts)", len(parts))
			}
			if tc.length == 50 && (len(parts) != 2 || parts[1] != tc.tail+"\n\n"+strings.Repeat("乙", 50)) {
				t.Fatal("short paragraph did not fit in full with its tail heading")
			}
			if strings.Count(strings.Join(parts, ""), "乙") != tc.length {
				t.Fatal("paragraph content changed")
			}
			for _, p := range parts {
				if utf8.RuneCountInString(p) > 2000 {
					t.Fatal("part exceeds 2,000 runes")
				}
			}
		})
	}
	for _, tc := range []struct {
		block string
		count int
	}{{"## 标题", 500}, {"---", 151}} {
		parts := layoutMarkdown(strings.Repeat(tc.block+"\n\n", tc.count))
		if got := strings.Count(strings.Join(parts, "\n"), tc.block); got != tc.count {
			t.Fatalf("%q blocks = %d, want %d", tc.block, got, tc.count)
		}
	}
}

func TestUserWeChatKeepsBareURLWholeAtPartBoundary(t *testing.T) {
	t.Parallel()
	lead := strings.Repeat("甲", 1975) + " "
	url := "https://example.com/v1." + strings.Repeat("x", 32)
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
	if len(parts) != 2 || strings.Join(parts, "") != input {
		t.Errorf("body changed or lost order: %d parts", len(parts))
	}
}

func TestUserWeChatKeepsQuotedCodeLiteralInEveryPart(t *testing.T) {
	t.Parallel()
	code := strings.Repeat("甲", 1988) + "\n![keep](/code)"
	input := "> ```txt\n> " + strings.ReplaceAll(code, "\n", "\n> ") + "\n> ```\n\n正文尾部"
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
