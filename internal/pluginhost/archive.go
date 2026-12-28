package pluginhost

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json/v2"
	"encoding/xml"
	"errors"
	"strings"
	"time"

	"github.com/vaayne/dex/internal/api"
	"github.com/vaayne/dex/internal/db/sqlc"
	"golang.org/x/net/html"
)

// Only the built-in feed parser can supply links. Never forward subscription credentials.
func (s *Service) publicDocument(ctx context.Context, raw string) (fetchResponse, error) {
	u, err := configuredFeedURL(api.PluginConfig{"url": raw})
	if err != nil {
		return fetchResponse{}, err
	}
	info := newCallInfo("rss", nil, []fetchTarget{{url: u.String(), origin: origin(u), methods: []string{"GET"}}})
	return fetch(ctx, s.fetchClient, info, fetchRequest{URL: u.String(), TimeoutMS: 5000})
}

func (s *Service) original(ctx context.Context, raw, summary string) (string, string) {
	if raw == "" {
		return "", "missing link"
	}
	res, err := s.publicDocument(ctx, raw)
	if err != nil {
		return "", "blocked or unavailable"
	}
	if res.Status == 401 || res.Status == 403 || res.Status == 402 || res.Status == 451 {
		return "", "restricted"
	}
	if res.Status != 200 {
		return "", "fetch failed"
	}
	root, err := html.Parse(strings.NewReader(res.Body))
	if err != nil {
		return "", "invalid page"
	}
	for node := range root.Descendants() {
		if node.Type != html.ElementNode || node.Data != "article" {
			continue
		}
		var text strings.Builder
		var visit func(*html.Node)
		visit = func(n *html.Node) {
			if n.Type == html.TextNode {
				text.WriteString(n.Data)
				text.WriteByte(' ')
				return
			}
			switch n.Data {
			case "script", "style", "template", "nav", "aside", "footer", "form", "noscript":
				return
			}
			for c := range n.ChildNodes() {
				visit(c)
			}
		}
		visit(node)
		body := strings.Join(strings.Fields(text.String()), " ")
		if len(body) > len(summary) && !strings.HasSuffix(body, "…") {
			return body, "original"
		}
	}
	return "", "full text unavailable"
}

func (s *Service) articles(ctx context.Context, row sqlc.EventSubscription, items []feedEntry) ([]sqlc.SaveArticleParams, error) {
	var records []sqlc.SaveArticleParams
	// Bound external work per poll. Later polls resume with the next pending link.
	budget := 3
	for _, item := range items {
		id := row.ID + "." + item.Key
		at, err := time.Parse(time.RFC3339, item.OccurredAt)
		if err != nil {
			at = s.now()
		}
		body := plainSummary(item.Content)
		status := "feed"
		if body == "" {
			status = "pending"
			if item.URL == "" {
				status = "missing link"
			} else if budget > 0 {
				old, err := s.q.ReadArticle(ctx, sqlc.ReadArticleParams{Bot: row.BotID, Source: row.ID, Article: id})
				if err == nil && old.Status != "pending" {
					continue
				}
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				budget--
				body, status = s.original(ctx, item.URL, item.Summary)
			}
		}
		records = append(records, sqlc.SaveArticleParams{SubscriptionID: row.ID, ArticleID: id, Title: item.Title, Url: item.URL, Summary: item.Summary, Published: at.UnixMilli(), Body: body, Status: status})
	}
	return records, nil
}

func (s *Service) feedName(ctx context.Context, config api.PluginConfig, items *[]feedEntry) (string, error) {
	u, err := configuredFeedURL(config)
	if err != nil {
		return "", err
	}
	res, err := s.publicDocument(ctx, u.String())
	if err != nil || res.Status != 200 {
		return "", invalid("cannot read the public HTTPS feed")
	}
	*items, err = parseFeed(res.Body, u.String())
	if err != nil {
		return "", invalid("invalid RSS or Atom feed")
	}
	var doc struct {
		Title   string `xml:"title"`
		Channel string `xml:"channel>title"`
	}
	if err := xml.Unmarshal([]byte(res.Body), &doc); err != nil {
		return "", invalid("cannot read feed title")
	}
	return cmp.Or(feedText(cmp.Or(doc.Channel, doc.Title), 160), u.Hostname()), nil
}

