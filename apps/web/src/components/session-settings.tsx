import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState, type RefObject } from "react";
import { ChevronDown, Cpu, Folder, Shield } from "lucide-react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotId } from "../lib/bot-scope";
import type { AcpMode, AcpUsage, Item, Session, SessionSettingsInput } from "../api/generated/types.gen";
import { patchSessionSettings } from "../api/generated/sdk.gen";
import { listModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { errorText, refreshSessions } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { AdaptiveOverlay } from "./dialog";
import { SessionRunner } from "./session-runner";
import { folderName, ProjectBrowser } from "./session-project";
import { ModelPicker } from "./model-picker";
import { Button } from "./ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from "./ui/dropdown-menu";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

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
          className="h-7 min-w-0 max-w-56 shrink gap-1 rounded-md px-1.5 text-xs text-muted-foreground hover:text-foreground sm:max-w-80 max-sm:min-h-11 pointer-coarse:h-11 pointer-coarse:min-w-11"
          aria-label="Set model"
          disabled={pending}
          title={effective.model?.reasoning ? `${effective.label} · ${thinking}` : effective.label}
        >
          <span className="truncate font-medium text-foreground">{effective.label}</span>
          {effective.model?.reasoning ? (
            <span className="shrink-0 text-muted-foreground">· {thinking}</span>
          ) : null}
          <ChevronDown className="size-3.5 shrink-0 text-muted-foreground" aria-hidden="true" />
        </Button>
      }
    />
  );
}

export function SessionLocationTrigger({
  triggerRef,
  session,
  runnerName,
  quiet,
  open,
  onOpen,
}: {
  triggerRef: RefObject<HTMLButtonElement | null>;
  session: Session;
  runnerName: string;
  quiet: boolean;
  open: boolean;
  onOpen: () => void;
}) {
  const cwd = session.cwd;
  const title = cwd ? `${runnerName} / ${cwd}` : runnerName;

  return (
    <Button
      ref={triggerRef}
      type="button"
      variant="ghost"
      size="sm"
      aria-label="Session location"
      aria-expanded={open}
      title={title}
      onClick={onOpen}
      className={cn(
        "h-6 min-w-11 max-w-full shrink justify-start @lg/composer:max-w-max @lg/composer:flex-1 gap-1 rounded-md px-1.5 text-xs hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11",
        quiet ? "text-muted-foreground/75" : "text-muted-foreground",
      )}
    >
      {cwd ? (
        <Folder className="size-3.5 shrink-0" aria-hidden />
      ) : (
        <Cpu className="size-3.5 shrink-0" aria-hidden />
      )}
      <span className="min-w-0 truncate">
        {runnerName}
        {cwd ? (
          <>
            <span className="mx-1 opacity-60">/</span>
            <span className="text-foreground">{folderName(cwd)}</span>
          </>
        ) : null}
      </span>
      {session.runnerEditable ? <ChevronDown className="size-3 shrink-0 opacity-70" aria-hidden /> : null}
    </Button>
  );
}

