-- +goose Up
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'bedrock-converse-stream', 'azure-openai', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    model_configs TEXT NOT NULL DEFAULT '',
    directory_id TEXT NOT NULL DEFAULT '',
    legacy_route TEXT NOT NULL DEFAULT '',
    connection TEXT NOT NULL DEFAULT '',
    session_token TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs)
SELECT id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs FROM providers;
DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;

-- Freeze the routes that settings used before directory instances existed.
WITH routes(id, base, protocol) AS (VALUES
    ('amazon-bedrock', '', 'bedrock-converse-stream'),
    ('ant-ling', 'https://api.ant-ling.com/v1', 'openai-completions'),
    ('anthropic', 'https://api.anthropic.com', 'anthropic-messages'),
    ('azure', '', 'openai-completions'),
    ('baseten', 'https://inference.baseten.co/v1', 'openai-completions'),
    ('cerebras', 'https://api.cerebras.ai/v1', 'openai-completions'),
    ('cloudflare-ai-gateway', 'https://gateway.ai.cloudflare.com/v1/{CLOUDFLARE_ACCOUNT_ID}/{CLOUDFLARE_GATEWAY_ID}/anthropic', 'anthropic-messages'),
    ('cloudflare-workers-ai', 'https://api.cloudflare.com/client/v4/accounts/{CLOUDFLARE_ACCOUNT_ID}/ai/v1', 'openai-completions'),
    ('deepseek', 'https://api.deepseek.com', 'openai-completions'),
    ('fireworks', 'https://api.fireworks.ai/inference', 'anthropic-messages'),
    ('github-copilot', 'https://api.individual.githubcopilot.com', 'anthropic-messages'),
    ('groq', 'https://api.groq.com/openai/v1', 'openai-completions'),
    ('huggingface', 'https://router.huggingface.co/v1', 'openai-completions'),
    ('kimi-coding', 'https://api.kimi.com/coding/v1', 'openai-completions'),
    ('meta', 'https://api.meta.ai/v1', 'openai-responses'),
    ('minimax', 'https://api.minimax.io/anthropic', 'anthropic-messages'),
    ('minimax-cn', 'https://api.minimaxi.com/anthropic', 'anthropic-messages'),
    ('moonshotai', 'https://api.moonshot.ai/v1', 'openai-completions'),
    ('moonshotai-cn', 'https://api.moonshot.cn/v1', 'openai-completions'),
    ('nvidia', 'https://integrate.api.nvidia.com/v1', 'openai-completions'),
    ('openai', 'https://api.openai.com/v1', 'openai-responses'),
    ('opencode', 'https://opencode.ai/inference/anthropic', 'anthropic-messages'),
    ('opencode-go', 'https://opencode.ai/inference/go/anthropic', 'anthropic-messages'),
    ('openrouter', 'https://openrouter.ai/api', 'anthropic-messages'),
    ('qwen-token-plan', 'https://token-plan.maas.qwencloudapi.com/compatible-mode/v1', 'openai-completions'),
    ('qwen-token-plan-cn', 'https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1', 'openai-completions'),
    ('qwen-token-plan-individual', 'https://token-plan.maas.qwencloudapi.com/compatible-mode/v1', 'openai-completions'),
    ('qwen-token-plan-individual-cn', 'https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1', 'openai-completions'),
    ('together', 'https://api.together.ai/v1', 'openai-completions'),
    ('vercel-ai-gateway', 'https://ai-gateway.vercel.sh', 'anthropic-messages'),
    ('xai', 'https://api.x.ai/v1', 'openai-responses'),
    ('xiaomi', 'https://api.xiaomimimo.com/v1', 'openai-completions'),
    ('xiaomi-token-plan-ams', 'https://token-plan-ams.xiaomimimo.com/v1', 'openai-completions'),
    ('xiaomi-token-plan-cn', 'https://token-plan-cn.xiaomimimo.com/v1', 'openai-completions'),
    ('xiaomi-token-plan-sgp', 'https://token-plan-sgp.xiaomimimo.com/v1', 'openai-completions'),
    ('zai', 'https://api.z.ai/api/coding/paas/v4', 'openai-completions'),
    ('zai-coding-cn', 'https://open.bigmodel.cn/api/coding/paas/v4', 'openai-completions')
)
UPDATE providers
SET directory_id = providers.id, legacy_route = providers.id,
    base_url = routes.base, api = routes.protocol
FROM routes
WHERE providers.id = routes.id AND providers.api = '';

-- +goose Down
CREATE TABLE providers_new (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    api TEXT NOT NULL CHECK (
        api IN ('', 'openai-completions', 'openai-responses', 'anthropic-messages', 'oar')
    ),
    base_url TEXT NOT NULL DEFAULT '',
    api_key TEXT NOT NULL DEFAULT '',
    models TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    command TEXT NOT NULL DEFAULT '',
    runner_id TEXT NOT NULL DEFAULT '',
    args TEXT NOT NULL DEFAULT '',
    model_configs TEXT NOT NULL DEFAULT ''
) STRICT;

INSERT INTO providers_new (id, name, api, base_url, api_key, models, created_at, command, runner_id, args, model_configs)
SELECT id, name, CASE WHEN legacy_route <> '' THEN '' ELSE api END,
       CASE WHEN legacy_route <> '' THEN '' ELSE base_url END,
       api_key, models, created_at, command, runner_id, args, model_configs
FROM providers;
DROP TABLE providers;
ALTER TABLE providers_new RENAME TO providers;
