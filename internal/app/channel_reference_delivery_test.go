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

func TestUserChannelReceivesReferencesAcrossParts(t *testing.T) {
	t.Parallel()
	for _, platform := range []string{"telegram", "feishu", "wechat"} {
		t.Run(platform, func(t *testing.T) {
			t.Parallel()
			// Given a paired channel and a settled answer whose reference definition follows a long body.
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
			deliver := func(id, body string) []string {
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
				got := []string{next()}
				var parts int
				if err := conn.QueryRowContext(t.Context(), `SELECT coalesce(json_extract(rendered_message, '$.multipart'), 1)
					FROM outbox_messages WHERE id=?`, id).Scan(&parts); err != nil {
					t.Fatal(err)
				}
				for len(got) < parts {
					got = append(got, next())
				}
				eventually(t, "complete durable delivery", func() (bool, any) {
					n := count(t, conn, "SELECT count(*) FROM outbox_messages WHERE id=? AND status='sent'", id)
					return n == 1, n
				})
				return got
			}
			long := strings.Repeat("正文。", 11000)
			// When Dex delivers the complete answer, the link resolves in the first part.
			parts := deliver("late-reference", "[恢复说明][guide] `[code]`\n\n"+long+"尾部标记\n\n[guide]: https://example.com/recover")
			got := strings.Join(parts, "")
			if len(parts) < 2 || !strings.Contains(parts[0], "https://example.com/recover") ||
				!strings.Contains(parts[0], "恢复说明") || !strings.Contains(parts[0], "[code]") ||
				strings.Count(got, "正文。") != 11000 || !strings.Contains(parts[len(parts)-1], "尾部标记") || strings.Contains(got, "Full answer in Web.") {
				t.Fatalf("late reference or body lost: parts=%d, body markers=%d", len(parts), strings.Count(got, "正文。"))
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
				sources := payload
				if platform == "feishu" {
					sources = nil
					for _, part := range payload {
						var card struct {
							Body struct {
								Elements []struct {
									Content string `json:"content"`
								} `json:"elements"`
							} `json:"body"`
						}
						if err := json.Unmarshal([]byte(part), &card); err != nil {
							t.Fatal(err)
						}
						for _, element := range card.Body.Elements {
							sources = append(sources, element.Content)
						}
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
				if got := deliver("literal-heading-hash", "命令行选项 #\n---"); !strings.Contains(strings.Join(got, ""), `## 命令行选项 \\#`) {
					t.Fatalf("heading lost its literal # in %q", got)
				}
			}
		})
	}
}
