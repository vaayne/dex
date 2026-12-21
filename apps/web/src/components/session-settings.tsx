import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { useRef, useState, type RefObject } from "react";
import { Cpu, Folder } from "lucide-react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotId } from "../lib/bot-scope";
import type { CliUsage, Item, Session, SessionSettingsInput } from "../api/generated/types.gen";
import { patchSessionSettings } from "../api/generated/sdk.gen";
import { listModelsOptions, getSessionCliRuntimeOptions } from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { refreshSessions } from "../lib/queries";
import { useNativeBackOverlay } from "../lib/native-host";
import { cn } from "../lib/utils";
import { WorkdirDialog } from "./workdir";
import { sessionRunnerSaveKey, saveSessionLocation } from "./session-runner";
import { folderName } from "./session-project";
import { ModelPicker } from "./model-picker";
import { Button } from "./ui/button";
import { Popover, PopoverContent, PopoverTrigger } from "./ui/popover";

// The Composer waits for this save. The model of a CLI provider selects the machine of the next message.
export const sessionSettingsSaveKey = (sessionId: number) => ["patchSessionSettings", sessionId];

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
  const thinking = thinkingNames[own.thinkingLevel ?? (own.modelId ? "" : settings.bot.thinkingLevel)];

  return (
    <ModelPicker
      side="top"
      override={{
        thinkingLevel: own.thinkingLevel ?? "",
        value: own.modelId ? { provider, modelId: own.modelId } : null,
        defaultName: bot.label,
        save: (model, thinkingLevel) =>
          change({
            provider: model?.provider ?? "",
            modelId: model?.id ?? "",
            thinkingLevel,
          }),
      }}
      trigger={
        <Button
          variant="ghost"
          size="sm"
          className="h-8 min-w-11 max-w-[55%] shrink gap-1 rounded-md px-1.5 text-xs text-muted-foreground hover:text-foreground max-sm:min-h-11 pointer-coarse:h-11 pointer-coarse:min-w-11"
          aria-label="Set model"
          disabled={pending}
          title={effective.model?.reasoning ? `${effective.label} · ${thinking}` : effective.label}
        >
          <span className="truncate font-medium text-foreground">{effective.label}</span>
          {effective.model?.reasoning ? (
            <span className="shrink-0 text-muted-foreground">· {thinking}</span>
          ) : null}
        </Button>
      }
    />
  );
}

export function SessionLocationTrigger({
  triggerRef,
  cwd,
  runnerName,
  quiet,
  open,
  onOpen,
}: {
  triggerRef: RefObject<HTMLButtonElement | null>;
  cwd: string;
  runnerName: string;
  quiet: boolean;
  open: boolean;
  onOpen: () => void;
}) {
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
        "h-8 min-w-11 max-w-full flex-1 justify-start @lg/composer:max-w-max gap-1 rounded-md px-1.5 text-xs hover:text-foreground max-sm:min-h-11 pointer-coarse:min-h-11",
        quiet ? "text-muted-foreground/75" : "text-muted-foreground",
      )}
    >
      {cwd ? (
        <Folder className="size-3.5 shrink-0" aria-hidden />
      ) : (
        <Cpu className="size-3.5 shrink-0" aria-hidden />
      )}
      {cwd ? <span className="hidden max-w-[45%] truncate @2xl/composer:block">{runnerName} /</span> : null}
      <span className="min-w-0 truncate">{cwd ? folderName(cwd) : runnerName}</span>
    </Button>
  );
}

export function SessionLocationDialog({
  session,
  settings,
  triggerRef,
  onClose,
}: {
  session: Session;
  settings: Settings;
  triggerRef: RefObject<HTMLButtonElement | null>;
  onClose: () => void;
}) {
  const botId = useBotId();
  const [preview] = useState(() => ({ session, botWorkdir: settings.bot.workdir }));

  return (
    <WorkdirDialog
      mode="session"
      botId={botId}
      workdir={{ runnerId: preview.session.runnerId ?? "", path: preview.session.cwd ?? "" }}
      botWorkdir={preview.botWorkdir}
      locked={!session.runnerEditable}
      providerId={session.settings.modelId ? (session.settings.provider ?? "") : settings.bot.provider}
      mutationKey={sessionRunnerSaveKey(session.id)}
      onSave={(next) => saveSessionLocation(botId, preview.session, preview.botWorkdir, next)}
      onClose={onClose}
      finalFocus={() => (triggerRef.current?.offsetWidth ? triggerRef.current : null)}
    />
  );
}

