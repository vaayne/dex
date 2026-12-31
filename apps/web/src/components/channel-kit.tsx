import { createContext, useContext, type ReactNode } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  getNotificationTargetsOptions,
  setPrimaryNotificationTargetMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { useBotId } from "../lib/bot-scope";
import { Failure } from "./feedback";
import { Mono, Note, Panel, Section } from "./page";
import { Badge } from "./ui/badge";
import { Button } from "./ui/button";

// Every channel page uses this frame and the same sections in the same order: Connection, Who can
// use it, Notifications, Commands and limits, Turn off. The channel files own only the first two.

export const ChannelAccount = createContext({ id: "", showNotifications: true });
export const useChannelId = () => useContext(ChannelAccount).id;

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
  const { showNotifications } = useContext(ChannelAccount);

  return showNotifications ? <BotNotifications channel={channel} /> : null;
}

function BotNotifications({ channel }: { channel: ChannelId }) {
  const botId = useBotId();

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

export function TurnOff({ channel, onTurnOff }: { channel: ChannelId; onTurnOff: () => void }) {
  return (
    <Section title="Turn off" caption="The bot stops answering here. The main timeline stays.">
      <Button size="sm" variant="secondary" className="text-red" onClick={onTurnOff}>
        Turn off {channelInfo[channel].name}
      </Button>
    </Section>
  );
}
