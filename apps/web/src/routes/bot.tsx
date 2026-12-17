import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotSettings, useBotId } from "../lib/bot-scope";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Blocks, ChevronRight, KeyRound } from "lucide-react";
import {
  getBotIntegrationsOptions,
  listBotPluginsOptions,
  listModelsOptions,
  listVaultOptions,
} from "../api/generated/@tanstack/react-query.gen";

import { findModel, saveBot, thinkingNames, useBotModel } from "../lib/bot";
import { useApp } from "../lib/app-state";
import { ContextWindowRow } from "../components/context-window";
import { ModelPicker } from "../components/model-picker";
import { Failure, Loading } from "../components/feedback";
import { FramedPage, Note, Panel, Section } from "../components/page";
import { Input } from "../components/form";
import { InstructionsEditor } from "../components/instructions-editor";
import { WorkdirRow } from "../components/workdir";
import { Button } from "../components/ui/button";
import { Badge } from "../components/ui/badge";
import { cn } from "../lib/utils";
import { BotChannelsSection } from "./channels";

function WithSettings({ children }: { children: (settings: Settings) => React.ReactNode }) {
  const botId = useBotId();
  const settings = useBotSettings(botId);

  return settings.isPending ? (
    <Loading />
  ) : settings.isError ? (
    <div className="px-5 py-8 sm:px-8">
      <Failure title="Could not load settings" error={settings.error} retry={() => void settings.refetch()} />
    </div>
  ) : (
    children(settings.data)
  );
}

export function BotPage() {
  const botId = useBotId();
  const saved = useBotSettings(botId);
  const models = useQuery(listModelsOptions());
  const model = useBotModel(saved.data);

  const fallback = saved.data
    ? findModel(saved.data.bot.fallbackProvider, saved.data.bot.fallbackModelId, models.data?.models)
    : undefined;

  return (
    <FramedPage
      title="Bot settings"
      description={`Profile, instructions, channels, and capabilities for ${saved.data?.bot.name ?? "this bot"}.`}
      badge={
        model && !model.ok && !fallback?.ok ? (
          <Badge variant="secondary" className="h-5 bg-orange-tint px-2 text-xs text-orange">
            No available model
          </Badge>
        ) : null
      }
    >
      <WithSettings>{(settings) => <Bot settings={settings} />}</WithSettings>
    </FramedPage>
  );
}