const compactCount = new Intl.NumberFormat("en-US", { notation: "compact", maximumFractionDigits: 1 });
const clampPct = (used: number, size: number) => Math.min(100, Math.max(0, Math.round((100 * used) / size)));

export function resolveContextUsage(
  isCli: boolean,
  items: Item[],
  cliUsage?: CliUsage,
  contextWindow?: number,
) {
  if (isCli) {
    if (!cliUsage || cliUsage.size <= 0) return null;
    const { used, size } = cliUsage;

    return { used, size, pct: clampPct(used, size), estimated: false };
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
  if (pct >= 90) return { text: "text-red", bar: "bg-red-solid" };

  if (pct >= 75) return { text: "text-orange", bar: "bg-orange-solid" };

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
  botId,
  sessionId,
  isCli = false,
}: {
  usage: NonNullable<ReturnType<typeof resolveContextUsage>>;
  onCompact?: () => void;
  botId?: string;
  sessionId?: number;
  isCli?: boolean;
}) {
  const [open, setOpen] = useState(false);

  useNativeBackOverlay(open, () => setOpen(false));

  const runtime = useQuery({
    ...getSessionCliRuntimeOptions({
      path: { botId: botId ?? "", sessionId: sessionId ?? 0 },
    }),
    enabled: Boolean(isCli && open && botId && sessionId),
    staleTime: 0,
    refetchOnWindowFocus: false,
  });

  const tone = contextTone(usage.pct);
  const count = (n: number) => compactCount.format(n).replace(/K$/, "k");
  const formatBytes = (bytes: number) => `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  const summary = `${count(usage.used)} / ${count(usage.size)} tokens`;
  const breakdown = runtime.data?.contextBreakdown;
  const resources = runtime.data?.resources;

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
        className="w-72 gap-2 rounded-xl p-3 shadow-raised"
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
        {isCli && breakdown?.categories?.length ? (
          <div className="max-h-48 space-y-1 overflow-y-auto border-t border-border pt-2 text-xs">
            {breakdown.categories.map((cat) =>
              cat.items?.length ? (
                <details key={cat.name} className="group">
                  <summary className="flex cursor-pointer list-none items-baseline justify-between gap-2 text-muted-foreground hover:text-foreground">
                    <span className="truncate">{cat.name}</span>
                    <span className="shrink-0 tabular-nums">{count(cat.tokens)}</span>
                  </summary>
                  <ul className="mt-1 space-y-0.5 pl-2 text-xs text-muted-foreground">
                    {cat.items.map((item) => (
                      <li key={item.name} className="flex items-baseline justify-between gap-2">
                        <span className="truncate">{item.name}</span>
                        <span className="shrink-0 tabular-nums">{count(item.tokens)}</span>
                      </li>
                    ))}
                  </ul>
                </details>
              ) : (
                <div
                  key={cat.name}
                  className="flex items-baseline justify-between gap-2 text-muted-foreground"
                >
                  <span className="truncate">{cat.name}</span>
                  <span className="shrink-0 tabular-nums">{count(cat.tokens)}</span>
                </div>
              ),
            )}
          </div>
        ) : null}
        {isCli && resources ? (
          <p className="border-t border-border pt-2 text-xs text-muted-foreground tabular-nums">
            {formatBytes(resources.rss)} RSS · {resources.processes}{" "}
            {resources.processes === 1 ? "process" : "processes"}
            {resources.scope === "shared_process" ? " (shared)" : null}
          </p>
        ) : null}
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
