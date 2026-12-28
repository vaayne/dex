import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  getHealthOptions,
  getSettingsQueryKey,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { setContextWindow } from "../api/generated/sdk.gen";
import { useApp } from "../lib/app-state";
import type { BotSettings } from "../lib/bot-scope";
import { botModel, findModel, saveBot, thinkingNames } from "../lib/bot";
import { queryClient } from "../lib/queries";
import { ContextWindowRow } from "./context-window";
import { ModelPicker } from "./model-picker";
import { Note, SettingRow } from "./page";
import { WorkdirRow } from "./workdir";

// Pickers open a popover, but they look like the Selects in the same form.
const pickerClass =
  "flex min-h-9 max-sm:min-h-11 py-1 w-full items-center justify-between gap-2 rounded-dex-field border border-input bg-background px-3 text-left text-sm text-foreground outline-none transition-[border-color,background-color] hover:border-ring/50 hover:bg-muted/60 focus-visible:border-ring focus-visible:ring-2 focus-visible:ring-ring/30 sm:w-[220px]";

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
  const health = useQuery(getHealthOptions());
  const hostControls = health.isSuccess && health.data.manageUsers === undefined;
  const model = botModel(bot, models.data?.models);
  const fallback = findModel(bot.fallbackProvider, bot.fallbackModelId, models.data?.models);
  const provider = settings.providers.find((p) => p.id === bot.provider);

  return (
    <>
      <ModelRow
        first
        title="Primary model"
        value={bot.modelId ? model : undefined}
        detail={
          bot.provider +
          (model.label === bot.modelId ? "" : "/" + bot.modelId) +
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
            <button
              type="button"
              className={pickerClass}
              aria-description={bot.modelId || undefined}
              aria-label={bot.modelId ? "Change model" : "Choose model"}
            >
              <span className="min-w-0 whitespace-normal wrap-anywhere">
                {bot.modelId ? model.label : "Choose model"}
              </span>
              <Chevron />
            </button>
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
            <Link className="font-medium text-sidebar-accent-foreground underline" to="/settings/providers">
              Go to Providers
            </Link>
          </Note>
        </div>
      ) : null}

      <ModelRow
        title="Fallback model"
        value={bot.fallbackModelId ? fallback : undefined}
        detail={
          fallback.label === bot.fallbackModelId
            ? bot.fallbackProvider
            : bot.fallbackProvider + "/" + bot.fallbackModelId
        }
      >
        {bot.modelId ? (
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
              <button
                type="button"
                className={pickerClass}
                aria-description={bot.fallbackModelId || undefined}
                aria-label={bot.fallbackModelId ? "Change fallback" : "Choose fallback"}
              >
                <span className="min-w-0 whitespace-normal wrap-anywhere">
                  {bot.fallbackModelId ? fallback.label : "Choose fallback"}
                </span>
                <Chevron />
              </button>
            }
          />
        ) : (
          <span className="text-sm text-muted-foreground">Choose a primary model first</span>
        )}
      </ModelRow>
      {hostControls ? (
        <>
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
          <WorkdirRow providerId={bot.provider} botId={botId} workdir={bot.workdir} />
        </>
      ) : null}
    </>
  );
}

function ModelRow({
  first,
  title,
  value,
  detail,
  children,
}: {
  first?: boolean;
  title: string;
  value?: ReturnType<typeof findModel>;
  detail: string;
  children: React.ReactNode;
}) {
  return (
    <SettingRow
      inline
      first={first}
      label={title}
      hint={
        value ? (
          <span className={value.ok ? "font-mono wrap-anywhere" : "font-mono text-orange wrap-anywhere"}>
            {detail}
            {value.ok ? "" : " · Unavailable"}
          </span>
        ) : null
      }
    >
      {children}
    </SettingRow>
  );
}