func (s *Service) QueryEventArchive(ctx context.Context, req api.QueryEventArchiveRequestObject) (api.QueryEventArchiveResponseObject, error) {
	if err := s.require(); err != nil {
		return nil, err
	}
	b := req.Body
	if b == nil || b.Offset < 0 {
		return nil, invalid("invalid archive request")
	}
	row, err := s.userSubscription(ctx, s.q, req.SubscriptionId)
	if err != nil {
		return nil, err
	}
	if row.PluginName != "rss" || s.accountEvents == nil && s.builtins["rss"] == nil {
		return nil, invalid("archive unavailable")
	}
	if s.accountEvents != nil && b.Action != api.QueryEventArchiveJSONBodyActionList && b.Action != api.QueryEventArchiveJSONBodyActionRead {
		if _, err := s.q.AccountAdminEpoch(ctx, eventUser(ctx)); err != nil {
			return nil, s.accountEvents.Denied
		}
	}
	out := api.QueryEventArchive200JSONResponse{}
	switch b.Action {
	case api.QueryEventArchiveJSONBodyActionList:
		var term string
		if b.Search != nil {
			term = strings.TrimSpace(*b.Search)
		}
		rows, err := s.q.SearchArchive(ctx, sqlc.SearchArchiveParams{Term: term, Bot: row.BotID, Source: row.ID, Skip: int64(b.Offset)})
		items := make([]api.ArchiveArticle, 0, len(rows))
		for _, r := range rows {
			items = append(items, api.ArchiveArticle{Id: r.ArticleID, Title: r.Title, Published: r.Published, Status: r.Status})
		}
		out.Items = &items
		return out, err
	case api.QueryEventArchiveJSONBodyActionRefresh:
		return out, s.pollNow(ctx, row.ID, true)
	case api.QueryEventArchiveJSONBodyActionRetry, api.QueryEventArchiveJSONBodyActionRead:
		item, err := s.q.ReadArticle(ctx, sqlc.ReadArticleParams{Bot: row.BotID, Source: row.ID, Article: b.Article, Skip: int64(b.Offset)})
		if err != nil {
			return nil, err
		}
		if b.Action == "retry" && item.Size == 0 {
			item.Content, item.Status = s.original(ctx, item.Url, item.Summary)
			err = s.q.RetryArticle(ctx, sqlc.RetryArticleParams{ArticleID: item.ArticleID, SubscriptionID: row.ID, Body: item.Content, Status: item.Status})
			return out, err
		}
		out.Item = &api.ArchiveArticle{Id: item.ArticleID, Title: item.Title, Published: item.Published, Status: item.Status, Content: item.Content, Summary: item.Summary, Size: item.Size}
		return out, nil
	default:
		return nil, invalid("unknown archive action")
	}
}

func (s *Service) archiveTool(ctx context.Context, bot, tool string, args map[string]any) (string, error) {
	var a struct {
		Source, Article      string
		Offset, Since, Until int64
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(raw, &a, json.MatchCaseInsensitiveNames(true)); err != nil || a.Offset < 0 {
		return "", invalid("invalid archive arguments")
	}
	var result any
	switch tool {
	case "sources":
		result, err = s.q.ArchiveSources(ctx, sqlc.ArchiveSourcesParams{Bot: bot, Skip: a.Offset})
	case "search":
		result, err = s.q.SearchArchive(ctx, sqlc.SearchArchiveParams{Bot: bot, Source: a.Source, Since: a.Since, UntilMs: a.Until, Skip: a.Offset})
	case "read":
		result, err = s.q.ReadArticle(ctx, sqlc.ReadArticleParams{Bot: bot, Article: a.Article, Skip: a.Offset})
	default:
		return "", invalid("unknown archive tool")
	}
	if err != nil {
		return "", err
	}
	raw, err = json.Marshal(map[string]any{"untrustedData": result})
	return string(raw), err
}
