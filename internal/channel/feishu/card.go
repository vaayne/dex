package feishu

import (
	"encoding/json/v2"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"
	"github.com/recally-io/dex/internal/channel"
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

func encodeCard(elements []cardElement, failed bool) string {
	if len(elements) > feishuMaxCardElements {
		return ""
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
	if requestSize("interactive", card) > 29000 {
		return ""
	}
	return card
}

func requestSize(kind, content string) int {
	body, err := (sdkJSON{}).Serialize(&larkim.CreateMessageReqBody{
		ReceiveId: new(strings.Repeat("x", 128)), MsgType: &kind, Content: &content, Uuid: new(strings.Repeat("x", 48)),
	})
	if err != nil {
		return int(^uint(0) >> 1)
	}
	return len(body)
}

// renderCards uses the same final card and text request encoding as Send.
func renderCards(input string, failed bool) []channel.Part {
	doc := markdown.Parse(strings.ToValidUTF8(input, "�"))
	fits := func(raw string) bool {
		return len(raw) <= 28000 && encodeCard([]cardElement{{"markdown", raw}}, failed) != "" && requestSize("text", textContent(raw)) <= 140000
	}
	visible := doc.VisibleLinks()
	sections := doc.Sections(markdown.SectionOptions{Fits: fits, Fallbacks: visible})
	parts := doc.Pack(sections, visible, 28000, func(frags []markdown.Fragment) (channel.Part, bool) {
		elems := make([]cardElement, 0, min(len(frags), feishuMaxCardElements))
		for i, f := range frags {
			s := f.Section
			if s.Kind == markdown.KindThematicBreak {
				elems = append(elems, cardElement{Tag: "hr"})
				continue
			}
			group := frags[i : i+1]
			merge := i == feishuMaxCardElements-1 && len(frags) > feishuMaxCardElements
			if merge {
				group = frags[i:]
				for _, member := range group {
					s := member.Section
					if s.Protected || s.Kind == markdown.KindThematicBreak || s.Kind == markdown.KindTable || s.Kind == markdown.KindHTMLBlock {
						return channel.Part{}, false
					}
				}
			}
			text, ok := doc.JoinedComponent(group, false)
			if !ok {
				return channel.Part{}, false
			}
			if s.Protected && !s.Literal && s.Kind != markdown.KindCodeBlock {
				fence := markdown.CodeFence(text, '~', 3)
				if alt := markdown.CodeFence(text, '`', 3); len(alt) < len(fence) {
					fence = alt
				}
				text = fence + "\n" + strings.TrimSuffix(text, "\n") + "\n" + fence
			}
			elems = append(elems, cardElement{"markdown", text})
			if merge {
				break
			}
		}
		card := encodeCard(elems, failed)
		if card == "" || len(elems) > feishuMaxCardElements {
			return channel.Part{}, false
		}
		text := doc.PlainFallback(frags)
		return channel.Part{Text: text, Card: card}, requestSize("text", textContent(text)) <= 140000
	})
	if len(parts) == 0 {
		return []channel.Part{{Text: "(empty answer)", Card: encodeCard([]cardElement{{"markdown", "(empty answer)"}}, failed)}}
	}
	return parts
}
