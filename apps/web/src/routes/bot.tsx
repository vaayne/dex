import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotSettings, useBotId } from "../lib/bot-scope";
import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";
import {
  getBotIntegrationsOptions,
  getHealthOptions,
  listOwnedResourcesOptions,
  listBotPluginToolsOptions,
  listModelsOptions,
} from "../api/generated/@tanstack/react-query.gen";

import { findModel, saveBot, useBotModel } from "../lib/bot";
import { ModelSettings } from "../components/model-settings";
import { Failure, Loading } from "../components/feedback";
import { FramedPage, Panel, Section } from "../components/page";
import { Input } from "../components/form";
import { InstructionsEditor } from "../components/instructions-editor";
import { Badge } from "../components/ui/badge";

import { BotAvatarSettings } from "../components/bot-avatar-settings";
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
  const owned = useQuery(listOwnedResourcesOptions());
  const editable = owned.data?.resources.some((item) => item.kind === "bot" && item.id === botId);

  const models = useQuery(listModelsOptions());
  const model = useBotModel(saved.data);

  const fallback = saved.data
    ? findModel(saved.data.bot.fallbackProvider, saved.data.bot.fallbackModelId, models.data?.models)
    : undefined;

  return (
    <FramedPage
      titleInBotBreadcrumb
      title="Bot settings"

      badge={
        model && !model.ok && !fallback?.ok ? (
          <Badge variant="secondary" className="h-5 bg-orange-tint px-2 text-xs text-orange">
            No available model
          </Badge>
        ) : null
      }
    >
      {editable ? (
        <WithSettings>{(settings) => <Bot settings={settings} />}</WithSettings>
      ) : owned.isSuccess ? (
        <>
          <BotChannelsSection />
          <CapabilitiesSection bot={saved.data?.bot} />
        </>
      ) : owned.isError ? (
        <Failure error={owned.error} />
      ) : (
        <Loading />
      )}
    </FramedPage>
  );
}

function Bot({ settings }: { settings: Settings }) {
  const botId = useBotId();

  return (
    <>
      <div className="pb-5">
        <Panel>
          <BotAvatarSettings bot={settings.bot} />
          <div className="border-t border-border">
            <NameRow name={settings.bot.name} />
          </div>
          <div className="border-t border-border">
            <ModelSettings key={botId} settings={settings} />
          </div>
        </Panel>
        <p className="mt-1 text-xs text-muted-foreground">
          {botId === "default"
            ? "Models and workdir also set defaults. Context applies only to this Bot."
            : "Applies from the next message."}
        </p>
      </div>
      <div id="instructions">
        <Section title="Instructions" caption="Applies to all sessions of this Bot from the next message.">
          <Panel className="p-1">
            <InstructionsEditor saved={settings.bot} />
          </Panel>
        </Section>
      </div>
      <BotChannelsSection />
      <CapabilitiesSection bot={settings.bot} />
      <Section
        title="Delete"
        caption={
          botId !== "default"
            ? "Deletion permanently removes this Bot and its private data. Shared Artifacts stay."
            : undefined
        }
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

function CapabilitiesSection({ bot }: { bot?: Settings["bot"] }) {
  const botId = useBotId();
  const integrations = useQuery(getBotIntegrationsOptions({ path: { botId } }));
  const health = useQuery(getHealthOptions());

  const plugins = useQuery({
    ...listBotPluginToolsOptions({ path: { botId } }),
    enabled: health.data?.role === "admin",
  });

  const skillCount = integrations.data?.skills.length ?? 0;
  const mcpCount = integrations.data?.servers.length ?? 0;
  const toolCount = (plugins.data?.tools ?? []).filter((item) => item.selected).length;
  const enabledAutomations = bot?.activity?.enabledAutomations ?? 0;
  const automationFailed = Boolean(bot?.activity?.automationFailed);

  const summaryParts = [
    skillCount ? `${skillCount} ${skillCount === 1 ? "skill" : "skills"}` : "",
    mcpCount ? `${mcpCount} MCP` : "",
    toolCount ? `${toolCount} ${toolCount === 1 ? "plugin tool" : "plugin tools"}` : "",
  ].filter(Boolean);

  return (
    <div className="pb-5">
      <Panel>
        <Link
          to="/b/$botId/integrations"
          params={{ botId }}
          className="flex min-h-[52px] flex-wrap items-center gap-3 px-4 py-3 hover:bg-accent/50 dex-touch:min-h-dex-row"
        >
          <span className="flex-1 text-sm font-medium">Integrations</span>
          {summaryParts.length ? (
            <span className="text-xs text-muted-foreground">{summaryParts.join(" · ")}</span>
          ) : null}
          <ChevronRight size={16} className="shrink-0 text-muted-foreground" aria-hidden />
        </Link>
        <Link
          to="/automations"
          search={{ bot: botId }}
          className="flex min-h-[52px] flex-wrap items-center gap-3 border-t border-border px-4 py-3 hover:bg-accent/50 dex-touch:min-h-dex-row"
        >
          <span className="flex-1 text-sm font-medium">Automations</span>
          {automationFailed ? (
            <span className="size-2 shrink-0 rounded-full bg-red-solid" aria-label="Latest run failed" />
          ) : null}
          {enabledAutomations > 0 ? (
            <span className="text-xs text-muted-foreground">{enabledAutomations} enabled</span>
          ) : null}
          <ChevronRight size={16} className="shrink-0 text-muted-foreground" aria-hidden />
        </Link>
      </Panel>
    </div>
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
        </div>
        <Input
          id="bot-name"

          aria-invalid={save.isError}
          className="w-1/2 max-sm:min-h-11 sm:w-[220px]"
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
