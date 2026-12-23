import type { FeedItem, PollRequest, PollResult, SourceEvent } from "../../sdk";

type Cursor = string[];

async function poll(request: PollRequest<Cursor>): Promise<PollResult<Cursor>> {
  const url = request.config.url as string;
  const response = await dex.fetch({
    url,
    method: "GET",
    headers: { accept: "application/atom+xml, application/rss+xml, application/xml, text/xml" },
  });
  if (response.status !== 200) throw new Error(`Feed HTTP status ${response.status}`);

  const items = new Map<string, FeedItem>();
  for (const item of await dex.parseFeed({ body: response.body, url })) {
    if (!items.has(item.key)) items.set(item.key, item);
  }
  if (request.cursor === null) return { events: [], cursor: [...items.keys()] };

  const seen = new Set(request.cursor);
  const now = new Date().toISOString();
  const events: SourceEvent[] = [];
  let again = false;
  const cursor: Cursor = [];
  for (const [key, item] of items) {
    if (!seen.has(key)) {
      if (events.length === 100) {
        again = true;
        continue;
      }
      events.push({
        type: "item.published",
        changeKey: key,
        objects: [{ type: "feed_item", key }],
        occurredAt: item.occurredAt ?? now,
        title: item.title,
        url: item.url,
        summary: item.summary,
      });
    }
    cursor.push(key);
  }
  return { events, cursor, again };
}

export default definePlugin({
  "apiVersion": 2,
  "name": "rss",
  "version": "2.0.0",
  "sources": {
    "config": {
      "schema": {
        "type": "object",
        "additionalProperties": false,
        "required": ["url"],
        "properties": {
          "url": {
            "type": "string",
            "description": "The absolute HTTPS URL of the RSS or Atom feed.",
            "pattern": "^https://",
            "maxLength": 2048
          }
        }
      },
      "secrets": []
    },
    "poll": { "intervalSeconds": 300 }
  },
  handlers: { poll }
});
