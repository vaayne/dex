import { useContext, type ReactNode } from "react";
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
import { cn } from "../lib/utils";
import { queryClient } from "../lib/queries";
import { ContextWindowRow } from "../components/context-window";
import { Failure, Loading } from "../components/feedback";
import { Select } from "../components/form";
import { ModelPicker } from "../components/model-picker";
import { Note, Panel, Section, ShellContext } from "../components/page";
import { SettingsPage } from "../components/settings-switcher";
import { ThemeSelect } from "../components/theme";
import { ThinkingPicker } from "../components/thinking-picker";
import { WorkspaceSettings } from "../components/workspace-settings";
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

/** One settings row: the label and help on the left, one control on the right. */
function SettingRow({
  label,
  htmlFor,
  hint,
  hintId,
  first = false,
  children,
}: {
  label: ReactNode;
  htmlFor?: string;
  hint?: ReactNode;
  hintId?: string;
  first?: boolean;
  children: ReactNode;
}) {
  return (
    <div
      className={cn(
        "flex flex-col items-stretch gap-3 px-4 py-3 sm:min-h-14 sm:flex-row sm:items-center",
        !first && "border-t border-border",
      )}
    >
      <div className="min-w-0 flex-1">
        {htmlFor ? (
          <label htmlFor={htmlFor} className="text-sm font-medium text-foreground">
            {label}
          </label>
        ) : (
          <p className="text-sm font-medium text-foreground">{label}</p>
        )}
        {hint ? (
          <p id={hintId} className="mt-0.5 text-xs text-muted-foreground">
            {hint}
          </p>
        ) : null}
      </div>
      <div className="flex shrink-0 items-center sm:justify-end">{children}</div>
    </div>
  );
}

// Pickers open a popover, but they look like the Selects in the same form.
const pickerClass =
  "flex h-9 w-full items-center justify-between gap-2 rounded-md bg-card px-3 text-left text-sm text-foreground shadow-card outline-none transition-colors hover:bg-muted/60 focus-visible:ring-2 focus-visible:ring-ring sm:w-[220px]";

const controlClass = "w-full rounded-md sm:w-[220px]";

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
    <SettingsPage page="/settings/general" title="General">
      {!nativeMobileTabs ? (
        <Section title="Appearance">
          <Panel>
            <SettingRow
              first
              label="Theme"
              htmlFor="theme"
              hint="Follow the system, or always use light or dark."
            >
              <ThemeSelect id="theme" className={controlClass} />
            </SettingRow>
            <div className="hidden lg:block">
              <SettingRow
                label="Wide reading width"
                htmlFor="wide-reading-width"
                hintId="wide-reading-width-hint"
                hint="Expand the desktop chat column from 760px to 1280px."
              >
                <Switch
                  id="wide-reading-width"
                  aria-describedby="wide-reading-width-hint"
                  checked={wide}
                  onCheckedChange={toggleChatWidth}
                />
              </SettingRow>
            </div>
          </Panel>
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
            <SettingRow
              first
              label="Default model"
              hint={
                defaults.modelId ? (
                  <span className="font-mono">
                    {defaults.provider}/{defaults.modelId}
                  </span>
                ) : (
                  "New bots start without a primary model unless you choose one."
                )
              }
            >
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
                  <button type="button" className={pickerClass} aria-label="Default model">
                    <span className="truncate">{defaults.modelId ? primary?.label : "None"}</span>
                    <Chevron />
                  </button>
                }
              />
            </SettingRow>

            <SettingRow
              label="Thinking"
              hint={
                !primary?.model
                  ? "Choose an available default model to set the thinking level."
                  : primary.model.reasoning
                    ? "New bots start with this reasoning level."
                    : `${primary.model.name} does not support thinking.`
              }
            >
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
                    <button type="button" className={pickerClass} aria-label="Default thinking">
                      <span className="truncate">{thinkingNames[defaults.thinkingLevel]}</span>
                      <Chevron />
                    </button>
                  }
                />
              ) : (
                <span className="text-sm text-muted-foreground">Not supported</span>
              )}
            </SettingRow>

            <SettingRow
              label="Fallback model"
              hint={
                defaults.fallbackModelId ? (
                  <span className="font-mono">
                    {defaults.fallbackProvider}/{defaults.fallbackModelId}
                  </span>
                ) : (
                  "Used automatically when a bot's primary model is unavailable or fails before answering."
                )
              }
            >
              {defaults.modelId ? (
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
                    <button type="button" className={pickerClass} aria-label="Default fallback model">
                      <span className="truncate">{defaults.fallbackModelId ? fallback?.label : "None"}</span>
                      <Chevron />
                    </button>
                  }
                />
              ) : (
                <span className="text-sm text-muted-foreground">Choose a default model first</span>
              )}
            </SettingRow>

            <div className="border-t border-border px-4 py-3">
              <div className="flex flex-col items-stretch gap-3 sm:min-h-8 sm:flex-row sm:items-center">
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
                  className={controlClass}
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
