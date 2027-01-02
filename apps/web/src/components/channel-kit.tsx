import { createContext, useContext, useEffect, useRef, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  getNotificationTargetsOptions,
  setPrimaryNotificationTargetMutation,
} from "../api/generated/@tanstack/react-query.gen";

import { Confirm } from "./confirm";
import { Failure } from "./feedback";
import { Mono, Note, Panel, Section } from "./page";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

// Every channel page uses this frame and the same sections in the same order: Connection, Who can
// use it, Notifications, Commands and limits, Turn off. The channel files own only the first two.

export const ChannelAccount = createContext<{
  id: string;
  botId: string;
  inDrawer: boolean;
  setPending?: (pending: boolean) => void;
}>({ id: "", botId: "", inDrawer: false });

export const useChannelId = () => useContext(ChannelAccount).id;
export const useChannelInDrawer = () => useContext(ChannelAccount).inDrawer;
export const useChannelPending = () => useContext(ChannelAccount).setPending;

export type ChannelId = "telegram" | "wechat" | "feishu";

export const channelInfo: Record<ChannelId, { name: string }> = {
  telegram: { name: "Telegram" },
  wechat: { name: "WeChat" },
  feishu: { name: "Feishu / Lark" },
};

// Feishu reports needs_login until an owner pairs. WeChat reports it when the saved login expires.
function stateLabel(channel: ChannelId, state: string) {
  if (state === "needs_login") return channel === "feishu" ? "Needs owner" : "Scan again";

  return { running: "Connected", off: "Off", error: "Error" }[state] ?? state;
}

export function ChannelState({ channel, state }: { channel: ChannelId; state: string }) {
  return (
    <Badge
      variant={state === "running" ? "secondary" : state === "error" ? "destructive" : "outline"}
      className={`h-5 shrink-0 px-2 text-xs ${state === "running" ? "bg-green-tint text-green" : ""}`}
    >
      {stateLabel(channel, state)}
    </Badge>
  );
}

/** Numbered steps for a channel that is not connected yet. */
export function Steps({ children }: { children: ReactNode }) {
  return (
    <ol className="flex list-decimal flex-col gap-1.5 pl-5 text-sm text-muted-foreground marker:font-mono marker:text-xs marker:text-muted-foreground">
      {children}
    </ol>
  );
}

/** Lets this channel's owner receive automation results. */
export function Notifications({ channel }: { channel: ChannelId }) {
  const { botId } = useContext(ChannelAccount);

  return botId ? <BotNotifications botId={botId} channel={channel} /> : null;
}