function Bot({ settings }: { settings: Settings }) {
  const botId = useBotId();
  const { notify } = useApp();
  const models = useQuery(listModelsOptions());
  const model = useBotModel(settings);

  const fallback = findModel(
    settings.bot.fallbackProvider,
    settings.bot.fallbackModelId,
    models.data?.models,
  );

  const provider = settings.providers.find((p) => p.id === settings.bot.provider);

  return (
    <>
      <Section title="Profile" caption="A change applies from the next message.">
        <Panel>
          <NameRow name={settings.bot.name} />
          <div className="flex flex-wrap items-center gap-3 border-t border-border px-4 py-3.5">
            <div className="min-w-0 flex-1">
              <p
                className={cn("truncate text-sm font-medium", model?.ok ? "text-foreground" : "text-orange")}
              >
                {settings.bot.modelId ? model?.label : "No model chosen"}
              </p>
              {settings.bot.modelId ? (
                <p className="mt-0.5 truncate font-mono text-xs text-muted-foreground">
                  {settings.bot.provider}/{settings.bot.modelId}
                  {model?.model?.reasoning ? ` · ${thinkingNames[settings.bot.thinkingLevel]}` : ""}
                </p>
              ) : (
                <p className="mt-0.5 text-xs text-muted-foreground">
                  dex cannot answer until you choose one.
                </p>
              )}
            </div>
            <ModelPicker
              trigger={
                <Button variant="secondary">
                  {settings.bot.modelId ? "Change model" : "Choose model"}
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
                </Button>
              }
            />
          </div>
          {!model?.ok && settings.bot.modelId ? (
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
          {!settings.providers.length ? (
            <div className="border-t border-border px-4 py-3">
              <Note>
                Add a provider first.{" "}
                <Link className="font-medium text-primary underline" to="/settings/providers">
                  Go to Providers
                </Link>
              </Note>
            </div>
          ) : null}
          <div className="flex flex-wrap items-center gap-3 border-t border-border px-4 py-3.5">
            <div className="min-w-0 flex-1">
              <p
                className={cn(
                  "truncate text-sm font-medium",
                  settings.bot.fallbackModelId && !fallback.ok ? "text-orange" : "text-foreground",
                )}
              >
                {settings.bot.fallbackModelId ? `Fallback: ${fallback.label}` : "No fallback model"}
              </p>
              {settings.bot.fallbackModelId ? (
                <p className="mt-0.5 truncate font-mono text-xs text-muted-foreground">
                  {settings.bot.fallbackProvider}/{settings.bot.fallbackModelId}
                </p>
              ) : (
                <p className="mt-0.5 text-xs text-muted-foreground">
                  Used automatically when the primary model is unavailable or fails before answering.
                </p>
              )}
            </div>
            <ModelPicker
              override={{
                value: settings.bot.fallbackModelId
                  ? {
                      provider: settings.bot.fallbackProvider,
                      modelId: settings.bot.fallbackModelId,
                    }
                  : null,
                defaultName: "None",
                clearLabel: "No fallback model",
                save: async (selected) => {
                  await saveBot(botId, (bot) => ({
                    ...bot,
                    fallbackProvider: selected?.provider ?? "",
                    fallbackModelId: selected?.id ?? "",
                  }));
                  notify(
                    selected
                      ? `Fallback model is now ${selected.name}. It applies from the next message.`
                      : "Cleared the fallback model.",
                  );
                },
              }}
              trigger={
                <Button variant="secondary" aria-label="Fallback model" disabled={!settings.bot.modelId}>
                  {settings.bot.fallbackModelId ? "Change fallback" : "Choose fallback"}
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
                </Button>
              }
            />
          </div>
          <ContextWindowRow
            key={botId}
            className="border-t border-border"
            value={settings.bot.contextWindow}
            placeholder={
              settings.contextWindow === undefined
                ? "Model default (global)"
                : `${settings.contextWindow.toLocaleString()} tokens (global)`
            }
            hint="Cap the model window in tokens for this bot. Leave blank to follow the global setting."
            save={(contextWindow) => saveBot(botId, (bot) => ({ ...bot, contextWindow }))}
          />
          <WorkdirRow botId={botId} workdir={settings.bot.workdir} />
        </Panel>
      </Section>
      <div id="instructions">
        <Section
          title="Instructions"
          caption="Adds to this bot's system prompt. Changes apply from the next message."
        >
          <Panel className="p-1">
            <InstructionsEditor saved={settings.bot.instructions} rows={10} />
          </Panel>
        </Section>
      </div>
      <BotChannelsSection />
      <CapabilitiesSection />
      <Section
        title="Delete"
        caption="Deletion permanently removes this Bot and its private data. Shared Artifacts stay."
      >
        <p className="text-sm text-muted-foreground">
          {botId === "default"
            ? "The default Bot cannot be deleted."
            : "Ask the default Bot in Main to delete this Bot, then approve the confirmation question."}
        </p>
        {botId !== "default" ? (
          <Link className="mt-2 inline-block text-sm underline" to="/b/$botId" params={{ botId: "default" }}>
            Open default Bot Main
          </Link>
        ) : null}
      </Section>
    </>
  );
}

function CapabilitiesSection() {
  const botId = useBotId();
  const integrations = useQuery(getBotIntegrationsOptions({ path: { botId } }));
  const plugins = useQuery(listBotPluginsOptions({ path: { botId } }));
  const vault = useQuery(listVaultOptions({ path: { botId } }));

  const skillCount = integrations.data?.skills.length ?? 0;
  const mcpCount = integrations.data?.servers.length ?? 0;
  const pluginCount = (plugins.data?.plugins ?? []).filter((item) => item.selected).length;

  const summaryParts = [
    skillCount ? `${skillCount} ${skillCount === 1 ? "skill" : "skills"}` : "",
    mcpCount ? `${mcpCount} MCP` : "",
    pluginCount ? `${pluginCount} ${pluginCount === 1 ? "plugin" : "plugins"}` : "",
  ].filter(Boolean);

  const botSecretCount = (vault.data ?? []).filter((entry) => entry.scope === "agent").length;
  const sharedSecretCount = (vault.data ?? []).filter((entry) => entry.scope === "dex").length;

  const secretParts = [
    botSecretCount ? `${botSecretCount} bot` : "",
    sharedSecretCount ? `${sharedSecretCount} shared` : "",
  ].filter(Boolean);

  return (
    <Section title="Capabilities" caption="Effective skills, MCP servers, plugin tools, and Bot secrets.">
      <Panel>
        <div className="divide-y divide-border">
          <Link
            to="/b/$botId/integrations"
            params={{ botId }}
            className="flex flex-wrap items-center gap-3 px-4 py-3 hover:bg-accent/50"
          >
            <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground shadow-card">
              <Blocks size={16} aria-hidden />
            </span>
            <span className="min-w-0 flex-1">
              <span className="block text-sm font-medium text-foreground">Integrations</span>
              <span className="block text-xs text-muted-foreground">
                Skills, MCP servers, and plugin tools for this bot.
              </span>
            </span>
            {summaryParts.length ? (
              <span className="text-xs text-muted-foreground">{summaryParts.join(" · ")}</span>
            ) : null}
            <ChevronRight size={16} className="shrink-0 text-muted-foreground" aria-hidden />
          </Link>
          <Link
            to="/b/$botId/secrets"
            params={{ botId }}
            className="flex flex-wrap items-center gap-3 px-4 py-3 hover:bg-accent/50"
          >
            <span className="flex size-8 shrink-0 items-center justify-center rounded-lg bg-muted text-muted-foreground shadow-card">
              <KeyRound size={16} aria-hidden />
            </span>
            <span className="min-w-0 flex-1">
              <span className="block text-sm font-medium text-foreground">Secrets</span>
              <span className="block text-xs text-muted-foreground">
                Inherited shared secrets and Bot-specific overrides.
              </span>
            </span>
            {secretParts.length ? (
              <span className="text-xs text-muted-foreground">{secretParts.join(" · ")}</span>
            ) : null}
            <ChevronRight size={16} className="shrink-0 text-muted-foreground" aria-hidden />
          </Link>
        </div>
      </Panel>
    </Section>
  );
}

function NameRow({ name }: { name: string }) {
  const botId = useBotId();
  const [draft, setDraft] = useState<string | null>(null);
  const value = draft ?? name;

  const save = useMutation({
    mutationFn: (nextName: string) => saveBot(botId, (bot) => ({ ...bot, name: nextName })),
    onSuccess: () => setDraft(null),
  });

  function submit() {
    if (value.trim() === name) {
      setDraft(null);

      return;
    }

    if (!save.isPending) save.mutate(value);
  }

  return (
    <div className="px-4 py-3.5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <label htmlFor="bot-name" className="text-sm font-medium text-foreground">
            Name
          </label>
          <p id="bot-name-hint" className="mt-0.5 text-xs text-muted-foreground">
            Shown in the sidebar and the composer.
          </p>
        </div>
        <Input
          id="bot-name"
          aria-describedby="bot-name-hint"
          aria-invalid={save.isError}
          className="w-full sm:w-[220px]"
          value={value}
          disabled={save.isPending}
          onChange={(event) => setDraft(event.target.value)}
          onBlur={submit}
          onKeyDown={(event) => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing) event.currentTarget.blur();
          }}
        />
      </div>
      {save.isError ? (
        <div className="mt-3">
          <Failure title="Could not save name" error={save.error} />
        </div>
      ) : null}
    </div>
  );
}
