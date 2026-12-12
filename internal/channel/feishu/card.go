package feishu

import (
	"encoding/json/v2"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/recally-io/dex/internal/channel/markdown"
)

const feishuMaxCardElements = 150

type cardElement struct {
	Tag     string `json:"tag"`
	Content string `json:"content,omitempty"`
}
type cardConfig struct {
	UpdateMulti bool `json:"update_multi"`
}
type cardHeader struct {
	Template string      `json:"template"`
	Title    cardElement `json:"title"`
}
type cardBody struct {
	Direction       string        `json:"direction"`
	VerticalSpacing string        `json:"vertical_spacing"`
	Elements        []cardElement `json:"elements"`
}
type cardV2 struct {
	Schema string     `json:"schema"`
	Config cardConfig `json:"config"`
	Header cardHeader `json:"header"`
	Body   cardBody   `json:"body"`
}

func renderCard(text string, failed bool) string {
	if len(text) > 64<<10 {
		return ""
	}
	doc := markdown.Parse(text)
	var elements []cardElement
	if len(doc.Blocks) > 0 && !doc.HasUnresolvedRef && !doc.HasNestedRefDef {
		elements = cardElements(doc)
		if elements == nil {
			return ""
		} // Tables and rules cannot be merged to fit.
	}
	if len(elements) == 0 {
		elements = []cardElement{{Tag: "markdown", Content: markdown.NormalizeNewlines(text)}}
	}
	color := "blue"
	if failed {
		color = "red"
	}
	encoded, err := json.Marshal(cardV2{
		Schema: "2.0", Config: cardConfig{UpdateMulti: true},
		Header: cardHeader{Template: color, Title: cardElement{Tag: "plain_text", Content: "dex"}},
		Body:   cardBody{Direction: "vertical", VerticalSpacing: "8px", Elements: elements},
	})
	if err != nil || len(encoded) > 28000 {
		return ""
	}
	card := string(encoded)
	// Use the same shape and JSON codec as client.Send, including the second
	// layer of escaping for the content string and the longest routing fields.
	body, err := (sdkJSON{}).Serialize(&larkim.CreateMessageReqBody{
		ReceiveId: new(strings.Repeat("x", 128)), MsgType: new("interactive"), Content: &card, Uuid: new(strings.Repeat("x", 48)),
	})
	if err != nil || len(body) > 29000 {
		return ""
	}
	return card
}

func cardElements(doc *markdown.Document) []cardElement {
	blocks := doc.Blocks
	// Keep individual blocks where possible. Remove boundaries from the end
	// first, without joining a rule or table to its neighbors.
	boundary := make([]bool, len(blocks))
	excess := len(blocks) - feishuMaxCardElements
	mergeable := func(b markdown.Block) bool {
		return b.Kind != markdown.KindThematicBreak && b.Kind != markdown.KindTable && !b.NoFragmentPreview
	}
	for i := len(blocks) - 1; i > 0; i-- {
		if excess > 0 && mergeable(blocks[i]) && mergeable(blocks[i-1]) {
			excess--
			continue
		}
		boundary[i] = true
	}
	if excess > 0 {
		return nil
	}
	var out []cardElement
	var content []string
	var refs []markdown.RefUse
	flush := func() bool {
		if len(content) == 0 {
			return true
		}
		text, ok := markdown.AppendBlockRefs(strings.Join(content, "\n\n"), doc, refs, -1)
		if !ok {
			return false
		}
		out = append(out, cardElement{Tag: "markdown", Content: text})
		content, refs = content[:0], refs[:0]
		return true
	}
	for i, b := range blocks {
		if boundary[i] && !flush() {
			return []cardElement{}
		}
		if b.Kind == markdown.KindThematicBreak {
			out = append(out, cardElement{Tag: "hr"})
			continue
		}
		raw := b.CloseCodeFence()
		switch {
		case b.Promoted:
			raw = "### " + b.PromotedInner
		case b.SetextHeading:
			inner, _, _ := strings.CutLast(raw, "\n")
			inner = strings.ReplaceAll(strings.TrimSpace(inner), "\n", " ")
			before := strings.TrimRight(inner, "#")
			if len(before) < len(inner) && (before == "" || strings.HasSuffix(before, " ") || strings.HasSuffix(before, "\t")) {
				inner = before + `\` + inner[len(before):]
			}
			raw = strings.Repeat("#", b.HeadingLevel) + " " + inner
		case b.IndentedCode:
			code := string(b.Node.Lines().Value(doc.Source))
			fence := markdown.CodeFence(code, '`', 3)
			raw = fence + "\n" + strings.TrimSuffix(code, "\n") + "\n" + fence
		}
		content = append(content, raw)
		refs = append(refs, b.RefUses...)
	}
	if !flush() {
		return []cardElement{}
	}
	return out
}
