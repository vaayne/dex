package app_test

import (
	"encoding/xml"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// checkRichPayload checks the HTML limits in the platform request.
func checkRichPayload(t *testing.T, message sentMessage) {
	t.Helper()
	if message.RichHTML == "" || !utf8.ValidString(message.RichHTML) {
		t.Fatalf("not a valid rich payload: %+v", message)
	}
	decoder := xml.NewDecoder(strings.NewReader("<root>" + message.RichHTML + "</root>"))
	var plain strings.Builder
	depth, blocks := 0, 0
	type frame struct {
		tag              string
		structured, text bool
	}
	var stack []frame
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("invalid rich HTML: %v", err)
		}
		switch token := token.(type) {
		case xml.StartElement:
			if len(stack) > 0 && stack[len(stack)-1].tag == "li" && slices.Contains([]string{"p", "ul", "ol", "pre", "table", "blockquote", "h1", "h2", "h3", "h4", "h5", "h6", "hr"}, token.Name.Local) {
				stack[len(stack)-1].structured = true
			}
			stack = append(stack, frame{tag: token.Name.Local})
			if token.Name.Local != "root" {
				depth++
			}
			if depth > 16 {
				t.Fatal("rich nesting exceeded 16")
			}
			switch token.Name.Local {
			case "table", "tr", "blockquote", "pre", "p", "hr", "ul", "ol", "li", "h1", "h2", "h3", "h4", "h5", "h6":
				blocks++
			}
		case xml.EndElement:
			element := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if element.tag == "li" {
				if !element.structured {
					blocks++
				}
				if element.structured && element.text {
					t.Fatal("list item mixes text and structural children")
				}
			}
			if token.Name.Local != "root" {
				depth--
			}
		case xml.CharData:
			if len(stack) > 0 && stack[len(stack)-1].tag == "li" && strings.TrimSpace(string(token)) != "" {
				stack[len(stack)-1].text = true
			}
			plain.Write(token)
		}
	}
	if len([]rune(plain.String())) > 32768 || blocks > 500 {
		t.Fatalf("rich limits: characters=%d blocks=%d", len([]rune(plain.String())), blocks)
	}
}

func TestUserGetsNativeRichTelegramTextAndTable(t *testing.T) {
	t.Parallel()
	// Given a real native engine and outbox connected to a local Telegram HTTP server.
	f := newFakeTelegram(t)
	startTelegram(t, f, t.TempDir(), 42)
	// When the model answers with plain text and then a formatted table.
	f.message(1, 42, 42, "hello")
	plain := f.next(t)
	if plain.RichHTML != "<p>echo: hello</p>" {
		t.Fatalf("new plain text did not use Rich Messages: %+v", plain)
	}
	f.message(2, 42, 42, "比较：\n\n| 方案 | 状态 | `key` | |\n| --- | --- | --- | --- |\n| [Dex](https://example.com/?a=1&b=2) | **就绪😀** | `x < y` & 长中文说明 | |\n| Beta | ~~等待~~ | [危险](javascript:alert) | 备注 |")
	table := f.next(t)
	// Then both messages use the same native rich payload, with a real table.
	for _, want := range []string{"<table", "<th>方案</th>", `<a href="https://example.com/?a=1&amp;b=2">Dex</a>`, "<b>就绪😀</b>", "<th><code>key</code></th><th></th>", "<code>x &lt; y</code> &amp; 长中文说明", "<s>等待</s>", "<td>危险</td><td>备注</td>"} {
		if !strings.Contains(table.RichHTML, want) {
			t.Fatalf("missing native table content %q: %+v", want, table)
		}
	}
	if strings.Contains(table.RichHTML, "javascript:") {
		t.Fatal("unsafe link became active")
	}
	checkRichPayload(t, table)
	f.message(3, 42, 42, "Headers:\n\n| [文档](https://example.com) | |\n| --- | --- |")
	header := f.next(t)
	if !strings.Contains(header.RichHTML, `<th><a href="https://example.com">文档</a></th><th></th>`) {
		t.Fatalf("header-only table lost: %+v", header)
	}
	// The URL policy counts escaped attribute bytes, independently of the rich
	// decoded-character budget. An allowed target over that limit stays visible
	// as plain text without creating a Rich Message link.
	f.message(4, 42, 42, "URL budget:\n\n| Link |\n| --- |\n| [large URL](https://example.com/?"+strings.Repeat("&", 980)+") |")
	url := f.next(t)
	if want := "<td>large URL (https://example.com/?" + strings.Repeat("&amp;", 980) + ")</td>"; !strings.Contains(url.RichHTML, want) || strings.Contains(url.RichHTML, "href=") {
		t.Fatal("over-budget URL did not remain fully visible without a link")
	}
	checkRichPayload(t, url)
}
