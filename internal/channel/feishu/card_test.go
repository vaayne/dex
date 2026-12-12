package feishu

import (
	"encoding/json/v2"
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
		if err := json.Unmarshal([]byte(renderCard(source, false)), &card); err != nil || len(card.Body.Elements) != 1 || card.Body.Elements[0].Content != source {
			t.Fatalf("whole-source fallback failed: %v", err)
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
		card := renderCard(tc.source, false)
		if (card != "") != tc.fits {
			t.Fatalf("card fit=%v want %v for %d source bytes", card != "", tc.fits, len(tc.source))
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
		{nested, "https://first.example", 1},
		{"[ref]: /guide\n\n" + strings.Repeat("短段落\n\n", 149) + "[查看][ref]\n\n```\ncode", "/guide", 150},
	} {
		// When Dex renders the card, then the component still resolves the link.
		var card cardV2
		if err := json.Unmarshal([]byte(renderCard(tc.raw, false)), &card); err != nil || len(card.Body.Elements) != tc.elements {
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
	if err := json.Unmarshal([]byte(renderCard("命令行选项 #\n---", false)), &card); err != nil {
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
