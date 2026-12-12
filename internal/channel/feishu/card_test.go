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
