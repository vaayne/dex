import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { getSettingsQueryKey, listModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { setContextWindow } from "../api/generated/sdk.gen";
import { useApp } from "../lib/app-state";
import type { BotSettings } from "../lib/bot-scope";
import { botModel, findModel, saveBot, thinkingNames } from "../lib/bot";
import { queryClient } from "../lib/queries";
import { ContextWindowRow } from "./context-window";
import { ModelPicker } from "./model-picker";
import { Note } from "./page";
import { Button } from "./ui/button";
import { WorkdirRow } from "./workdir";

function Chevron() {
  return (
    <svg
      width="11"
      height="11"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2.4"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
      className="text-muted-foreground"
    >
      <path d="M6 9l6 6 6-6" />
    </svg>
  );
}

export function ModelSettings({ settings, global = false }: { settings: BotSettings; global?: boolean }) {
  const { bot } = settings;
  const botId = bot.id!;
  const { notify } = useApp();
  const models = useQuery(listModelsOptions());
  const model = botModel(bot, models.data?.models);
  const fallback = findModel(bot.fallbackProvider, bot.fallbackModelId, models.data?.models);
  const provider = settings.providers.find((p) => p.id === bot.provider);

  return (
    <>
      <ModelRow
        title="Primary model"
        value={bot.modelId ? model : undefined}
        detail={
          bot.provider +
          "/" +
          bot.modelId +
          (model.model?.reasoning ? " · " + thinkingNames[bot.thinkingLevel] : "")
        }
      >
        <ModelPicker
          label="Primary model"
          override={
            global
              ? {
                  value: bot.modelId ? bot : null,
                  defaultName: "None",
                  clearLabel: "Clear primary and fallback models",
                  thinkingLevel: bot.thinkingLevel,
                  save: async (selected, thinkingLevel) => {
                    await saveBot(botId, (saved) =>
                      selected
                        ? { ...saved, provider: selected.provider, modelId: selected.id, thinkingLevel }
                        : {
                            ...saved,
                            provider: "",
                            modelId: "",
                            thinkingLevel: "",
                            fallbackProvider: "",
                            fallbackModelId: "",
                          },
                    );
                    notify(
                      selected
                        ? "The bot model is now " + selected.name + ". It applies from the next message."
                        : "Cleared the primary and fallback models.",
                    );
                  },
                }
              : undefined
          }
          trigger={
            <Button variant="secondary">
              {bot.modelId ? "Change model" : "Choose model"}
              <Chevron />
            </Button>
          }
        />
      </ModelRow>
      {!model.ok && bot.modelId ? (
        <div className="border-t border-border px-4 py-3">
          <Note tone="warn">
            {provider
              ? `${provider.name} does not list this model now.`
              : "The provider of this model is removed."}{" "}
            {fallback.ok
              ? `Messages use the fallback model (${fallback.label}) until you choose an available primary model.`
              : "New messages stay off until you choose an available model. Stop still works."}
          </Note>
        </div>
      ) : null}
      {!settings.providers.length && !models.data?.models.length ? (
        <div className="border-t border-border px-4 py-3">
          <Note>
            Add a provider first.{" "}
            <Link className="font-medium text-primary underline" to="/settings/providers">
              Go to Providers
            </Link>
          </Note>
        </div>
      ) : null}

      <ModelRow
        title="Fallback model"
        value={bot.fallbackModelId ? fallback : undefined}
        detail={bot.fallbackProvider + "/" + bot.fallbackModelId}
      >
        <ModelPicker
          label="Fallback model"
          override={{
            value: bot.fallbackModelId
              ? { provider: bot.fallbackProvider, modelId: bot.fallbackModelId }
              : null,
            defaultName: "None",
            clearLabel: "No fallback model",
            save: async (selected) => {
              await saveBot(botId, (saved) => ({
                ...saved,
                fallbackProvider: selected?.provider ?? "",
                fallbackModelId: selected?.id ?? "",
              }));
              notify(
                selected
                  ? "Fallback model is now " + selected.name + ". It applies from the next message."
                  : "Cleared the fallback model.",
              );
            },
          }}
          trigger={
            <Button variant="secondary" disabled={!bot.modelId}>
              {bot.fallbackModelId ? "Change fallback" : "Choose fallback"}
              <Chevron />
            </Button>
          }
        />
      </ModelRow>
      <ContextWindowRow
        global={global}
        value={global ? settings.contextWindow : bot.contextWindow}
        globalLimit={settings.contextWindow}
        capacity={model.model?.contextWindow}
        cli={provider?.api === "oar"}
        save={async (contextWindow) => {
          if (!global) return saveBot(botId, (saved) => ({ ...saved, contextWindow }));
          await setContextWindow({ body: { contextWindow }, throwOnError: true });
          await queryClient.invalidateQueries({ queryKey: getSettingsQueryKey() });
        }}
      />
      <WorkdirRow botId={botId} workdir={bot.workdir} />
    </>
  );
}

function ModelRow({
  title,
  value,
  detail,
  children,
}: {
  title: string;
  value?: ReturnType<typeof findModel>;
  detail: string;
  children: React.ReactNode;
}) {
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_auto] items-center gap-x-3 border-border px-4 py-3.5 not-first:border-t">
      <p className="text-sm font-medium text-foreground">{title}</p>
      <div className="col-span-2 min-w-0 sm:col-span-1 sm:row-start-2">
        {value?.model && value.model.name !== value.model.id ? (
          <p className="truncate text-sm" title={value.model.name}>
            {value.model.name}
          </p>
        ) : null}
        <p
          className={
            value && !value.ok
              ? "text-xs text-orange wrap-anywhere"
              : "mt-0.5 text-xs text-muted-foreground wrap-anywhere"
          }
          title={value?.label}
        >
          {value ? detail : "None selected"}
          {value && !value.ok ? " · Unavailable" : ""}
        </p>
      </div>
      <div className="col-start-2 row-start-1 sm:row-span-2">{children}</div>
    </div>
  );
}
