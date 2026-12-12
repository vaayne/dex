package feishu

import (
	"encoding/json/v2"
	"slices"
	"strings"
	"unicode/utf8"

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
	type component struct {
		frags []markdown.Fragment
		elem  cardElement
	}
	var components []component
	var parts []channel.Part
	current := channel.Part{}
	flush := func() {
		if current.Card != "" {
			parts = append(parts, current)
		}
		current, components = channel.Part{}, components[:0]
	}
	protected := func(s markdown.Section, text string) string {
		if !s.Protected || s.Kind == markdown.KindCodeBlock {
			return text
		}
		// A bounded/sparse table or raw HTML is visible text, never new Markdown.
		fence := markdown.CodeFence(text, '~', 3)
		if alt := markdown.CodeFence(text, '`', 3); len(alt) < len(fence) {
			fence = alt
		}
		return fence + "\n" + strings.TrimSuffix(text, "\n") + "\n" + fence
	}
	mergeable := func(s markdown.Section) bool {
		return !s.Protected && s.Kind != markdown.KindThematicBreak && s.Kind != markdown.KindTable && s.Kind != markdown.KindHTMLBlock
	}
	encode := func(kept []component, extra *component) (channel.Part, bool) {
		elems := make([]cardElement, 0, len(kept)+1)
		var frags []markdown.Fragment
		for _, c := range kept {
			elems = append(elems, c.elem)
			frags = append(frags, c.frags...)
		}
		if extra != nil {
			elems = append(elems, extra.elem)
			frags = append(frags, extra.frags...)
		}
		card := encodeCard(elems, failed)
		if card == "" {
			return channel.Part{}, false
		}
		text := doc.PlainFallback(frags)
		if requestSize("text", textContent(text)) > 140000 {
			return channel.Part{}, false
		}
		return channel.Part{Text: text, Card: card}, true
	}
	splitTail := func() (prefix, tail []component) {
		for i, last := range slices.Backward(components) {
			n := len(last.frags)
			for n > 0 && last.frags[n-1].Section.KeepsWithNext() {
				n--
			}
			if n == 0 {
				continue
			}
			if n == len(last.frags) {
				return components[:i+1], components[i+1:]
			}
			// A card at the element limit can combine several fragments in
			// its final component. Separate that component at the same boundary.
			left, right := last.frags[:n:n], last.frags[n:]
			leftText, ok := doc.JoinedComponent(left, false)
			if !ok {
				return nil, nil
			}
			rightText, ok := doc.JoinedComponent(right, false)
			if !ok {
				return nil, nil
			}
			prefix = append(slices.Clone(components[:i]), component{left, cardElement{"markdown", leftText}})
			tail = append([]component{{right, cardElement{"markdown", rightText}}}, components[i+1:]...)
			return prefix, tail
		}
		return nil, nil
	}
	consume := func(sec markdown.Section) {
		for at := 0; at < len(sec.Body); {
			try := func(base []component, end int) (channel.Part, component, bool) {
				if end-at > 28000 {
					return channel.Part{}, component{}, false
				}
				f := markdown.Fragment{Section: sec, Start: at, End: end}
				c := component{frags: []markdown.Fragment{f}}
				raw, ok := doc.Component(sec, at, end, false)
				if !ok {
					return channel.Part{}, c, false
				}
				c.elem = cardElement{"markdown", protected(sec, raw)}
				if sec.Kind == markdown.KindThematicBreak {
					c.elem = cardElement{Tag: "hr"}
				}
				kept := base
				if len(base) == feishuMaxCardElements {
					last := base[len(base)-1]
					if !mergeable(sec) || !mergeable(last.frags[0].Section) {
						return channel.Part{}, c, false
					}
					c.frags = last.frags
					c.frags = append(c.frags, f)
					if text, ok := doc.JoinedComponent(c.frags, false); ok {
						c.elem.Content = text
					} else {
						return channel.Part{}, c, false
					}
					kept = kept[:len(kept)-1]
				}
				rendered, ok := encode(kept, &c)
				return rendered, c, ok
			}
			split := func(base []component) (int, channel.Part, component, bool) {
				end := doc.SectionEnd(sec, at, 28000, func(end int) bool { _, _, ok := try(base, end); return ok })
				if end == at {
					return at, channel.Part{}, component{}, false
				}
				rendered, c, ok := try(base, end)
				return end, rendered, c, ok
			}
			end := len(sec.Body)
			next, c, ok := try(components, end)
			if !ok && !sec.KeepsWithNext() {
				if prefix, base := splitTail(); len(prefix) > 0 && len(base) > 0 {
					end = len(sec.Body)
					next, c, ok = try(base, end)
					if !ok {
						end, next, c, ok = split(base)
					}
					if ok {
						if rendered, valid := encode(prefix, nil); valid {
							parts = append(parts, rendered)
							components = base
						} else {
							ok = false
						}
					}
				}
			}
			if !ok {
				if len(components) > 0 {
					last := components[len(components)-1]
					if !last.frags[len(last.frags)-1].Section.KeepsWithNext() && len(sec.Body)-at <= 28000 {
						if raw, ok := doc.Component(sec, at, len(sec.Body), false); ok && fits(protected(sec, raw)) {
							flush()
							continue
						}
					}
				}
				end, next, c, ok = split(components)
				if !ok {
					if len(components) > 0 {
						flush()
						continue
					}
					if !sec.Literal {
						sec, at = doc.LiteralRemainder(sec, at, visible), 0
						continue
					}
					// An unwrapped rune always fits an empty card and text fallback.
					_, width := utf8.DecodeRuneInString(sec.Body[at:])
					end = at + width
					text := sec.Body[at:end]
					c = component{frags: []markdown.Fragment{{Section: sec, Start: at, End: end}}, elem: cardElement{"markdown", text}}
					next = channel.Part{Text: text, Card: encodeCard([]cardElement{c.elem}, failed)}
				}
			}
			if len(components) == feishuMaxCardElements {
				components = components[:len(components)-1]
			}
			components = append(components, c)
			current, at = next, end
			if at < len(sec.Body) {
				flush()
			}
		}
	}
	for _, sec := range sections {
		consume(sec)
	}
	for _, entry := range visible.Entries() {
		consume(markdown.Section{Body: entry, Kind: markdown.KindParagraph, Protected: true, Literal: true})
	}
	flush()
	if len(parts) == 0 {
		return []channel.Part{{Text: "(empty answer)", Card: encodeCard([]cardElement{{"markdown", "(empty answer)"}}, failed)}}
	}
	return parts
}
