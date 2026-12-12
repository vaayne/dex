package app_test

import (
	"encoding/json/v2"
	"encoding/xml"
	"slices"
	"strings"
	"testing"

	"github.com/recally-io/dex/internal/channel"
	"github.com/recally-io/dex/internal/channel/feishu"
	"github.com/recally-io/dex/internal/channel/markdown"
	"github.com/recally-io/dex/internal/channel/telegram"
	"github.com/recally-io/dex/internal/channel/wechat"
	"github.com/yuin/goldmark/ast"
)

func TestUserChannelReceivesReferencesAcrossParts(t *testing.T) {
	t.Parallel()
	late := "[恢复说明][guide]\n\n"
	def := "\n\n[guide]: https://example.com/old"
	tail := strings.Repeat("正文。", 32<<10)
	cut := late + strings.Repeat("x", 65536-len(late)-len(def)) + def + "-and-correct\n\n" + tail
	nested := "[外链 [内链][r]](https://outer.example)\n\n" + tail + "\n\n[r]: https://inner.example"
	for name, bot := range map[string]channel.Bot{"telegram": new(telegram.Bot), "feishu": new(feishu.Bot), "wechat": new(wechat.Bot)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cases := map[string]string{"definition at cutoff": cut, "nested link": nested}
			switch name {
			case "feishu":
				lead := "[r]: /guide\n\n" + strings.Repeat("短段落\n\n", 149) + "[查看][r]\n\n"
				cases["false fence"] = lead + "```\ncode\n```\u00a0"
				cases["unclosed pre"] = lead + "<pre>\ncode"
			case "wechat":
				cases["indented code"] = "[r]: /guide\n\n> [unused]: /local\n\n[查看][r]\n\n    ![keep](code)"
			}
			for label, raw := range cases {
				t.Run(label, func(t *testing.T) {
					var got []string
					var literal bool
					for _, part := range bot.Parts(channel.Reply{Status: "done", Answer: raw}) {
						switch name {
						case "telegram":
							var root struct {
								Anchors []struct {
									Href string `xml:"href,attr"`
								} `xml:"p>a"`
							}
							if err := xml.Unmarshal([]byte("<root>"+part.Rich.HTML+"</root>"), &root); err != nil {
								t.Fatal(err)
							}
							for _, a := range root.Anchors {
								got = append(got, a.Href)
							}
						case "feishu":
							var card struct {
								Body struct {
									Elements []struct {
										Content string `json:"content"`
									} `json:"elements"`
								} `json:"body"`
							}
							if err := json.Unmarshal([]byte(part.Card), &card); err != nil {
								t.Fatal(err)
							}
							for _, e := range card.Body.Elements {
								got = append(got, channelLinkTargets(e.Content)...)
								literal = literal || strings.Contains(e.Content, "code")
							}
						case "wechat":
							got = append(got, channelLinkTargets(part.Text)...)
							for _, block := range markdown.Parse(part.Text).Blocks {
								literal = literal || block.IndentedCode && strings.Contains(block.Raw, "![keep](code)")
							}
						}
					}
					want := channelLinkTargets(raw)
					if len(want) == 0 || !slices.Equal(got, want) || (label != "definition at cutoff" && label != "nested link" && !literal) {
						t.Errorf("targets=%q, want %q; literal code=%v", got, want, literal)
					}
				})
			}
		})
	}
}

func channelLinkTargets(raw string) []string {
	doc := markdown.Parse(raw)
	var targets []string
	_ = ast.Walk(doc.AST, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if enter {
			switch n := n.(type) {
			case *ast.Link:
				targets = append(targets, string(n.Destination))
			case *ast.Image:
				targets = append(targets, string(n.Destination))
			case *ast.AutoLink:
				targets = append(targets, string(n.URL(doc.Source)))
			}
		}
		return ast.WalkContinue, nil
	})
	return targets
}
