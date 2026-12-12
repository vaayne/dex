package feishu

import (
	"encoding/json/v2"
	"sort"

	"strings"
	"testing"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/channel/markdown"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/util"
)

func TestUserFeishuGetsDeterministicNativeCardElements(t *testing.T) {
	t.Parallel()
	// Given one reply with structural Markdown and a shared reference link.
	raw := "标题\n===\n\n**1. 归档**\n\n[guide]\n\n---\n\n    ```\n    indented\n\n[guide]: /guide\n  \"title\""
	b := new(Bot)
	// When render is repeated, then its frozen bytes and native elements are stable.
	parts := b.Parts(channel.Reply{Status: "done", Answer: raw})
	second := b.Parts(channel.Reply{Status: "done", Answer: raw})
	if len(parts) != 1 || len(second) != 1 || parts[0].Card != second[0].Card {
		t.Fatalf("card is not deterministic: %+v %+v", parts, second)
	}
	var card cardV2
	if err := json.Unmarshal([]byte(parts[0].Card), &card); err != nil {
		t.Fatal(err)
	}
	want := []cardElement{{"markdown", "# 标题"}, {"markdown", "### 1. 归档"}, {"markdown", "[guide]\n\n[guide]: /guide\n  \"title\""}, {"hr", ""}, {"markdown", "````\n```\nindented\n````"}}
	if card.Schema != "2.0" || !card.Config.UpdateMulti || card.Body.Direction != "vertical" || card.Body.VerticalSpacing != "8px" || len(card.Body.Elements) != len(want) {
		t.Fatalf("invalid structure: %+v", card)
	}
	for i, element := range want {
		if card.Body.Elements[i] != element {
			t.Errorf("element %d: got %+v; want %+v", i, card.Body.Elements[i], element)
		}
	}
	for _, source := range []string{"[only]: /definition", "[missing]\n\n" + strings.Repeat("[dup]: /same\n", 256) + "[missing]: /kept"} {
		parts := renderCards(source, false)
		if len(parts) != 1 || !strings.Contains(parts[0].Card, "/") {
			t.Fatalf("missing source target: %+v", parts)
		}
	}
}

func TestFeishuChecksEscapedRequestSizeAndElementBudget(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		source string
		fits   bool
	}{
		{strings.Repeat("中国", 4400), true},
		{strings.Repeat("中国", 4700), false},
		{"```json\n" + strings.Repeat("\"\\\n", 2100) + "```", true},
		{"```json\n" + strings.Repeat("\"\\\n", 3000) + "```", false},
		{strings.Repeat("段落\n\n", 151), true},
		{strings.Repeat("---\n\n", 151), false},
		{strings.Repeat("x", 64<<10+1), false},
	} {
		parts := renderCards(tc.source, false)
		card := parts[0].Card
		if (len(parts) == 1) != tc.fits {
			t.Fatalf("card fit=%v want %v for %d source bytes", len(parts) == 1, tc.fits, len(tc.source))
		}
		if card == "" {
			continue
		}
		var decoded cardV2
		if err := json.Unmarshal([]byte(card), &decoded); err != nil || len(decoded.Body.Elements) > 150 {
			t.Fatalf("card representation: %v, %d elements", err, len(decoded.Body.Elements))
		}
	}
}