export function SessionLocationDialog({
  session,
  settings,
  pending,
  triggerRef,
  onClose,
}: {
  session: Session;
  settings: Settings;
  pending: boolean;
  triggerRef: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  return (
    <AdaptiveOverlay
      title="Session location"
      description="Choose the Runner and working directory for this session."
      pending={pending}
      onClose={onClose}
      finalFocus={() => (triggerRef.current?.offsetWidth ? triggerRef.current : null)}
      footer={
        <Button type="button" variant="ghost" size="sm" disabled={pending} onClick={onClose}>
          Close
        </Button>
      }
    >
      <SessionRunner session={session} botRunnerId={settings.bot.runnerId} pending={pending} />
      <div className="space-y-1.5 border-t border-border pt-3">
        <span className="text-xs font-medium">Project directory</span>
        <ProjectBrowser
          key={session.runnerId}
          sessionId={session.id}
          cwd={session.cwd}
          runnerId={session.runnerId}
          pending={pending}
          onSaved={onClose}
        />
      </div>
    </AdaptiveOverlay>
  );
}

export function SessionAcpMode({
  session,
  settings,
  pending: settingsPending,
}: {
  session: Session;
  settings: Settings;
  pending: boolean;
}) {
  const { change, pending } = useSettingsSave(session);
  const { notify } = useApp();
  const [modeOpen, setModeOpen] = useState(false);
  const own = session.settings;
  const provider = own.modelId ? (own.provider ?? "") : settings.bot.provider;

  const acpProvider = settings.providers.find(
    (p) => p.id === provider && (p.api === "acp" || p.api === "oar"),
  );

  const modes = acpProvider?.acpModes ?? [];
  const selectedMode = own.acpMode || (defaultAcpMode(modes, acpProvider?.command)?.id ?? "");
  const showMode = modes.length > 0;
  const modeName = modes.find(({ id }) => id === selectedMode)?.name ?? selectedMode;

  useNativeBackOverlay(showMode && modeOpen, () => setModeOpen(false));

  const saveMode = useMutation({
    mutationFn: (acpMode: string) => change({ acpMode }),
    onError: (error) => notify(`The ACP mode did not change. ${errorText(error)}`),
  });

  if (!showMode) return null;

  return (
    <DropdownMenu open={modeOpen} onOpenChange={setModeOpen}>
      <DropdownMenuTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="h-6 min-w-11 max-w-28 shrink-0 gap-1 rounded-md px-1.5 text-xs text-muted-foreground hover:text-foreground sm:max-w-40 max-sm:min-h-11 pointer-coarse:min-h-11"
          />
        }
        aria-label="Set ACP mode"
        title={modeName}
        disabled={pending || settingsPending}
      >
        <Shield className="size-3 shrink-0" aria-hidden />
        <span className="truncate">{modeName}</span>
        <ChevronDown className="size-3 shrink-0 opacity-70" aria-hidden="true" />
      </DropdownMenuTrigger>
      <DropdownMenuContent side="top" align="end" sideOffset={6} className="max-w-64">
        <DropdownMenuRadioGroup value={selectedMode} onValueChange={(value) => saveMode.mutate(value)}>
          {modes.map(({ id, name, description }) => (
            <DropdownMenuRadioItem key={id} value={id} closeOnClick className="items-start">
              <span className="flex min-w-0 flex-col gap-0.5">
                <span>{name}</span>
                {description ? <span className="text-xs text-muted-foreground">{description}</span> : null}
              </span>
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

const compactCount = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const clampPct = (used: number, size: number) => Math.min(100, Math.max(0, Math.round((100 * used) / size)));

export function resolveContextUsage(
  isAcp: boolean,
  items: Item[],
  acpUsage?: AcpUsage,
  contextWindow?: number,
) {
  if (isAcp) {
    if (!acpUsage || acpUsage.size <= 0) return null;
    const { used, size, cost } = acpUsage;

    return { used, size, pct: clampPct(used, size), cost, estimated: false };
  }

  if (!contextWindow || contextWindow <= 0) return null;

  for (let i = items.length - 1; i >= 0; i -= 1) {
    const item = items[i];

    if (item.kind === "boundary" && (item.boundary === "reset" || item.boundary === "compaction")) break;

    if (item.kind === "assistant" && item.usage) {
      const used = item.usage.contextTokens ?? item.usage.input + item.usage.output;

      return used > 0
        ? { used, size: contextWindow, pct: clampPct(used, contextWindow), estimated: true }
        : null;
    }
  }

  return null;
}

function contextTone(pct: number) {
  if (pct >= 90) return { text: "text-red", bar: "bg-red" };

  if (pct >= 75) return { text: "text-orange", bar: "bg-orange" };

  return { text: "text-muted-foreground", bar: "bg-foreground" };
}

export function ContextRingIcon({ pct }: { pct: number }) {
  return (
    <svg
      viewBox="0 0 18 18"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      className={cn("size-4 -rotate-90", contextTone(pct).text)}
      aria-hidden
    >
      <circle cx="9" cy="9" r="6.5" className="opacity-20" />
      <circle
        cx="9"
        cy="9"
        r="6.5"
        pathLength={100}
        strokeLinecap="round"
        strokeDasharray={100}
        strokeDashoffset={100 - pct}
      />
    </svg>
  );
}

export function ContextRing({
  usage,
  onCompact,
}: {
  usage: NonNullable<ReturnType<typeof resolveContextUsage>>;
  onCompact?: () => void;
}) {
  const [open, setOpen] = useState(false);

  useNativeBackOverlay(open, () => setOpen(false));

  const tone = contextTone(usage.pct);
  const count = (n: number) => compactCount.format(n).replace(/K$/, "k");
  const summary = `${count(usage.used)} / ${count(usage.size)} tokens`;

  const price =
    usage.cost && /^[A-Z]{3}$/i.test(usage.cost.currency)
      ? new Intl.NumberFormat("en-US", {
          style: "currency",
          currency: usage.cost.currency.toUpperCase(),
        }).format(usage.cost.amount)
      : null;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger
        render={
          <Button
            type="button"
            variant="ghost"
            size="icon-xs"
            className="ml-auto size-6 shrink-0 rounded-full hover:bg-accent max-sm:size-11 pointer-coarse:size-11"
          />
        }
        aria-label={`Context usage: ${usage.pct}%`}
        title={`${summary} (${usage.pct}%)`}
      >
        <ContextRingIcon pct={usage.pct} />
      </PopoverTrigger>
      <PopoverContent
        side="top"
        align="end"
        sideOffset={6}
        aria-label="Context usage"
        className="w-60 gap-2 rounded-xl p-3 shadow-raised"
      >
        <div className="flex items-baseline justify-between gap-2 text-xs font-medium">
          <span className="text-foreground">Context</span>
          <span className={cn("tabular-nums", tone.text)}>{usage.pct}%</span>
        </div>
        <div className="h-1.5 overflow-hidden rounded-full bg-muted">
          <div
            className={cn("h-full rounded-full transition-all", tone.bar)}
            style={{ width: `${usage.pct}%` }}
          />
        </div>
        <p className="text-xs text-muted-foreground tabular-nums">
          {summary}
          {usage.estimated ? " · Estimated" : null}
        </p>
        {price ? <p className="text-xs text-muted-foreground tabular-nums">Cost {price}</p> : null}
        {onCompact ? (
          <div className="border-t border-border pt-2">
            <Button
              type="button"
              variant="secondary"
              size="xs"
              className="w-full max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={() => {
                setOpen(false);
                onCompact();
              }}
            >
              Compact context
            </Button>
          </div>
        ) : null}
      </PopoverContent>
    </Popover>
  );
}