function BotNotifications({ channel, botId }: { channel: ChannelId; botId: string }) {
  const targets = useQuery({
    ...getNotificationTargetsOptions({ path: { botId } }),
    refetchInterval: 3000,
  });

  const primary = useMutation({
    ...setPrimaryNotificationTargetMutation(),
    onSuccess: () => targets.refetch(),
  });

  const own = targets.data?.targets.filter((target) => target.platform === channel) ?? [];

  return (
    <Section title="Notifications" caption="Automations send results to the primary channel.">
      <Panel>
        {own.length ? (
          <ul className="divide-y divide-border">
            {own.map((target) => (
              <li key={target.id} className="flex flex-wrap items-center gap-3 px-4 py-3">
                <Mono className="min-w-0 flex-1 [overflow-wrap:anywhere]">{target.id}</Mono>
                {targets.data?.primaryId === target.id ? (
                  <Badge
                    variant="secondary"
                    className="h-5 bg-sidebar-accent px-2 text-xs text-sidebar-accent-foreground"
                  >
                    Primary
                  </Badge>
                ) : (
                  <Button
                    size="xs"
                    variant="secondary"
                    disabled={primary.isPending}
                    onClick={() => primary.mutate({ path: { botId }, body: { targetId: target.id } })}
                  >
                    Make primary
                  </Button>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <p className="px-4 py-3.5 text-sm text-muted-foreground">
            {targets.isPending ? "Loading…" : "After an owner pairs, automations can send results here."}
          </p>
        )}
      </Panel>
      {targets.isError || primary.isError ? (
        <div className="mt-3">
          <Failure title="Could not update notifications" error={targets.error ?? primary.error} />
        </div>
      ) : null}
    </Section>
  );
}

/** The commands and limits of a channel, collapsed. Extra items name what only this channel does. */
export function HowToUse({ channel, children }: { channel: ChannelId; children?: ReactNode }) {
  const name = channelInfo[channel].name;

  return (
    <div className="pb-5">
      <Panel className="px-4 py-3.5">
        <details>
          <summary className="cursor-pointer text-sm text-foreground">Commands and limits</summary>
          <ul className="mt-3 flex list-disc flex-col gap-1.5 pl-5 text-sm text-muted-foreground marker:text-muted-foreground">
            <li>
              <Mono>/clear</Mono> clears{" "}
              {channel === "telegram" ? "the current conversation" : "the main context"} when it is idle. It
              takes no text. <Mono>/new</Mono> also works.
            </li>
            <li>
              <Mono>/stop</Mono> stops{" "}
              {channel === "telegram" ? "the current conversation" : "the main answer"} and its background
              work.
            </li>
            <li>
              <Mono>/help</Mono> lists the commands.
            </li>
            <li>
              {channel === "telegram"
                ? "Paired private Telegram chats share Main."
                : `${name} and the web share the main timeline.`}{" "}
              dex replies where the input came from. The web shows all main input and tool calls.
            </li>
            {children}
          </ul>
        </details>
      </Panel>
      <div className="mt-3">
        <Note tone="warn">
          <strong className="font-medium">Channels are for the owner.</strong> Use only your own accounts. The
          bot can read and change files and run commands on this computer.
        </Note>
      </div>
    </div>
  );
}

export function TurnOff({
  channel,
  open,
  title,
  description,
  confirmLabel = "Turn off",
  pending,
  error,
  onOpen,
  onCancel,
  onConfirm,
}: {
  channel: ChannelId;
  open: boolean;
  title: string;
  description: string;
  confirmLabel?: string;
  pending: boolean;
  error?: unknown;
  onOpen: () => void;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const inDrawer = useChannelInDrawer();
  const setPending = useChannelPending();
  const triggerRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const wasOpenRef = useRef(false);

  useEffect(() => {
    setPending?.(pending);

    return () => setPending?.(false);
  }, [pending, setPending]);

  useEffect(() => {
    if (inDrawer) {
      if (open && !wasOpenRef.current) cancelRef.current?.focus();
      else if (!open && wasOpenRef.current) triggerRef.current?.focus();
    }

    wasOpenRef.current = open;
  }, [inDrawer, open]);

  return (
    <Section title="Turn off" caption="The bot stops answering here. The main timeline stays.">
      {open && inDrawer ? (
        <Panel className="space-y-3 px-4 py-3.5">
          <div className="space-y-1">
            <h3 className="text-sm font-medium text-foreground">{title}</h3>
            <p className="text-xs leading-relaxed text-muted-foreground">{description}</p>
          </div>
          {error ? <Failure title="Could not complete this action" error={error} /> : null}
          <div className="flex flex-wrap items-center justify-end gap-2">
            <Button
              ref={cancelRef}
              type="button"
              size="sm"
              variant="secondary"
              disabled={pending}
              className="max-sm:min-h-11 pointer-coarse:min-h-11"
              onClick={onCancel}
            >
              Cancel
            </Button>
            <Button
              type="button"
              size="sm"
              variant="destructive"
              className="dex-destructive-solid max-sm:min-h-11 pointer-coarse:min-h-11"
              disabled={pending}
              onClick={onConfirm}
            >
              {pending ? "Please wait…" : confirmLabel}
            </Button>
          </div>
        </Panel>
      ) : (
        <Button
          ref={triggerRef}
          size="sm"
          variant="secondary"
          className="text-red max-sm:min-h-11 pointer-coarse:min-h-11"
          onClick={onOpen}
        >
          Turn off {channelInfo[channel].name}
        </Button>
      )}
      {open && !inDrawer ? (
        <Confirm
          title={title}
          description={description}
          confirmLabel={confirmLabel}
          onCancel={onCancel}
          onConfirm={onConfirm}
          pending={pending}
          error={error}
        />
      ) : null}
    </Section>
  );
}
