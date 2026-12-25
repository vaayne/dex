-- name: SaveArticle :exec
INSERT INTO subscription_articles(subscription_id,article_id,title,url,summary,published,body,status)
VALUES (?,?,?,?,?,?,?,?)
ON CONFLICT(article_id) DO UPDATE SET body=excluded.body,status=excluded.status
WHERE subscription_articles.body='' AND (excluded.body!='' OR subscription_articles.status='pending');

-- name: ArchiveSources :many
SELECT s.id,s.name,count(a.article_id) AS total FROM event_subscriptions s
LEFT JOIN subscription_articles a ON a.subscription_id=s.id
WHERE s.plugin_name='rss' AND s.bot_id=@bot
GROUP BY s.id ORDER BY s.id LIMIT 25 OFFSET @skip;

-- name: SearchArchive :many
SELECT a.subscription_id,a.article_id,a.title,a.published,a.status FROM subscription_articles a
JOIN event_subscriptions s ON s.id=a.subscription_id
WHERE s.bot_id=@bot AND (CAST(@source AS TEXT)='' OR a.subscription_id=CAST(@source AS TEXT))
AND (CAST(@term AS TEXT) = '' OR instr(lower(a.title), lower(CAST(@term AS TEXT))) > 0)
AND a.published>=@since AND (CAST(@until_ms AS INTEGER)=0 OR a.published<CAST(@until_ms AS INTEGER))
ORDER BY a.published DESC,a.article_id LIMIT 10 OFFSET @skip;

-- name: ReadArticle :one
SELECT a.subscription_id,a.article_id,a.title,a.url,a.summary,a.published,a.status,
CAST(substr(a.body,1+CAST(@skip AS INTEGER),4096) AS TEXT) AS content,
CAST(length(a.body) AS INTEGER) AS size
FROM subscription_articles a JOIN event_subscriptions s ON s.id=a.subscription_id
WHERE s.bot_id=@bot AND a.article_id=@article AND (CAST(@source AS TEXT)='' OR a.subscription_id=CAST(@source AS TEXT));

-- name: RetryArticle :exec
UPDATE subscription_articles SET body=?,status=? WHERE article_id=? AND subscription_id=? AND body='';

-- name: ArticleCount :one
SELECT count(*) FROM subscription_articles WHERE subscription_id=?;

-- name: SkipCollectedHistory :exec
UPDATE event_subscriptions
SET consumed_seq = max(consumed_seq, coalesce((SELECT max(received_seq) FROM events WHERE subscription_id = @id), 0))
WHERE id = @id AND plugin_name IN ('rss', 'email');

-- name: RetireNotificationBatch :exec
UPDATE event_batches SET settled_at = @now, last_error = 'notification target changed',
    report_event_ids = NULL, report_reason = ''
WHERE subscription_id = @subscription_id AND settled_at IS NULL;
