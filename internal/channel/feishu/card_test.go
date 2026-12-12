package feishu

import (
	"encoding/json/v2"

	"strings"
	"testing"

	"github.com/recally-io/dex/internal/channel"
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
