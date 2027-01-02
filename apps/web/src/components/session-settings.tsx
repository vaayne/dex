import { useIsMutating, useMutation, useQuery } from "@tanstack/react-query";
import { useLayoutEffect, useRef, useState, type ReactElement, type RefObject } from "react";
import { Cpu, Folder } from "lucide-react";
import type { BotSettings as Settings } from "../lib/bot-scope";
import { useBotId } from "../lib/bot-scope";
import type { Session, SessionSettingsInput } from "../api/generated/types.gen";
import { patchSessionSettings } from "../api/generated/sdk.gen";
import { listModelsOptions } from "../api/generated/@tanstack/react-query.gen";
import { findModel, thinkingNames } from "../lib/bot";
import { refreshSessions } from "../lib/queries";
import { cn } from "../lib/utils";
import { ComposerPopover, findComposerAnchor } from "./composer-popover";
import { WorkdirPanel } from "./workdir";
import { sessionRunnerSaveKey, saveSessionLocation } from "./session-runner";
import { folderName } from "./session-workdir";
import { ModelPicker } from "./model-picker";
import { Button } from "./ui/button";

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

export function SessionModel({
  session,
  settings,
  trigger,
}: {
  session: Session;
  settings: Settings;
  trigger?: ReactElement;
}) {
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
        trigger ?? (
          <Button
            variant="ghost"
            size="sm"
            className="dex-touch-row h-8 min-w-11 max-w-[62%] @lg/composer:max-w-[55%] shrink gap-1 rounded-md px-1.5 text-xs text-muted-foreground hover:text-foreground"
            aria-label="Set model"
            disabled={pending}
            title={effective.model?.reasoning ? `${effective.label} · ${thinking}` : effective.label}
          >
            <span className="truncate font-medium text-foreground">{effective.label}</span>
            {effective.model?.reasoning ? (
              <span className="shrink-0 text-muted-foreground">· {thinking}</span>
            ) : null}
          </Button>
        )
      }
    />
  );
}

export function SessionLocation({
  session,
  settings,
  triggerRef,
  cwd,
  runnerName,
  quiet,
  open,
  onOpenChange,
}: {
  session: Session;
  settings: Settings;
  triggerRef: RefObject<HTMLButtonElement | null>;
  cwd: string;
  runnerName: string;
  quiet: boolean;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const botId = useBotId();
  const mutationKey = sessionRunnerSaveKey(session.id);
  const pending = useIsMutating({ mutationKey }) > 0;
  const [anchor, setAnchor] = useState<HTMLElement | null>(null);

  const [preview, setPreview] = useState<{
    session: Session;
    projectWorkdir: Session["projectWorkdir"];
  } | null>(null);

  const [wasOpen, setWasOpen] = useState(open);

  if (open !== wasOpen) {
    setWasOpen(open);
    setPreview(open ? { session, projectWorkdir: session.projectWorkdir } : null);
  }

  useLayoutEffect(() => {
    if (open) setAnchor(findComposerAnchor(triggerRef.current) ?? triggerRef.current);
  }, [open, triggerRef]);

  const title = cwd ? `${runnerName} / ${cwd}` : runnerName;

  const trigger = (
    <Button
      ref={triggerRef}
      type="button"
      variant="ghost"
      size="sm"
      aria-label="Session location"
      aria-expanded={open}
      title={title}
      className={cn(
        "dex-touch-row h-8 min-w-11 max-w-[38%] shrink justify-start @lg/composer:max-w-max gap-1 rounded-md px-1.5 text-xs hover:text-foreground",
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

  const snapshot = preview ?? { session, projectWorkdir: session.projectWorkdir };

  return (
    <ComposerPopover
      open={open}
      onOpenChange={onOpenChange}
      title="Session location"
      visibleTitle
      pending={pending}
      trigger={trigger}
      anchor={anchor}
      finalFocus={() => (triggerRef.current?.offsetWidth ? triggerRef.current : null)}
    >
      {({ sheet }) => (
        <WorkdirPanel
          sheet={sheet}
          mode="session"
          botId={botId}
          workdir={{ runnerId: snapshot.session.runnerId ?? "", path: snapshot.session.cwd ?? "" }}
          projectWorkdir={snapshot.projectWorkdir}
          locked={!session.runnerEditable}
          providerId={session.settings.modelId ? (session.settings.provider ?? "") : settings.bot.provider}
          mutationKey={mutationKey}
          onSave={(next) => saveSessionLocation(botId, snapshot.session, snapshot.projectWorkdir, next)}
          onClose={() => onOpenChange(false)}
        />
      )}
    </ComposerPopover>
  );
}

export { ContextRing, ContextRingIcon } from "./context-usage";

export { resolveContextUsage } from "./context-usage-data";
