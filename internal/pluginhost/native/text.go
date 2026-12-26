package native

import (
	"strings"

	"golang.org/x/net/html"
)

func ShortText(value string, limit int) string {
	value = strings.Join(strings.Fields(PlainText(value)), " ")
	runes := []rune(value)
	return string(runes[:min(len(runes), limit)])
}

// PlainText extracts text without interpreting links or loading resources.
func PlainText(value string) string {
	tokens := html.NewTokenizer(strings.NewReader(value))
	var text strings.Builder
	for {
		switch tokens.Next() {
		case html.ErrorToken:
			return strings.TrimSpace(text.String())
		case html.TextToken:
			text.Write(tokens.Text())
		case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken, html.CommentToken, html.DoctypeToken:
			continue
		}
	}
}
