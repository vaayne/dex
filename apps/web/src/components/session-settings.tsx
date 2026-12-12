import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState, type ReactNode } from "react";
import { ChevronDown, Settings as SettingsIcon, Shield } from "lucide-react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotId } from "../lib/bot-scope";
import type { AcpMode, Session, SessionSettingsInput } from "../api/generated/types.gen";
import { patchSessionSettings } from "../api/generated/sdk.gen";
import { listModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { errorText, refreshSessions } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { useNativeBackOverlay } from "../lib/native-host";
import { SessionRunner } from "./session-runner";
import { SessionProject } from "./session-project";
import { ModelPicker } from "./model-picker";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";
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
function useSettingsSave(session: Session) {
  const botId = useBotId();
  const saving = useRef(false);
  const mutationKey = sessionSettingsSaveKey(session.id);
  const pending = useIsMutating({ mutationKey }) > 0;

  const save = useMutation({
    mutationKey,
    mutationFn: async (body: SessionSettingsInput) => {
      await patchSessionSettings({ path: { botId, sessionId: session.id }, body, throwOnError: true });
      await refreshSessions(botId);
    },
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

  return { change, pending };
}

export function SessionModel({ session, settings }: { session: Session; settings: Settings }) {
  const { change, pending } = useSettingsSave(session);
  const models = useQuery(listModelsOptions());
  const own = session.settings;
  const provider = own.modelId ? (own.provider ?? "") : settings.bot.provider;
  const bot = findModel(settings.bot.provider, settings.bot.modelId, models.data?.models);
  const effective = own.modelId ? findModel(provider, own.modelId, models.data?.models) : bot;
  const thinking = thinkingNames[own.thinkingLevel ?? settings.bot.thinkingLevel];

  return (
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
          className="min-w-0 max-w-56 shrink gap-1 px-1.5 sm:max-w-80 pointer-coarse:h-11 pointer-coarse:min-w-11"
          aria-label="Set model"
          disabled={pending || session.readOnly}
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
  );
}

export function SessionSettings({
  session,
  settings,
  open,
  onOpenChange,
  pending,
  usage,
}: {
  session: Session;
  settings: Settings;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  pending: boolean;
  usage?: string;
}) {
  const trigger = useRef<HTMLButtonElement>(null);
  const restoreFocus = useRef(false);

  useNativeBackOverlay(open, () => {
    if (!pending) {
      restoreFocus.current = true;
      onOpenChange(false);
      trigger.current?.focus();
    }
  });

  return (
    <Popover
      open={open}
      modal={false}
      onOpenChange={(next, event) => {
        if (!next && pending) {
          event.cancel();

          return;
        }

        restoreFocus.current = !next && event.reason === "escape-key";
        onOpenChange(next);
      }}
      onOpenChangeComplete={(next) => {
        if (!next && restoreFocus.current) trigger.current?.focus();
      }}
    >
      <PopoverTrigger
        render={
          <Button
            ref={trigger}
            type="button"
            variant="ghost"
            size="icon-sm"
            className="rounded-md text-muted-foreground max-sm:size-11 pointer-coarse:size-11"
            aria-label="Session settings"
            title="Session settings"
          >
            <SettingsIcon className="size-4" aria-hidden />
          </Button>
        }
      />
      <PopoverContent
        aria-label="Session settings"
        finalFocus={() => (restoreFocus.current ? trigger.current : false)}
        side="top"
        align="start"
        sideOffset={6}
        className="max-h-[min(34rem,65dvh,var(--available-height))] w-96 max-w-[calc(100vw-2rem)] gap-0 overflow-y-auto overscroll-contain rounded-xl p-0"
      >
        {open && (
          <SettingsRows session={session} settings={settings} pending={pending}>
            {usage && <p className="text-xs text-muted-foreground tabular-nums">{usage}</p>}
          </SettingsRows>
        )}
      </PopoverContent>
    </Popover>
  );
}

function SettingsRows({
  session,
  settings,
  pending: settingsPending,
  children,
}: {
  session: Session;
  settings: Settings;
  pending: boolean;
  children?: ReactNode;
}) {
  const { change, pending } = useSettingsSave(session);
  const { notify } = useApp();
  const [modeOpen, setModeOpen] = useState(false);
  const own = session.settings;
  const provider = own.modelId ? (own.provider ?? "") : settings.bot.provider;
  const acpProvider = settings.providers.find((p) => p.id === provider && p.api === "acp");
  const modes = acpProvider?.acpModes ?? [];
  const selectedMode = own.acpMode || (defaultAcpMode(modes, acpProvider?.command)?.id ?? "");
  const showMode = modes.length > 0;
  const modeName = modes.find(({ id }) => id === selectedMode)?.name ?? selectedMode;
  useNativeBackOverlay(showMode && modeOpen, () => setModeOpen(false));

  const saveMode = useMutation({
    mutationFn: (acpMode: string) => change({ acpMode }),
    onError: (error) => notify(`The ACP mode did not change. ${errorText(error)}`),
  });

  return (
    <div role="region" aria-label="Task settings" className="divide-y divide-border px-3 [&>*]:py-2">
      <SessionRunner session={session} botRunnerId={settings.bot.runnerId} pending={settingsPending} />
      <SessionProject
        sessionId={session.id}
        cwd={session.cwd}
        runnerId={session.runnerId}
        pending={settingsPending}
      />
      {showMode && (
        <div className="flex items-center justify-between gap-3">
          <span className="text-xs font-medium">ACP mode</span>
          <DropdownMenu open={modeOpen} onOpenChange={setModeOpen}>
            <DropdownMenuTrigger
              render={
                <Button
                  variant="ghost"
                  size="sm"
                  className="h-7 max-w-28 gap-1 px-1.5 text-xs text-muted-foreground sm:max-w-40 pointer-coarse:h-11 pointer-coarse:min-w-11"
                />
              }
              aria-label="Set ACP mode"
              title={modeName}
              disabled={pending || settingsPending}
            >
              <Shield className="size-3 shrink-0" aria-hidden />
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
        </div>
      )}
      {children}
    </div>
  );
}
