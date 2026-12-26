#!/usr/bin/env node
/*
 * Generates internal/ai/catalog.json from @earendil-works/pi-ai@1.9.1.
 *
 * Source package: @earendil-works/pi-ai@1.9.1 (internal/dexoar/bun.lock)
 * Regenerate from repo root:
 *   node internal/ai/catalog_gen.mjs
 *
 * MIT License
 *
 * Copyright (c) 2026 Earendil Inc.
 *
 * Permission is hereby granted, free of charge, to any person obtaining a copy
 * of this software and associated documentation files (the "Software"), to deal
 * in the Software without restriction, including without limitation the rights
 * to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
 * copies of the Software, and to permit persons to whom the Software is
 * furnished to do so, subject to the following conditions:
 *
 * The above copyright notice and this permission notice shall be included in all
 * copies or substantial portions of the Software.
 *
 * THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
 * IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
 * FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
 * AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
 * LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
 * OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
 * SOFTWARE.
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const here = path.dirname(fileURLToPath(import.meta.url));
const repoRoot = path.resolve(here, "../..");
const piAiAll = path.join(repoRoot, "internal/dexoar/node_modules/@earendil-works/pi-ai/dist/providers/all.js");
const outFile = path.join(here, "catalog.json");

const all = await import(piAiAll);
const supported = new Set([
	"openai-responses",
	"openai-completions",
	"anthropic-messages",
	"bedrock-converse-stream",
]);

const envKeys = {
	"amazon-bedrock": "AWS_BEARER_TOKEN_BEDROCK",
	"ant-ling": "ANT_LING_API_KEY",
	anthropic: "ANTHROPIC_API_KEY",
	azure: "AZURE_OPENAI_API_KEY",
	baseten: "BASETEN_API_KEY",
	cerebras: "CEREBRAS_API_KEY",
	"cloudflare-ai-gateway": "CLOUDFLARE_AI_GATEWAY_API_KEY",
	"cloudflare-workers-ai": "CLOUDFLARE_API_TOKEN",
	deepseek: "DEEPSEEK_API_KEY",
	fireworks: "FIREWORKS_API_KEY",
	"github-copilot": "GITHUB_TOKEN",
	groq: "GROQ_API_KEY",
	huggingface: "HF_TOKEN",
	"kimi-coding": "KIMI_API_KEY",
	meta: "META_API_KEY",
	minimax: "MINIMAX_API_KEY",
	"minimax-cn": "MINIMAX_CN_API_KEY",
	moonshotai: "MOONSHOT_API_KEY",
	"moonshotai-cn": "MOONSHOT_CN_API_KEY",
	nvidia: "NVIDIA_API_KEY",
	openai: "OPENAI_API_KEY",
	opencode: "OPENCODE_API_KEY",
	"opencode-go": "OPENCODE_API_KEY",
	openrouter: "OPENROUTER_API_KEY",
	"qwen-token-plan": "DASHSCOPE_API_KEY",
	"qwen-token-plan-cn": "DASHSCOPE_API_KEY",
	"qwen-token-plan-individual": "DASHSCOPE_API_KEY",
	"qwen-token-plan-individual-cn": "DASHSCOPE_API_KEY",
	together: "TOGETHER_API_KEY",
	"vercel-ai-gateway": "AI_GATEWAY_API_KEY",
	xai: "XAI_API_KEY",
	xiaomi: "XIAOMI_API_KEY",
	"xiaomi-token-plan-ams": "XIAOMI_API_KEY",
	"xiaomi-token-plan-cn": "XIAOMI_API_KEY",
	"xiaomi-token-plan-sgp": "XIAOMI_API_KEY",
	zai: "ZAI_API_KEY",
	"zai-coding-cn": "ZAI_API_KEY",
};

const providerNames = {
	"amazon-bedrock": "Amazon Bedrock",
	anthropic: "Anthropic",
	deepseek: "DeepSeek",
	openai: "OpenAI",
	openrouter: "OpenRouter",
	xai: "xAI",
};

const astraThinkingMap = {
	off: null,
	minimal: null,
	low: "low",
	medium: "medium",
	high: "high",
	xhigh: "xhigh",
	max: "max",
};

// Compatibility entries for legacy Dex bot configs on supported protocols
// that are absent from @earendil-works/pi-ai@1.9.1.
const legacyCompatModels = [
	{
		provider: "openai",
		id: "gpt-6.3-astra",
		displayName: "GPT-6.3 Astra",
		api: "openai-responses",
		contextWindow: 272000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: astraThinkingMap,
	},
	{
		provider: "opencode",
		id: "gpt-6.3-astra",
		displayName: "GPT-6.3 Astra",
		api: "openai-responses",
		baseUrl: "https://opencode.ai/inference/openai/v1",
		contextWindow: 1050000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: astraThinkingMap,
	},
	{
		provider: "openrouter",
		id: "openai/gpt-6.3-astra",
		displayName: "OpenAI: GPT-6.3 Astra",
		api: "openai-completions",
		baseUrl: "https://openrouter.ai/api/v1",
		contextWindow: 1050000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: astraThinkingMap,
	},
	{
		provider: "openrouter",
		id: "openai/gpt-6.3-astra:batch",
		displayName: "OpenAI: GPT-6.3 Astra (batch)",
		api: "openai-completions",
		baseUrl: "https://openrouter.ai/api/v1",
		contextWindow: 1050000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: astraThinkingMap,
	},
	{
		provider: "together",
		id: "deepseek-ai/DeepSeek-V4.1-Flash-1017-spot",
		displayName: "DeepSeek V4.1 Flash 1017 Spot",
		api: "openai-completions",
		contextWindow: 1048576,
		maxOutputTokens: 384000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: { minimal: null, low: null, medium: null },
	},
	{
		provider: "vercel-ai-gateway",
		id: "openai/gpt-6.3-astra",
		displayName: "GPT-6.3 Astra",
		api: "anthropic-messages",
		contextWindow: 1050000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: { xhigh: "xhigh" },
	},
	{
		provider: "vercel-ai-gateway",
		id: "openai/gpt-6.3-astra-fast",
		displayName: "GPT-6.3 Astra (Fast)",
		api: "anthropic-messages",
		contextWindow: 1050000,
		maxOutputTokens: 128000,
		capabilities: ["text", "image"],
		reasoning: true,
		thinkingLevelMap: { xhigh: "xhigh" },
	},
];

const out = { providers: [], models: [] };
const seenModels = new Set();
for (const pid of all.getBuiltinProviders().sort()) {
	const models = all.getBuiltinModels(pid).filter((m) => supported.has(m.api));
	if (models.length === 0) continue;
	const first = models[0];
	const providerBase = pid === "amazon-bedrock" ? "" : first.baseUrl || "";
	out.providers.push({
		id: pid,
		name: providerNames[pid] || pid,
		baseUrl: providerBase,
		envKey: envKeys[pid] || "",
		api: first.api,
	});
	for (const m of models) {
		const entry = {
			provider: pid,
			id: m.id,
			displayName: m.name || m.id,
			api: m.api,
			contextWindow: m.contextWindow || 0,
			maxOutputTokens: m.maxTokens || 0,
			capabilities: m.input || ["text"],
		};
		const modelBase = pid === "amazon-bedrock" && m.baseUrl === "https://bedrock-runtime.us-east-1.amazonaws.com" ? "" : m.baseUrl || "";
		if (modelBase && modelBase !== providerBase) entry.baseUrl = modelBase;
		if (m.reasoning) entry.reasoning = true;
		if (m.thinkingLevelMap) entry.thinkingLevelMap = m.thinkingLevelMap;
		seenModels.add(`${pid}/${m.id}`);
		out.models.push(entry);
	}
}

for (const compat of legacyCompatModels) {
	const key = `${compat.provider}/${compat.id}`;
	if (seenModels.has(key)) continue;
	seenModels.add(key);
	out.models.push(compat);
}

fs.writeFileSync(outFile, `${JSON.stringify(out, null, 2)}\n`);
console.log(`Generated ${outFile}: ${out.providers.length} providers, ${out.models.length} models`);
