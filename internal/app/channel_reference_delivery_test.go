package app_test

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/recally-io/dex/internal/channel/markdown"
	"github.com/recally-io/dex/internal/db/sqlc"
	"github.com/recally-io/dex/internal/notify"
	"github.com/yuin/goldmark/ast"
)

func TestUserChannelExcerptNeverSendsAnUnconfirmedReference(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel and a settled answer whose definition is outside the scan window.
			dir := t.TempDir()
			var d *dex
			var next func() string
			var peer string
			switch platform {
			case "telegram":
				f := newFakeTelegram(t)
				d = startTelegram(t, f, dir, 42)
				f.message(1, 42, 42, "establish route")
				next = func() string { return f.next(t).RichHTML }
				peer = "telegram:42"
			case "feishu":
				f := newFakeFeishu(t)
				d = startFeishu(t, f, dir)
				pairFeishu(t, d, f)
				f.mu.Lock()
				cursor := len(f.messages)
				f.mu.Unlock()
				f.text(t, "reference-fixture", "owner", "p2p", "establish route")
				next = func() string {
					var got string
					eventually(t, "Feishu card", func() (bool, any) {
						f.mu.Lock()
						defer f.mu.Unlock()
						if cursor >= len(f.messages) {
							return false, cursor
						}
						got = f.messages[cursor]
						cursor++
						return true, cursor
					})
					return got
				}
				peer = "feishu:owner"
			case "wechat":
				f := newFakeWechat(t)
				d = startWechat(t, f, dir)
				connectWechat(t, d)
				f.batch("reference-fixture", wxText(1, "owner", "establish route"))
				next = func() string { return wxSentText(f.next(t)) }
				peer = "wechat:owner"
			}
			next()
			conn := controlWriteDB(t, dir)
			var route string
			if err := conn.QueryRowContext(t.Context(), "SELECT channel_context FROM outbox_messages WHERE kind='reply' AND peer=?", peer).Scan(&route); err != nil {
				t.Fatal(err)
			}
			session := d.mainSession(t)
			deliver := func(id, body string) string {
				t.Helper()
				tx, err := conn.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = tx.Rollback() }()
				_, err = notify.EnqueueInTx(t.Context(), sqlc.New(tx), notify.Message{ID: id, EventID: id, BotID: "default", SessionID: session, Kind: "proactive", Peer: peer, ChannelContext: route, Body: body, Now: time.Now()})
				if err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
				got := next()
				eventually(t, "one confirmed durable delivery", func() (bool, any) {
					n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id=? AND status='sent'", id)
					return n == 1, n
				})
				return got
			}
			long := strings.Repeat("正文。", 32<<10)
			// When Dex delivers the excerpt, the unresolved reference is not sent in either preview stage.
			for i, prefix := range []string{"[恢复说明][guide]\n\n", "先保留这段可读而且足够长的安全摘要。它可以完整预览。 [恢复说明][guide] "} {
				got := deliver(fmt.Sprintf("late-reference-%d", i), prefix+long+"\n\n[guide]: https://example.com/recover")
				if !strings.Contains(got, "Full answer in Web.") || strings.Contains(got, "恢复说明") || (i == 1 && !strings.Contains(got, "安全摘要")) {
					t.Fatalf("unsafe or missing excerpt: %q", got)
				}
			}
			// Then a known inline link and literal brackets inside code still fit a preview.
			got := deliver("resolved-preview", "[恢复说明](https://example.com/recover) `[code]`\n\n"+long)
			if !strings.Contains(got, "https://example.com/recover") || !strings.Contains(got, "[code]") || !strings.Contains(got, "Full answer in Web.") {
				t.Fatalf("safe known links/code disappeared: %q", got)
			}
			if platform == "telegram" {
				return
			}
			// The platform Markdown still resolves the original targets after layout.
			tests := []struct{ body, target string }{
				{"[r]: https://first.example\n\n> [r]: https://second.example\n\n[查看][r]", "https://first.example"},
				{"看[指南][恢复_说明_]。\n\n[恢复_说明_]: https://example.com/recover", "https://example.com/recover"},
			}
			if platform == "feishu" {
				tests = append(tests,
					struct{ body, target string }{"> [r]: https://first.example\n\n[查看][r]\n\n[r]: https://second.example", "https://first.example"},
					struct{ body, target string }{"[ref]: /guide\n\n" + strings.Repeat("短段落\n\n", 149) + "[查看][ref]\n\n```\ncode", "/guide"},
				)
			} else {
				tests = append(tests, struct{ body, target string }{"[ref]: /guide\n\n[查看][ref]\n\n```\ncode", "/guide"})
			}
			for i, tc := range tests {
				payload := deliver(fmt.Sprintf("reference-layout-%d", i), tc.body)
				sources := []string{payload}
				if platform == "feishu" {
					var card struct {
						Body struct {
							Elements []struct {
								Content string `json:"content"`
							} `json:"elements"`
						} `json:"body"`
					}
					if err := json.Unmarshal([]byte(payload), &card); err != nil {
						t.Fatal(err)
					}
					sources = nil
					for _, element := range card.Body.Elements {
						sources = append(sources, element.Content)
					}
				}
				var targets []string
				for _, source := range sources {
					doc := markdown.Parse(source)
					_ = ast.Walk(doc.AST, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
						if link, ok := n.(*ast.Link); entering && ok {
							targets = append(targets, string(link.Destination))
						}
						return ast.WalkContinue, nil
					})
				}
				if len(targets) != 1 || targets[0] != tc.target {
					t.Fatalf("link targets %v, want %s", targets, tc.target)
				}
			}
			if platform == "feishu" {
				if got := deliver("literal-heading-hash", "命令行选项 #\n---"); !strings.Contains(got, `## 命令行选项 \\#`) {
					t.Fatalf("heading lost its literal # in %q", got)
				}
			}
		})
	}
}
