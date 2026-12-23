package pluginhost

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"io"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/api"
	"golang.org/x/net/html"
)

const maxFeedEntries = 900

type feedEntry struct {
	Key        string `json:"key"`
	Title      string `json:"title,omitempty"`
	URL        string `json:"url,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Content    string `json:"content,omitempty"`
	OccurredAt string `json:"occurredAt,omitempty"`
}

type xmlFeedEntry struct {
	ID          string `xml:"id"`
	GUID        string `xml:"guid"`
	Title       string `xml:"title"`
	Description string `xml:"description"`
	Summary     string `xml:"summary"`
	Encoded     string `xml:"http://purl.org/rss/1.0/modules/content/ encoded"`
	Content     struct {
		Type   string `xml:"type,attr"`
		Text   string `xml:",chardata"`
		Markup string `xml:",innerxml"`
	} `xml:"content"`
	Published string `xml:"published"`
	Updated   string `xml:"updated"`
	PubDate   string `xml:"pubDate"`
	Links     []struct {
		Rel  string `xml:"rel,attr"`
		Href string `xml:"href,attr"`
		Text string `xml:",chardata"`
	} `xml:"link"`
}

// parseFeed uses the standard XML decoder, which does not resolve external entities.
func parseFeed(body, feedURL string) ([]feedEntry, error) {
	base, err := url.Parse(feedURL)
	if err != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || len(body) > maxFetchResponse {
		return nil, errors.New("invalid feed URL or body")
	}
	decoder := xml.NewDecoder(strings.NewReader(body))
	entries := make([]feedEntry, 0)
	stack := make([]xml.Name, 0, 3)
	foundRoot := false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) && foundRoot && len(stack) == 0 {
			return entries, nil
		}
		if err != nil {
			return nil, errors.New("invalid RSS or Atom document")
		}
		switch token := token.(type) {
		case xml.Directive:
			return nil, errors.New("feed XML directives are not supported")
		case xml.StartElement:
			if len(stack) == 0 {
				if foundRoot || token.Name.Local != "rss" && token.Name.Local != "feed" {
					return nil, errors.New("expected an RSS or Atom feed")
				}
				foundRoot = true
			}
			isItem := len(stack) == 2 && stack[0].Local == "rss" && stack[1].Local == "channel" && token.Name.Local == "item"
			isEntry := len(stack) == 1 && stack[0].Local == "feed" && token.Name.Local == "entry"
			if isItem || isEntry {
				var item xmlFeedEntry
				if err := decoder.DecodeElement(&item, &token); err != nil {
					return nil, errors.New("invalid RSS or Atom entry")
				}
				if len(entries) < maxFeedEntries {
					entries = append(entries, item.entry(base))
				}
				continue
			}
			if len(stack) >= 64 {
				return nil, errors.New("feed XML nesting exceeds the limit")
			}
			stack = append(stack, token.Name)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) == 0 && strings.TrimSpace(string(token)) != "" {
				return nil, errors.New("unexpected text outside the feed")
			}
		}
	}
}

func (item xmlFeedEntry) entry(base *url.URL) feedEntry {
	content := cmp.Or(item.Encoded, item.Content.Text)
	if item.Content.Type == "xhtml" {
		content = item.Content.Markup
	}
	entry := feedEntry{Title: feedText(item.Title, 200), Content: content}
	for _, source := range []string{item.Summary, item.Description, item.Content.Text} {
		if entry.Summary = feedText(source, 2000); entry.Summary != "" {
			break
		}
	}
	for _, link := range item.Links {
		if link.Rel != "" && link.Rel != "alternate" {
			continue
		}
		target := strings.TrimSpace(link.Href)
		if target == "" {
			target = strings.TrimSpace(link.Text)
		}
		if target == "" {
			continue
		}
		u, err := base.Parse(target)
		if err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && len(u.String()) <= 2048 {
			entry.URL = u.String()
			break
		}
	}
	for _, value := range []string{item.Published, item.PubDate, item.Updated} {
		value = strings.TrimSpace(value)
		at, err := time.Parse(time.RFC3339, value)
		if err != nil {
			at, err = mail.ParseDate(value)
		}
		if err == nil {
			entry.OccurredAt = at.UTC().Format(time.RFC3339)
			break
		}
	}
	identity := strings.TrimSpace(item.ID)
	if identity == "" {
		identity = strings.TrimSpace(item.GUID)
	}
	if identity == "" {
		identity = entry.URL
	}
	if identity == "" {
		identity = entry.Title + "\x00" + entry.OccurredAt + "\x00" + entry.Summary
	}
	key := sha256.Sum256([]byte(base.String() + "\x00" + identity))
	entry.Key = hex.EncodeToString(key[:])
	return entry
}

func feedText(value string, limit int) string {
	value = strings.Join(strings.Fields(plainSummary(value)), " ")
	runes := []rune(value)
	return string(runes[:min(len(runes), limit)])
}

func configuredFeedURL(config api.PluginConfig) (*url.URL, error) {
	raw, _ := config["url"].(string)
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("enter an absolute HTTPS feed URL up to 2048 bytes without credentials or a fragment")
	}
	return u, nil
}

// plainSummary extracts text without interpreting links or loading resources.
func plainSummary(value string) string {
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
