import type { BotSettings as Settings } from "./bot-scope";
import { useQuery } from "@tanstack/react-query";
import type { Bot, BotInput, Model, ThinkingLevel } from "../api/generated/types.gen";
import { updateBot } from "../api/generated/sdk.gen";
import {
  getBotOptions,
  getBotQueryKey,
  getHealthOptions,
  listBotsQueryKey,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { queryClient, refreshSessions } from "./queries";

let queue: Promise<void> = Promise.resolve();

// PUT /api/bots/{botId} writes the name, model, thinking level and instructions together.
// Saves run one at a time, and each reads the saved bot just before it writes, so a model change
// keeps the saved instructions and an instructions save keeps the saved model.
export function saveBot(botId: string, change: (saved: Bot) => BotInput): Promise<void> {
  const run = queue.then(async () => {
    const bot = await queryClient.fetchQuery({ ...getBotOptions({ path: { botId } }), staleTime: 0 });

    try {
      const changed = change(bot);
      const contextWindow = changed.contextWindow === bot.contextWindow ? undefined : changed.contextWindow;
      const accounts = queryClient.getQueryData(getHealthOptions().queryKey)?.manageUsers !== undefined;

      const body = accounts
        ? {
            ...changed,
            workdir: undefined,
            contextWindow: undefined,
            avatar: undefined,
            thinkingLevel: undefined,
          }
        : { ...changed, contextWindow };

      await updateBot({ path: { botId }, body, throwOnError: true });
    } catch (cause) {
      void refreshBot(botId);
      throw cause;
    }

    await refreshBot(botId);
  });

  queue = run.catch(() => {});

  return run;
}

export function saveModel(botId: string, provider: string, modelId: string, thinkingLevel: ThinkingLevel) {
  return saveBot(botId, (saved) => ({ ...saved, provider, modelId, thinkingLevel }));
}

// reassignedBot moves a Bot off a removed Runner. The path is dropped, because a directory of one
// Runner means nothing on another, so the Bot uses the Bot workspace of the target Runner.
export function reassignedBot(bot: Bot, runnerId: string, targetRunnerId: string): BotInput {
  if (bot.workdir.runnerId !== runnerId) return bot;

  return { ...bot, workdir: { runnerId: targetRunnerId, path: "" } };
}

type BotModel = { label: string; ok: boolean; model?: Model };

export function findModelChoice(models: Model[] | undefined, provider: string, modelId: string) {
  return models?.find(
    (m) => m.id === modelId && (m.provider === provider || m.groupMembers?.includes(provider)),
  );
}

export function findModel(provider: string, modelId: string, models: Model[] | undefined): BotModel {
  if (!modelId) return { label: "Choose a model", ok: false };

  const model = findModelChoice(models, provider, modelId);

  if (model) return { label: model.name, ok: true, model };

  // Until the list loads, the saved ID is the best label; it is not a reason to block sending.
  return models ? { label: `${provider}/${modelId} · unavailable`, ok: false } : { label: modelId, ok: true };
}

export function botModel(bot: Bot, models: Model[] | undefined): BotModel {
  return findModel(bot.provider, bot.modelId, models);
}

export function useBotModel(settings: Settings | undefined) {
  const models = useQuery(listModelsOptions());

  return settings ? botModel(settings.bot, models.data?.models) : undefined;
}

export const thinkingNames: Record<ThinkingLevel, string> = {
  "": "Default",
  off: "Off",
  minimal: "Minimal",
  low: "Low",
  medium: "Medium",
  high: "High",
  xhigh: "Extra high",
  max: "Max",
};

async function refreshBot(botId: string) {
  await Promise.all([
    queryClient.invalidateQueries({ queryKey: getBotQueryKey({ path: { botId } }) }),
    queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
    // Session details depend on the bot's default model.
    refreshSessions(botId),
  ]);
}
