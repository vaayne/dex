import { ChannelPicker, ChannelDestination, useChannelDestinations } from "../components/channel-destination";
import type { Channels as Settings, TelegramOptions } from "../api/generated/types.gen";
import { useBotId } from "../lib/bot-scope";
import { useId, useState, type ReactNode } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation, useQuery, type UseQueryResult } from "@tanstack/react-query";
import { ChevronRight } from "lucide-react";

import {
  createTelegramPairingMutation,
  deleteTelegramMutation,
  getChannelsOptions,
  getChannelSettingsOptions,
  getNotificationTargetsOptions,
  setPrimaryNotificationTargetMutation,
  setTelegramMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText, refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { WechatChannel } from "../components/wechat-channel";
import { Confirm } from "../components/confirm";
import { AdaptiveOverlay } from "../components/dialog";
import { Failure, Loading, Spinner } from "../components/feedback";
import { Field, Input, SavedSecret, Select, Textarea } from "../components/form";
import { Facts, FramedPage, Mono, Note, Panel, Section } from "../components/page";
import { Button } from "../components/ui/button";
import {
  ChannelState,
  ChannelAccount,
  useChannelId,
  HowToUse,
  Notifications,
  Steps,
  TurnOff,
  channelInfo,
  type ChannelId,
} from "../components/channel-kit";
import { FeishuChannel } from "./feishu";
import { TelegramOptionsFields } from "../components/telegram-options";
import { TelegramManagedCreation, TelegramManagerSettings } from "../components/telegram-managed";

function ChannelRow({ channel, text, state }: { channel: ChannelId; text: string; state: string }) {
  const botId = useBotId();
  const detailId = useId();

  return (
    <Link
      to="/b/$botId/channels/$channelId"
      params={{ botId, channelId: channel }}
      aria-label={channelInfo[channel].name}
      aria-describedby={detailId}
      className="flex min-h-[52px] items-center gap-2 px-4 py-2 hover:bg-accent"
    >
      <span className="flex-1 text-sm font-medium">{channelInfo[channel].name}</span>
      <span id={detailId} className="flex items-center gap-2 text-xs text-muted-foreground">
        {text}
        <ChannelState channel={channel} state={state} />
      </span>
      <ChevronRight size={16} className="shrink-0 text-muted-foreground" aria-hidden />
    </Link>
  );
}

function ChannelsSection({ settings }: { settings: Settings }) {
  const botId = useBotId();
  const saved = useQuery({ ...getChannelsOptions({ path: { botId } }), refetchInterval: 3000 });
  const current = saved.data ?? settings;

  const targets = useQuery({
    ...getNotificationTargetsOptions({ path: { botId } }),
    refetchInterval: 3000,
  });

  const primary = useMutation({
    ...setPrimaryNotificationTargetMutation(),
    onSuccess: () => targets.refetch(),
  });

  return (
    <div id="channels" className="pb-5">
      <Section title="Channels" caption="Choose a Main for each private channel.">
        <Panel>
          <div className="flex justify-end px-3 py-1">
            <ChannelPicker mainId={current.botMainSessionId} name="Bot" />
          </div>
          <div className="divide-y divide-border">
            <ChannelRow channel="telegram" text="Allowed users only" state={current.telegram.status.state} />
            <ChannelRow channel="wechat" text="Paired owner only" state={current.wechat.status.state} />
            <ChannelRow channel="feishu" text="Paired owner only" state={current.feishu.status} />
          </div>
          <div className="border-t border-border p-4">
            <Field label="Primary notification channel" hint="Automations can override this default.">
              {({ id, describedBy }) => (
                <Select
                  id={id}
                  aria-describedby={describedBy}
                  disabled={!targets.data || primary.isPending}
                  value={targets.data?.primaryId ?? ""}
                  onChange={(event) =>
                    primary.mutate({ path: { botId }, body: { targetId: event.target.value } })
                  }
                >
                  <option value="">None</option>
                  {targets.data?.targets.map((target) => (
                    <option key={target.id} value={target.id}>
                      {target.id}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            {targets.isError || primary.isError ? (
              <p className="text-red">Could not update notification targets.</p>
            ) : null}
          </div>
        </Panel>
      </Section>
    </div>
  );
}

export function BotChannelsSection() {
  return <WithChannels>{(settings) => <ChannelsSection settings={settings} />}</WithChannels>;
}

export function ChannelPage({ channel }: { channel: ChannelId }) {
  const botId = useBotId();

  const saved = useQuery({
    ...getChannelsOptions({ path: { botId }, query: { platform: channel } }),
    refetchInterval: 3000,
  });

  return <ChannelEditor saved={saved} platform={channel} />;
}

export function ChannelAccountPage({ id }: { id: string }) {
  const saved = useQuery({
    ...getChannelSettingsOptions({ path: { channelId: id } }),
    refetchInterval: 3000,
  });

  return <ChannelEditor saved={saved} id={id} />;
}

function ChannelEditor({
  saved,
  platform,
  id,
}: {
  saved: UseQueryResult<Settings, unknown>;
  platform?: ChannelId;
  id?: string;
}) {
  const data = saved.data;
  const { channels, target } = useChannelDestinations();
  const channelId = platform ? data?.channelIds[platform] : id;
  const binding = channels.data?.find((c) => c.id === channelId);
  const channel = platform ?? binding?.platform;

  if (saved.isError)
    return <Failure title="Could not load channels" error={saved.error} retry={() => void saved.refetch()} />;

  if (!channel && channels.error) return <Failure error={channels.error} />;

  if (!channel || !data || !channelId) return <Loading />;

  const selected = binding?.version;

  return (
    <FramedPage
      titleInBotBreadcrumb={!id}
      title={
        id
          ? channelInfo[channel].name + " · " + (binding?.accountId || binding?.address)
          : channelInfo[channel].name
      }
    >
      <Section
        title="Destination"
        caption="Switching keeps the pairing and cancels pending deliveries, unused codes and unfinished setup."
      >
        <Panel>
          <div className="p-4">
            {binding ? (
              <ChannelDestination
                binding={binding}
                target={target}
                home={data.botMainSessionId || undefined}
              />
            ) : channels.error ? (
              <Failure error={channels.error} />
            ) : (
              <Loading />
            )}
            {target.isError && <Failure title="Could not switch destination" error={target.error} />}
          </div>
        </Panel>
      </Section>
      <ChannelAccount
        value={{
          id: channelId,
          showNotifications: !id && (!binding || binding.targetSessionId === data.botMainSessionId),
        }}
      >
        <fieldset key={`${channelId}:${selected}`} className="min-w-0" disabled={target.isPending}>
          {channel === "telegram" ? (
            <Telegram settings={data} />
          ) : channel === "wechat" ? (
            <WechatChannel settings={data} />
          ) : (
            <FeishuChannel />
          )}
        </fieldset>
      </ChannelAccount>
    </FramedPage>
  );
}

function Telegram({ settings }: { settings: Settings }) {
  const channelId = useChannelId();
  const { notify } = useApp();
  const telegram = settings.telegram;
  const [edit, setEdit] = useState(false);
  const [off, setOff] = useState(false);
  const pairing = useMutation(createTelegramPairingMutation({ path: { channelId } }));

  const deletion = useMutation({
    ...deleteTelegramMutation({ path: { channelId } }),
    onSuccess: async () => {
      await refreshSettings();
      setOff(false);
      notify("Telegram is off. dex forgot the bot token.");
    },
  });

  return (
    <>
      <Section
        title="Connection"
        action={
          <div className="flex items-center gap-2">
            <ChannelState channel="telegram" state={telegram.status.state} />
            {telegram.enabled ? (
              <Button size="sm" variant="secondary" onClick={() => setEdit(true)}>
                Edit
              </Button>
            ) : null}
          </div>
        }
      >
        {telegram.enabled ? (
          <Panel>
            <Facts
              rows={[
                ["Bot ID", <Mono key="bot">{telegram.botId ?? "Unknown"}</Mono>],
                [
                  "Transcription",
                  telegram.options?.stt?.enabled ? "Explicit provider configured" : "Transcription is off",
                ],
                [
                  "Bot token",
                  <span key="token" className="text-muted-foreground">
                    Saved · write-only
                  </span>,
                ],
              ]}
            />
          </Panel>
        ) : (
          <Panel className="px-4 py-3.5">
            <Steps>
              <li>
                In Telegram, open <Mono>@BotFather</Mono> and send <Mono>/newbot</Mono>.
              </li>
              <li>Copy the token that BotFather gives you.</li>
              <li>Enter the token in Dex.</li>
            </Steps>
            {!telegram.managedCreationAvailable ? (
              <Button className="mt-4" size="sm" onClick={() => setEdit(true)}>
                Connect bot
              </Button>
            ) : null}
          </Panel>
        )}
        <div className="mt-3 flex flex-wrap gap-2 empty:hidden">
          {!telegram.enabled && telegram.managedCreationAvailable ? (
            <Button
              size="sm"
              variant={telegram.managedCreationAvailable ? "accent" : "default"}
              onClick={() => setEdit(true)}
            >
              Use an existing Bot Token
            </Button>
          ) : null}
          <TelegramManagedCreation
            available={!!telegram.managedCreationAvailable}
            replacing={telegram.enabled}
          />
        </div>
        <p className="mt-3 text-xs text-muted-foreground">
          Transcription sends audio only to your selected provider. Review data-sending consent in Edit.
        </p>
        {telegram.status.reason ? (
          <div className="mt-3">
            <Note tone={telegram.status.state === "error" ? "warn" : "neutral"}>
              {telegram.status.reason}
            </Note>
          </div>
        ) : null}
      </Section>
      {telegram.enabled ? (
        <>
          <Section title="Who can use it" caption="dex ignores messages from other Telegram users.">
            {telegram.allowedUsers.length ? (
              <Panel>
                <Facts
                  rows={[
                    [
                      "Allowed user IDs",
                      <span key="users" className="font-mono text-xs text-muted-foreground tabular-nums">
                        {telegram.allowedUsers.join(", ")}
                      </span>,
                    ],
                  ]}
                />
              </Panel>
            ) : (
              <Panel className="flex flex-col items-start gap-3 px-4 py-3.5">
                <p className="text-sm text-muted-foreground">
                  Pair your account to start. The bot ignores messages until an owner is paired.
                </p>
                <Button
                  size="sm"

                  disabled={pairing.isPending}
                  onClick={() => pairing.mutate({ path: { channelId } })}
                >
                  {pairing.isPending ? "Creating link…" : "Create owner pairing link"}
                </Button>
                {pairing.data ? (
                  <Note>
                    <a className="underline" href={pairing.data.url} target="_blank" rel="noreferrer">
                      Open Telegram and select Start
                    </a>
                    . This link works once and expires at{" "}
                    {new Date(pairing.data.expiresAt * 1000).toLocaleTimeString()}. A new link cancels the
                    previous link.
                  </Note>
                ) : null}
                {pairing.isError ? <Failure title="Pairing link failed" error={pairing.error} /> : null}
              </Panel>
            )}
          </Section>
          <Notifications channel="telegram" />
        </>
      ) : null}
      <TelegramManagerSettings telegram={telegram} />
      <HowToUse channel="telegram">
        <li>Send text, images or files in a private chat with the bot.</li>
        <li>Dex ignores Telegram messages outside private chats.</li>
        <li>Require group mention limits triggers. It does not grant private owner tools or files.</li>
        <li>
          Use /menu for current-conversation controls, /question for choices and /workflows for saved
          children.
        </li>
        <li>
          Workflow controls reuse the same child and resource scope. Only its initiating sender can resume it.
        </li>
        <li>
          Buttons expire after 15 minutes. They bind the sender, bot, chat, topic and message, and work once.
        </li>
      </HowToUse>
      {telegram.enabled ? (
        <TurnOff
          channel="telegram"
          onTurnOff={() => {
            deletion.reset();
            setOff(true);
          }}
        />
      ) : null}
      {edit ? (
        <TelegramDialog
          settings={settings}
          onClose={() => setEdit(false)}
          onNeedsPairing={() => pairing.mutate({ path: { channelId } })}
        />
      ) : null}
      {off ? (
        <Confirm
          title="Turn off Telegram?"
          description="dex stops reading the bot and forgets the saved token. The main timeline stays. To turn Telegram on again, enter the token again."
          confirmLabel="Turn off"
          onCancel={() => setOff(false)}
          onConfirm={() => deletion.mutate({ path: { channelId } })}
          pending={deletion.isPending}
          error={deletion.error}
        />
      ) : null}
    </>
  );
}

function parseUsers(text: string) {
  const fields = text.split(/[\s,]+/).filter(Boolean);

  if (!fields.length) return { users: [], error: "" };

  if (fields.some((field) => !/^[1-9]\d{0,15}$/.test(field) || !Number.isSafeInteger(Number(field))))
    return { users: [], error: "A Telegram user ID is a positive number." };

  if (new Set(fields).size !== fields.length) return { users: [], error: "Remove the duplicate IDs." };

  return { users: fields.map(Number), error: "" };
}

function TelegramDialog({
  settings,
  onClose,
  onNeedsPairing,
}: {
  settings: Settings;
  onClose: () => void;
  onNeedsPairing: () => void;
}) {
  const channelId = useChannelId();
  const { notify } = useApp();
  const saved = settings.telegram.enabled;
  const [token, setToken] = useState("");
  const [replace, setReplace] = useState(!saved);
  const [users, setUsers] = useState(settings.telegram.allowedUsers.join("\n"));
  const [options, setOptions] = useState<TelegramOptions>(settings.telegram.options ?? {});
  const [tried, setTried] = useState(false);
  const parsed = parseUsers(users);
  const tokenError = !saved && !token.trim() ? "Enter the bot token from @BotFather." : "";

  const save = useMutation({
    ...setTelegramMutation({ path: { channelId } }),
    onSuccess: async (_, variables) => {
      await refreshSettings();
      onClose();

      if (variables.body.allowedUsers.length === 0) onNeedsPairing();

      notify("Telegram saved. dex restarted the bot.");
    },
    // The typed token is dropped; enter it again to retry.
    onError: () => setToken(""),
  });

  function submit() {
    setTried(true);

    if (tokenError || parsed.error || save.isPending) return;
    save.mutate({ path: { channelId }, body: { token: token.trim(), allowedUsers: parsed.users, options } });
  }

  return (
    <AdaptiveOverlay
      title={saved ? "Edit Telegram" : "Connect Telegram"}
      description="Create a bot with @BotFather. Save the token, then use a pairing link to allow your account."
      pending={save.isPending}
      onClose={onClose}
      footer={
        <>
          <Button size="sm" variant="secondary" onClick={onClose} disabled={save.isPending}>
            Cancel
          </Button>
          <Button size="sm" onClick={submit} disabled={save.isPending}>
            {save.isPending ? (
              <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
            ) : null}
            {save.isPending ? "Saving…" : "Save Telegram"}
          </Button>
        </>
      }
    >
      <form
        className="flex flex-col gap-4"
        noValidate
        onSubmit={(e) => {
          e.preventDefault();
          submit();
        }}
      >
        {saved && !replace ? (
          <SavedSecret
            label="Bot token"
            text="Saved token ••••"
            hint="dex never shows a saved token."
            action="Replace token"
            onReplace={() => setReplace(true)}
          />
        ) : (
          <Field
            label="Bot token"
            hint={
              saved
                ? "Write-only. An empty field keeps the saved token."
                : "Write-only. It looks like 123456:ABC-DEF."
            }
            error={tried ? tokenError : undefined}
          >
            {({ id, describedBy, invalid }) => (
              <Input
                id={id}
                type="password"
                autoComplete="new-password"
                spellCheck={false}
                aria-describedby={describedBy}
                aria-invalid={invalid}
                className="font-mono"
                value={token}
                onChange={(e) => setToken(e.target.value)}
              />
            )}
          </Field>
        )}
        <details>
          <summary className="cursor-pointer text-sm text-muted-foreground">Advanced: enter user IDs</summary>
          <Field
            label="Allowed user IDs"
            hint="Optional. Use a pairing link if you do not know your ID. One ID per line, or separated with commas."
            error={tried ? parsed.error : undefined}
          >
            {({ id, describedBy, invalid }) => (
              <Textarea
                id={id}
                inputMode="numeric"
                rows={3}
                className="font-mono tabular-nums"
                aria-describedby={describedBy}
                aria-invalid={invalid}
                value={users}
                onChange={(e) => setUsers(e.target.value)}
              />
            )}
          </Field>
        </details>
        <TelegramOptionsFields value={options} onChange={setOptions} />
        <button type="submit" hidden />
      </form>
      {save.isError ? (
        <Failure
          title="Telegram not saved"
          error={
            save.variables?.body.token
              ? `${errorText(save.error)} Enter the bot token again to retry.`
              : save.error
          }
        />
      ) : null}
    </AdaptiveOverlay>
  );
}

function WithChannels({ children }: { children: (settings: Settings) => ReactNode }) {
  const botId = useBotId();
  const settings = useQuery(getChannelsOptions({ path: { botId } }));

  if (settings.isPending) return <Loading />;

  if (settings.isError)
    return (
      <Failure title="Could not load channels" error={settings.error} retry={() => void settings.refetch()} />
    );

  return children(settings.data);
}