func TestUserFeishuCardKeepsReferenceTargetAcrossNestedDefinitionsAndFences(t *testing.T) {
	t.Parallel()
	nested := "> [r]: https://first.example\n\n[查看][r]\n\n[r]: https://second.example"
	// Given a nested first definition or a reference in the component merged with an open fence.
	for _, tc := range []struct {
		raw, target string
		elements    int
	}{
		{nested, "https://first.example", 2},
		{"[ref]: /guide\n\n" + strings.Repeat("短段落\n\n", 149) + "[查看][ref]\n\n```\ncode", "/guide", 150},
	} {
		// When Dex renders the card, then the component still resolves the link.
		var card cardV2
		if err := json.Unmarshal([]byte(renderCards(tc.raw, false)[0].Card), &card); err != nil || len(card.Body.Elements) != tc.elements {
			t.Fatalf("card elements=%d, err=%v", len(card.Body.Elements), err)
		}
		parsed := markdown.Parse(card.Body.Elements[len(card.Body.Elements)-1].Content)
		found := false
		for _, b := range parsed.Blocks {
			if n, ok := b.Node.FirstChild().(*ast.Link); ok && string(n.Destination) == tc.target {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing link to %q in %q", tc.target, card.Body.Elements[len(card.Body.Elements)-1].Content)
		}
	}
}

func TestFeishuSetextHeadingKeepsLiteralClosingHash(t *testing.T) {
	t.Parallel()
	var card cardV2
	if err := json.Unmarshal([]byte(renderCards("命令行选项 #\n---", false)[0].Card), &card); err != nil {
		t.Fatal(err)
	}
	raw := card.Body.Elements[0].Content
	if raw != `## 命令行选项 \#` {
		t.Fatalf("closing hash became syntax: %q", raw)
	}
	parsed := markdown.Parse(raw)
	h, ok := parsed.Blocks[0].Node.(*ast.Heading)
	if !ok || h.Level != 2 || !strings.HasSuffix(string(util.UnescapePunctuations(h.Lines().Value(parsed.Source))), " #") {
		t.Fatalf("heading changed after reparse: %q", raw)
	}
}

func TestUserFeishuReceivesCompleteLongReply(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("界", 12000) + "终"
	parts := new(Bot).Parts(channel.Reply{Status: "done", Answer: raw})
	if len(parts) != 2 || parts[0].Text+parts[1].Text != raw || parts[0].Card == "" || parts[1].Card == "" {
		t.Fatalf("want two complete cards, got %d", len(parts))
	}
}

func TestUserFeishuGetsBoundedCardPartsWithCompleteTargets(t *testing.T) {
	t.Parallel()
	target := "https://example.test/" + strings.Repeat("z", 16<<10)
	raw := strings.Repeat("[标签][id] ", 1000) + "\n\n[id]: " + target
	parts := renderCards(raw, false)
	var visible strings.Builder
	for _, p := range parts {
		assertCardBudget(t, p)
		visible.WriteString(p.Text)
	}
	if strings.Count(visible.String(), "标签〔1〕") != 1000 || strings.Count(visible.String(), target) != 1 || visible.Len() > 2*len(raw) {
		t.Fatalf("missing or multiplied target: %d bytes", visible.Len())
	}
	for _, raw := range []string{
		strings.Repeat("---\n\n", 151),
		"```json\n" + strings.Repeat("\"\\\n", 7000) + "end\n```",
		"| header |\n| --- |\n" + strings.Repeat("| "+strings.Repeat("界", 100)+" |\n", 400),
		"# heading\n\n" + strings.Repeat("长", 24000),
		"<pre>\n" + strings.Repeat("line\n", 10000) + "end",
	} {
		parts = renderCards(raw, false)
		if len(parts) < 2 {
			t.Fatalf("expected multiple cards for %.20q", raw)
		}
		for _, p := range parts {
			assertCardBudget(t, p)
		}
		if strings.HasPrefix(raw, "# heading") && !strings.Contains(parts[0].Text, "长") {
			t.Fatal("heading detached from its long paragraph")
		}
	}
}

func assertCardBudget(t *testing.T, p channel.Part) {
	t.Helper()
	var card cardV2
	if err := json.Unmarshal([]byte(p.Card), &card); err != nil {
		t.Fatal(err)
	}
	if len(card.Body.Elements) == 0 || len(card.Body.Elements) > 150 || len(p.Card) > 28000 || requestSize("interactive", p.Card) > 29000 || requestSize("text", textContent(p.Text)) > 140000 || p.Text == "" {
		t.Fatalf("out-of-budget card (%d elements / %d bytes / %d fallback bytes)", len(card.Body.Elements), len(p.Card), len(p.Text))
	}
}

func TestUserFeishuExtremeWrappersAdvanceWithoutLosingBody(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		strings.Repeat("`", 29001) + "\n开头\n" + strings.Repeat("码", 10000) + "末尾\n" + strings.Repeat("`", 29001),
		"```" + strings.Repeat("lang", 10000) + "\n开头\n末尾\n```",
		"```\n开头\n```\u00a0\n" + strings.Repeat("码", 10000) + "末尾",
		strings.Repeat("> ", 200) + "开头\n" + strings.Repeat("> 引述\n", 9000) + "> 末尾",
		"| 开头" + strings.Repeat("宽", 9800) + " | second |\n| --- | --- |\n| 行 | 末尾 |",
		"| 开头 | second |\n| --- | --- |\n| " + strings.Repeat("行", 4000) + " | 内 |\n| " + strings.Repeat("宽", 11000) + " | 末尾 |",
	} {
		parts := renderCards(raw, false)
		var joined strings.Builder
		for _, p := range parts {
			assertCardBudget(t, p)
			joined.WriteString(p.Text)
		}
		if len(parts) > 20 || !strings.Contains(joined.String(), "开头") || !strings.Contains(joined.String(), "末尾") {
			t.Fatalf("wrapper handling did not preserve body: %d parts (%d bytes)", len(parts), len(raw))
		}
	}
}

