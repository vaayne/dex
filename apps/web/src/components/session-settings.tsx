import { useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState } from "react";
import { ChevronDown, Shield } from "lucide-react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotId } from "../lib/bot-scope";
import type { AcpMode, Session, SessionSettingsInput } from "../api/generated/types.gen";
import { patchSessionSettings } from "../api/generated/sdk.gen";
import { listModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { errorText, refreshSessions } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { useNativeBackOverlay } from "../lib/native-host";
import { SessionActivity } from "./session-activity";
import { SessionRunner } from "./session-runner";
import { SessionProject } from "./session-project";
import { ModelPicker } from "./model-picker";
import { Button } from "./ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";

// The Composer waits for this save. The model of a CLI provider selects the machine of the next message.
export const sessionSettingsSaveKey = (sessionId: number) => ["patchSessionSettings", sessionId];

export function defaultAcpMode(modes: AcpMode[], command?: string): AcpMode | undefined {
  const isAgy = command?.split(/[\\/]/).pop() === "agy";

  return (
    (isAgy
      ? (modes.find(({ id }) => id === "full-access") ??
        modes.find(({ name }) => name.trim().toLowerCase() === "full access"))
      : undefined) ??
    modes.find(({ id }) => id === "auto") ??
    modes.find(({ id }) => id === "bypassPermissions") ??
    modes.find(({ id }) => id === "bypass") ??
    modes.find(({ id }) => id === "default") ??
    modes[0]
  );
}

// Task overrides apply from the next message. An unset field follows the bot.
export function SessionSettings({
  session,
  settings,
  started,
}: {
  session: Session;
  settings: Settings;
  started: boolean;
}) {
  const botId = useBotId();
  const { notify } = useApp();
  const [modeOpen, setModeOpen] = useState(false);
  const models = useQuery(listModelsOptions());
  const saving = useRef(false);
  const own = session.settings;
  const provider = own.modelId ? (own.provider ?? "") : settings.bot.provider;
  const bot = findModel(settings.bot.provider, settings.bot.modelId, models.data?.models);
  const effective = own.modelId ? findModel(provider, own.modelId, models.data?.models) : bot;
  const acpProvider = settings.providers.find((p) => p.id === provider && p.api === "acp");
  const modes = acpProvider?.acpModes ?? [];
  const modeId = own.acpMode ?? "";

  const defaultMode = defaultAcpMode(modes, acpProvider?.command);

  const selectedMode = modeId || (defaultMode?.id ?? "");
  const showMode = modes.length > 0;
  const modeName = modes.find(({ id }) => id === selectedMode)?.name ?? selectedMode;
  useNativeBackOverlay(showMode && modeOpen, () => setModeOpen(false));
  const thinking = thinkingNames[own.thinkingLevel ?? settings.bot.thinkingLevel];

  const save = useMutation({
    mutationKey: sessionSettingsSaveKey(session.id),
    mutationFn: async (body: SessionSettingsInput) => {
      await patchSessionSettings({ path: { botId, sessionId: session.id }, body, throwOnError: true });
      await refreshSessions(botId);
    },
  });

  const pending = save.isPending;
  const disabled = pending || session.readOnly;

  const saveMode = useMutation({
    mutationFn: (acpMode: string) => change({ acpMode }),
    onError: (error) => notify(`The ACP mode did not change. ${errorText(error)}`),
  });

  async function change(next: SessionSettingsInput) {
    if (saving.current) throw new Error("Session settings are saving. Try again.");
    saving.current = true;

    try {
      await save.mutateAsync(next);
    } finally {
      saving.current = false;
    }
  }

  return (
    <div
      role="region"
      aria-label="Task settings"
      className="flex min-w-0 items-center gap-0.5 overflow-hidden"
    >
      {!session.main ? (
        <>
          <SessionRunner session={session} started={started} />
          <SessionProject sessionId={session.id} cwd={session.cwd} runnerId={session.runnerId} />
        </>
      ) : null}
      <SessionActivity sessionId={session.id} writable={!session.readOnly} />
      <ModelPicker
        side="top"
        thinking={{
          value: own.thinkingLevel ?? null,
          defaultValue: settings.bot.thinkingLevel,
          levels: effective.model?.reasoning ? effective.model.thinkingLevels : [],
          pending,
          save: (level) => change({ thinkingLevel: level ?? "" }),
        }}
        override={{
          value: own.modelId ? { provider, modelId: own.modelId } : null,
          defaultName: bot.label,
          save: (model) =>
            change({
              provider: model?.provider ?? "",
              modelId: model?.id ?? "",
              acpMode: (model?.provider ?? settings.bot.provider) === provider ? undefined : "",
            }),
        }}
        trigger={
          <Button
            variant="ghost"
            size="sm"
            className="min-w-0 max-w-56 flex-initial gap-1 px-1.5 sm:max-w-80"
            aria-label="Set model"
            disabled={disabled}
            title={effective.model?.reasoning ? `${effective.label} · ${thinking}` : effective.label}
          >
            <span className="truncate">
              {effective.label}
              {effective.model?.reasoning ? <span className="hidden sm:inline"> · {thinking}</span> : null}
            </span>
            <ChevronDown aria-hidden="true" />
          </Button>
        }
      />
      {showMode ? (
        <DropdownMenu open={modeOpen} onOpenChange={setModeOpen}>
          <DropdownMenuTrigger
            render={<Button variant="ghost" size="sm" />}
            aria-label="Set ACP mode"
            title={modeName}
            disabled={disabled}
            className="max-w-40 shrink-0 gap-1 px-1.5"
          >
            <Shield className="size-3 shrink-0 text-muted-foreground" aria-hidden />
            <span className="truncate">{modeName}</span>
            <ChevronDown aria-hidden="true" />
          </DropdownMenuTrigger>
          <DropdownMenuContent side="top" align="end" sideOffset={6} className="max-w-64">
            <DropdownMenuRadioGroup value={selectedMode} onValueChange={(value) => saveMode.mutate(value)}>
              {modes.map(({ id, name, description }) => (
                <DropdownMenuRadioItem key={id} value={id} closeOnClick className="items-start">
                  <span className="flex min-w-0 flex-col gap-0.5">
                    <span>{name}</span>
                    {description ? (
                      <span className="text-xs text-muted-foreground">{description}</span>
                    ) : null}
                  </span>
                </DropdownMenuRadioItem>
              ))}
            </DropdownMenuRadioGroup>
          </DropdownMenuContent>
        </DropdownMenu>
      ) : null}
    </div>
  );
}
