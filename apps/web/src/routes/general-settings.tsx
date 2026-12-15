import { useContext } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  getBotOptions,
  getSettingsOptions,
  getSettingsQueryKey,
  listBotsQueryKey,
  listRunnersOptions,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { setContextWindow } from "../api/generated/sdk.gen";
import type { Bot } from "../api/generated/types.gen";
import { findModel, saveBot, thinkingNames } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { isEmbeddedNativeWeb } from "../lib/native-host";
import { toggleChatWidth, useChatWidth } from "../lib/chat-width";
import { runnerOptionLabel } from "../lib/runners";
import { queryClient } from "../lib/queries";
import { ContextWindowRow } from "../components/context-window";
import { Failure, Loading } from "../components/feedback";
import { Select } from "../components/form";
import { ModelPicker } from "../components/model-picker";
import { Note, Panel, Section, ShellContext } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { AppearanceSegments } from "../components/theme";
import { ThinkingPicker } from "../components/thinking-picker";
import { WorkspaceSettings } from "../components/workspace-settings";
import { Button } from "../components/ui/button";
import { Switch } from "../components/ui/switch";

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

export function GeneralSettingsPage() {
  const { notify } = useApp();
  const { nativeMobileTabs } = useContext(ShellContext);
  const chatWidth = useChatWidth();
  const wide = chatWidth === "wide";
  const settings = useQuery(getSettingsOptions());
  // New bots copy these fields from the built-in default bot.
  const template = useQuery(getBotOptions({ path: { botId: "default" } }));
  const models = useQuery(listModelsOptions());
  const runners = useQuery(listRunnersOptions());

  const save = useMutation({
    mutationFn: (patch: Partial<Bot>) => saveBot("default", (saved) => ({ ...saved, ...patch })),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
  });

  const defaults = template.data;
  const envList = runners.data?.runners ?? [];

  const primary = defaults ? findModel(defaults.provider, defaults.modelId, models.data?.models) : undefined;

  const fallback = defaults
    ? findModel(defaults.fallbackProvider, defaults.fallbackModelId, models.data?.models)
    : undefined;

  const currentEnv = defaults?.runnerId ? envList.find((env) => env.id === defaults.runnerId) : undefined;

  const missingEnv = Boolean(defaults?.runnerId && !runners.isPending && !runners.isError && !currentEnv);

  async function updateDefaults(patch: Partial<Bot>, message: string) {
    await save.mutateAsync(patch);
    notify(message);
  }

  return (
    <SettingsPage
      page="/settings/general"
      title="General"
      description="Manage workspace preferences and defaults for bots."
    >
      {!nativeMobileTabs ? (
        <Section title="Appearance">
          <div className="flex flex-col items-start gap-4">
            <AppearanceSegments />
            <Panel className="hidden w-full lg:block">
              <div className="flex items-center justify-between gap-4 px-4 py-3.5">
                <div className="min-w-0 flex-1">
                  <label htmlFor="wide-reading-width" className="text-sm font-medium text-foreground">
                    Wide reading width
                  </label>
                  <p id="wide-reading-width-hint" className="mt-0.5 text-xs text-muted-foreground">
                    Expand the desktop chat column from 760px to 1280px.
                  </p>
                </div>
                <Switch
                  id="wide-reading-width"
                  aria-describedby="wide-reading-width-hint"
                  checked={wide}
                  onCheckedChange={toggleChatWidth}
                />
              </div>
            </Panel>
          </div>
        </Section>
      ) : null}
      {isEmbeddedNativeWeb() ? <WorkspaceSettings /> : null}
      {settings.isPending || template.isPending ? (
        <Loading />
      ) : settings.isError || template.isError ? (
        <div className="px-5 py-8 sm:px-8">
          <Failure
            title="Could not load settings"
            error={settings.error ?? template.error}
            retry={() => void Promise.all([settings.refetch(), template.refetch()])}
          />
        </div>
      ) : defaults && settings.data ? (
        <Section title="Bot defaults" caption="The default bot uses them, and a new bot starts with a copy.">
          <Panel>
            <div className="flex flex-col items-stretch gap-3 px-4 py-3.5 sm:flex-row sm:items-center">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium text-foreground">
                  {defaults.modelId ? `Default model: ${primary?.label}` : "No default model"}
                </p>
                {defaults.modelId ? (
                  <p className="mt-0.5 truncate font-mono text-xs text-muted-foreground">
                    {defaults.provider}/{defaults.modelId}
                  </p>
                ) : (
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    New bots start without a primary model unless you choose one.
                  </p>
                )}
              </div>
              <ModelPicker
                override={{
                  value: defaults.modelId ? { provider: defaults.provider, modelId: defaults.modelId } : null,
                  defaultName: "None",
                  clearLabel: "No default model",
                  save: async (selected) => {
                    await updateDefaults(
                      selected
                        ? { provider: selected.provider, modelId: selected.id }
                        : { provider: "", modelId: "", fallbackProvider: "", fallbackModelId: "" },
                      selected ? `Default model is now ${selected.name}.` : "Cleared the default model.",
                    );
                  },
                }}
                trigger={
                  <Button variant="secondary" aria-label="Default model">
                    {defaults.modelId ? "Change model" : "Choose model"}
                    <Chevron />
                  </Button>
                }
              />
            </div>

            <div className="flex flex-col items-stretch gap-3 border-t border-border px-4 py-3.5 sm:flex-row sm:items-center">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium text-foreground">
                  Thinking: {thinkingNames[defaults.thinkingLevel]}
                </p>
                <p className="mt-0.5 text-xs text-muted-foreground">
                  {!primary?.model
                    ? "Choose an available default model to set the thinking level."
                    : primary.model.reasoning
                      ? "New bots start with this reasoning level."
                      : `${primary.model.name} does not support thinking.`}
                </p>
              </div>
              {primary?.model?.reasoning ? (
                <ThinkingPicker
                  value={defaults.thinkingLevel}
                  levels={primary.model.thinkingLevels}
                  save={async (level) => {
                    if (!level) return;
                    await updateDefaults(
                      { thinkingLevel: level },
                      `Default thinking is now ${thinkingNames[level]}.`,
                    );
                  }}
                  trigger={
                    <Button variant="secondary" aria-label="Default thinking">
                      Change thinking
                      <Chevron />
                    </Button>
                  }
                />
              ) : (
                <Button variant="secondary" disabled aria-label="Default thinking">
                  Change thinking
                </Button>
              )}
            </div>

            <div className="flex flex-col items-stretch gap-3 border-t border-border px-4 py-3.5 sm:flex-row sm:items-center">
              <div className="min-w-0 flex-1">
                <p className="truncate text-sm font-medium text-foreground">
                  {defaults.fallbackModelId ? `Fallback model: ${fallback?.label}` : "No fallback model"}
                </p>
                {defaults.fallbackModelId ? (
                  <p className="mt-0.5 truncate font-mono text-xs text-muted-foreground">
                    {defaults.fallbackProvider}/{defaults.fallbackModelId}
                  </p>
                ) : (
                  <p className="mt-0.5 text-xs text-muted-foreground">
                    Used automatically when a bot&apos;s primary model is unavailable or fails before
                    answering.
                  </p>
                )}
              </div>
              <ModelPicker
                override={{
                  value: defaults.fallbackModelId
                    ? { provider: defaults.fallbackProvider, modelId: defaults.fallbackModelId }
                    : null,
                  defaultName: "None",
                  clearLabel: "No fallback model",
                  save: async (selected) => {
                    await updateDefaults(
                      selected
                        ? { fallbackProvider: selected.provider, fallbackModelId: selected.id }
                        : { fallbackProvider: "", fallbackModelId: "" },
                      selected
                        ? `Default fallback model is now ${selected.name}.`
                        : "Cleared the default fallback model.",
                    );
                  },
                }}
                trigger={
                  <Button
                    variant="secondary"
                    aria-label="Default fallback model"
                    disabled={!defaults.modelId}
                  >
                    {defaults.fallbackModelId ? "Change fallback" : "Choose fallback"}
                    <Chevron />
                  </Button>
                }
              />
            </div>

            <div className="border-t border-border px-4 py-3.5">
              <div className="flex flex-col items-stretch gap-3 sm:flex-row sm:items-center">
                <div className="min-w-0 flex-1">
                  <label htmlFor="default-runner" className="text-sm font-medium text-foreground">
                    Default Runner
                  </label>
                  <p id="default-runner-hint" className="mt-0.5 text-xs text-muted-foreground">
                    {currentEnv
                      ? `${runnerOptionLabel(currentEnv)}.`
                      : missingEnv
                        ? `Configured Runner (${defaults.runnerId}) is missing.`
                        : "Runs tools and workspaces on this computer."}{" "}
                    <Link className="font-medium text-primary underline" to="/settings/runners">
                      Manage Runners
                    </Link>
                  </p>
                </div>
                <Select
                  id="default-runner"
                  aria-label="Default Runner"
                  aria-describedby="default-runner-hint"
                  aria-invalid={save.isError || missingEnv}
                  className="w-full rounded-md sm:w-[220px]"
                  value={defaults.runnerId}
                  disabled={save.isPending || runners.isPending}
                  onChange={(event) => {
                    const nextId = event.target.value;
                    const target = envList.find((env) => env.id === nextId);
                    void updateDefaults(
                      { runnerId: nextId },
                      target
                        ? `Default Runner is now ${target.name}.`
                        : "Default Runner is now this computer.",
                    ).catch(() => {});
                  }}
                >
                  <option value="">Local</option>
                  {missingEnv ? (
                    <option value={defaults.runnerId}>Missing ({defaults.runnerId})</option>
                  ) : null}
                  {envList.map((env) => (
                    <option key={env.id} value={env.id}>
                      {runnerOptionLabel(env)}
                    </option>
                  ))}
                </Select>
              </div>
              {runners.isError ? (
                <div className="mt-3">
                  <Failure title="Could not load Runners" error={runners.error} />
                </div>
              ) : null}
              {save.isError ? (
                <div className="mt-3">
                  <Failure title="Could not save bot defaults" error={save.error} />
                </div>
              ) : null}
            </div>

            {!settings.data.providers.length ? (
              <div className="border-t border-border px-4 py-3">
                <Note>
                  Add a provider first.{" "}
                  <Link className="font-medium text-primary underline" to="/settings/providers">
                    Go to Providers
                  </Link>
                </Note>
              </div>
            ) : null}
          </Panel>
        </Section>
      ) : null}
      {settings.data ? (
        <Section title="Context management">
          <Panel>
            <ContextWindowRow
              value={settings.data.contextWindow}
              placeholder="Model default"
              hint="Cap the model window in tokens for bots without an override. Leave blank to use the model default."
              save={async (contextWindow) => {
                await setContextWindow({ body: { contextWindow }, throwOnError: true });
                await queryClient.invalidateQueries({ queryKey: getSettingsQueryKey() });
              }}
            />
          </Panel>
        </Section>
      ) : null}
    </SettingsPage>
  );
}