func TestUserFeishuSparseWideTablesRemainVisibleRows(t *testing.T) {
	t.Parallel()
	for _, cols := range []int{30, 300} {
		raw := "|" + strings.Repeat("h|", cols) + "\n|" + strings.Repeat("-|", cols) + "\n" + strings.Repeat("|a|\n", 499) + "|末尾|"
		var text strings.Builder
		for _, p := range renderCards(raw, false) {
			assertCardBudget(t, p)
			text.WriteString(p.Text)
		}
		if text.String() != raw {
			t.Fatalf("sparse table damaged: %d columns", cols)
		}
	}
}

func TestUserFeishuTextFallbackPreservesOnlyThisCardsEffectiveTargets(t *testing.T) {
	t.Parallel()
	const known = "https://example.test/right"
	const image = "https://example.test/image"
	raw := "> [first]: " + known + "\n\n看 [甲][first] [乙][alias] 和 ![图][picture]\n\n" +
		strings.Repeat("长", 11000) + "\n\n另外 [末][different]\n\n" +
		"[first]: /wrong\n[alias]: " + known + "\n[picture]: " + image + "\n[different]: /only-last"
	parts := renderCards(raw, false)
	if len(parts) < 2 {
		t.Fatal("fixture did not produce independent cards")
	}
	for _, part := range parts {
		assertCardBudget(t, part)
	}
	first, last := parts[0].Text, parts[len(parts)-1].Text
	if !strings.Contains(first, "甲〔链接1〕 乙〔链接1〕") || !strings.Contains(first, "图〔链接2〕") || strings.Count(first, known) != 1 || strings.Count(first, image) != 1 || strings.Contains(first, "/wrong") || strings.Contains(first, "/only-last") {
		t.Fatalf("first card text has missing, duplicated or unrelated links: %.400q", first)
	}
	if strings.Contains(last, known) || strings.Contains(last, image) || !strings.Contains(last, "〔链接1〕/only-last") {
		t.Fatalf("last card text has missing or unrelated links: %.400q", last)
	}
}

func TestUserFeishuReadsTailHeadingsAndRulesWithFollowingText(t *testing.T) {
	t.Parallel()
	const heading = "## 第二节"
	for _, tc := range []struct {
		name   string
		rule   bool
		length int
	}{
		{"short paragraph", false, 50},
		{"rule before heading", true, 50},
		{"split paragraph", false, 12000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tail := heading
			if tc.rule {
				tail = "---\n\n" + tail
			}
			leadRunes := sort.Search(10000, func(n int) bool {
				e := []cardElement{{"markdown", strings.Repeat("甲", n)}}
				if tc.rule {
					e = append(e, cardElement{Tag: "hr"})
				}
				e = append(e, cardElement{"markdown", heading})
				return encodeCard(e, false) == ""
			}) - 1
			lead := strings.Repeat("甲", leadRunes)
			parts := renderCards(lead+"\n\n"+tail+"\n\n"+strings.Repeat("乙", tc.length), false)
			if len(parts) < 2 || parts[0].Text != lead || !strings.HasPrefix(parts[1].Text, tail+"\n\n乙") {
				t.Fatalf("tail must move from the first card and stay with its following paragraph (%d cards)", len(parts))
			}
			if tc.length == 50 && (len(parts) != 2 || parts[1].Text != tail+"\n\n"+strings.Repeat("乙", 50)) {
				t.Fatal("short paragraph did not fit in full with its tail heading")
			}
			got := 0
			for _, p := range parts {
				assertCardBudget(t, p)
				got += strings.Count(p.Text, "乙")
			}
			if got != tc.length {
				t.Fatalf("paragraph came through with %d of %d characters", got, tc.length)
			}
		})
	}
	for _, tc := range []struct {
		block string
		count int
	}{{"## 标题", 700}, {"---", 151}} {
		got := 0
		for _, p := range renderCards(strings.Repeat(tc.block+"\n\n", tc.count), false) {
			assertCardBudget(t, p)
			got += strings.Count(p.Text, tc.block)
		}
		if got != tc.count {
			t.Fatalf("%q blocks = %d, want %d", tc.block, got, tc.count)
		}
	}
}
