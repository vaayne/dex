import { ChannelList, ChannelDestination, useChannelSwitch } from "../components/channel-destination";
import type {
  GetChannelSettingsResponse,
  Telegram as Settings,
  TelegramOptions,
} from "../api/generated/types.gen";
import { useBotId } from "../lib/bot-scope";
import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";

import {
  createTelegramPairingMutation,
  deleteTelegramMutation,
  getChannelSettingsOptions,
  getNotificationTargetsOptions,
  setPrimaryNotificationTargetMutation,
  setTelegramMutation,
} from "../api/generated/@tanstack/react-query.gen";
import { errorText, refreshSettings } from "../lib/queries";
import { useApp } from "../lib/app-state";
import { ArrowLeft } from "lucide-react";
import { WechatChannel } from "../components/wechat-channel";
import { AdaptiveOverlay } from "../components/dialog";
import { Failure, Loading, Spinner } from "../components/feedback";
import { Field, Input, SavedSecret, Select, Textarea } from "../components/form";
import { Facts, FramedPage, Mono, Note, Panel, Section } from "../components/page";
import { Button } from "../components/ui/button";
import {
  ChannelState,
  ChannelAccount,
  useChannelId,
  useChannelInDrawer,
  useChannelPending,
  HowToUse,
  Notifications,
  Steps,
  TurnOff,
  channelInfo,
} from "../components/channel-kit";
import { FeishuChannel } from "./feishu";
import { TelegramOptionsFields } from "../components/telegram-options";
import { TelegramManagedCreation, TelegramManagerSettings } from "../components/telegram-managed";

export function BotChannelsSection() {
  const botId = useBotId();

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
          <div className="p-4">
            <ChannelList owner={{ type: "bot", id: botId }} />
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

export function ChannelAccountEditor({
  id,
  projectId,
  onClose,
  onPendingChange,
}: {
  id: string;
  projectId?: string;
  onClose?: () => void;
  onPendingChange?: (pending: boolean) => void;
}) {
  const saved = useQuery({
    ...getChannelSettingsOptions({ path: { channelId: id } }),
    refetchInterval: 3000,
    staleTime: 0,
    refetchOnMount: "always",
  });

  const isProject = Boolean(projectId);

  const ownedByProject =
    !projectId ||
    !saved.data ||
    (saved.data.binding.target.type === "project" && saved.data.binding.target.id === projectId);

  useEffect(() => {
    if (!ownedByProject) onPendingChange?.(false);
  }, [ownedByProject, onPendingChange]);

  if (saved.isError && !saved.data)
    return <Failure title="Could not load channel" error={saved.error} retry={() => void saved.refetch()} />;

  if (!saved.data) return <Loading />;

  if (!ownedByProject) {
    return (
      <div className="space-y-4">
        <Note>This channel is no longer connected to this Project.</Note>
        {onClose ? (
          <Button type="button" variant="secondary" size="sm" onClick={onClose}>
            Close
          </Button>
        ) : null}
      </div>
    );
  }

  return (
    <>
      {saved.isError ? (
        <div className="pb-4">
          <Failure title="Could not refresh channel" error={saved.error} retry={() => void saved.refetch()} />
        </div>
      ) : null}
      <ChannelAccountBody id={id} data={saved.data} inDrawer={isProject} onPendingChange={onPendingChange} />
    </>
  );
}

function ChannelAccountBody({
  id,
  data,
  inDrawer,
  onPendingChange,
}: {
  id: string;
  data: GetChannelSettingsResponse;
  inDrawer: boolean;
  onPendingChange?: (pending: boolean) => void;
}) {
  const target = useChannelSwitch();
  const [editing, setEditing] = useState(false);
  const { binding, telegram, wechat, feishu } = data;
  const hideDestination = inDrawer && editing;

  useEffect(() => {
    if (!inDrawer) return;
    onPendingChange?.(target.isPending);

    return () => onPendingChange?.(false);
  }, [inDrawer, onPendingChange, target.isPending]);

  return (
    <>
      {!hideDestination ? (
        <Section
          title="Destination"
          caption="Switching keeps the pairing and cancels pending deliveries, unused codes and unfinished setup."
        >
          <Panel>
            <div className="p-4">
              <ChannelDestination binding={binding} target={target} editor />
              {target.isError && <Failure title="Could not switch destination" error={target.error} />}
            </div>
          </Panel>
        </Section>
      ) : null}
      <ChannelAccount
        value={{
          id,
          botId: !inDrawer && binding.target.type === "bot" ? binding.target.id : "",
          inDrawer,
          setPending: onPendingChange,
        }}
      >
        <fieldset key={id + ":" + binding.version} className="min-w-0" disabled={target.isPending}>
          {telegram ? (
            <Telegram settings={telegram} showManager={!inDrawer} onEditingChange={setEditing} />
          ) : wechat ? (
            <WechatChannel settings={wechat} />
          ) : (
            feishu && <FeishuChannel settings={feishu} />
          )}
        </fieldset>
      </ChannelAccount>
    </>
  );
}

export function ChannelAccountPage({ id }: { id: string }) {
  const saved = useQuery({
    ...getChannelSettingsOptions({ path: { channelId: id } }),
    refetchInterval: 3000,
  });

  if (saved.isError && !saved.data)
    return <Failure title="Could not load channel" error={saved.error} retry={() => void saved.refetch()} />;

  if (!saved.data) return <Loading />;
  const { binding } = saved.data;

  return (
    <FramedPage title={channelInfo[binding.platform].name + " · " + (binding.accountId || id)}>
      <ChannelAccountBody id={id} data={saved.data} inDrawer={false} />
    </FramedPage>
  );
}

function Telegram({
  settings,
  showManager = true,
  onEditingChange,
}: {
  settings: Settings;
  showManager?: boolean;
  onEditingChange?: (editing: boolean) => void;
}) {
  const channelId = useChannelId();
  const inDrawer = useChannelInDrawer();
  const { notify } = useApp();
  const telegram = settings;
  const [edit, setEdit] = useState(false);
  const [off, setOff] = useState(false);
  const editTriggerRef = useRef<HTMLButtonElement>(null);
  const wasEditingRef = useRef(false);
  const pairing = useMutation(createTelegramPairingMutation({ path: { channelId } }));

  const deletion = useMutation({
    ...deleteTelegramMutation({ path: { channelId } }),
    onSuccess: async () => {
      await refreshSettings();
      setOff(false);
      notify("Telegram is off. dex forgot the bot token.");
    },
  });

  useEffect(() => {
    onEditingChange?.(inDrawer && edit);

    if (inDrawer && !edit && wasEditingRef.current) editTriggerRef.current?.focus();
    wasEditingRef.current = edit;
  }, [edit, inDrawer, onEditingChange]);

  useEffect(() => {
    return () => onEditingChange?.(false);
  }, [onEditingChange]);

  if (inDrawer && edit) {
    return (
      <TelegramInlineEdit
        settings={settings}
        onClose={() => setEdit(false)}
        onNeedsPairing={() => pairing.mutate({ path: { channelId } })}
      />
    );
  }

  return (
    <>
      <Section
        title="Connection"
        action={
          <div className="flex items-center gap-2">
            <ChannelState channel="telegram" state={telegram.status.state} />
            {telegram.enabled ? (
              <Button ref={editTriggerRef} size="sm" variant="secondary" onClick={() => setEdit(true)}>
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
              <Button ref={editTriggerRef} className="mt-4" size="sm" onClick={() => setEdit(true)}>
                Connect bot
              </Button>
            ) : null}
          </Panel>
        )}
        <div className="mt-3 flex flex-wrap gap-2 empty:hidden">
          {!telegram.enabled && telegram.managedCreationAvailable ? (
            <Button
              ref={editTriggerRef}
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
      {showManager ? <TelegramManagerSettings telegram={telegram} /> : null}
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
          open={off}
          title="Turn off Telegram?"
          description="dex stops reading the bot and forgets the saved token. The main timeline stays. To turn Telegram on again, enter the token again."
          confirmLabel="Turn off"
          onOpen={() => {
            deletion.reset();
            setOff(true);
          }}
          onCancel={() => setOff(false)}
          onConfirm={() => deletion.mutate({ path: { channelId } })}
          pending={deletion.isPending}
          error={deletion.error}
        />
      ) : null}
      {edit ? (
        <TelegramDialog
          settings={settings}
          onClose={() => setEdit(false)}
          onNeedsPairing={() => pairing.mutate({ path: { channelId } })}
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

function useTelegramForm({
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
  const saved = settings.enabled;
  const [token, setToken] = useState("");
  const [replace, setReplace] = useState(!saved);
  const [users, setUsers] = useState(settings.allowedUsers.join("\n"));
  const [options, setOptions] = useState<TelegramOptions>(settings.options ?? {});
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

  const title = saved ? "Edit Telegram" : "Connect Telegram";

  const description =
    "Create a bot with @BotFather. Save the token, then use a pairing link to allow your account.";

  const form = (
    <>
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
    </>
  );

  const actions = (
    <>
      <Button
        type="button"
        size="sm"
        variant="secondary"
        className="max-sm:min-h-11 pointer-coarse:min-h-11"
        onClick={onClose}
        disabled={save.isPending}
      >
        Cancel
      </Button>
      <Button
        type="button"
        size="sm"
        className="max-sm:min-h-11 pointer-coarse:min-h-11"
        onClick={submit}
        disabled={save.isPending}
      >
        {save.isPending ? (
          <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
        ) : null}
        {save.isPending ? "Saving…" : "Save Telegram"}
      </Button>
    </>
  );

  return { title, description, pending: save.isPending, form, actions };
}

function TelegramInlineEdit({
  settings,
  onClose,
  onNeedsPairing,
}: {
  settings: Settings;
  onClose: () => void;
  onNeedsPairing: () => void;
}) {
  const setPending = useChannelPending();
  const backRef = useRef<HTMLButtonElement>(null);

  const { title, description, pending, form, actions } = useTelegramForm({
    settings,
    onClose,
    onNeedsPairing,
  });

  useEffect(() => {
    backRef.current?.focus();
  }, []);

  useEffect(() => {
    setPending?.(pending);

    return () => setPending?.(false);
  }, [pending, setPending]);

  return (
    <div className="space-y-4">
      <div className="space-y-2">
        <Button
          ref={backRef}
          type="button"
          variant="ghost"
          size="sm"
          aria-label="Back to Telegram"
          className="-ml-2 max-sm:min-h-11 pointer-coarse:min-h-11"
          disabled={pending}
          onClick={onClose}
        >
          <ArrowLeft />
          Back
        </Button>
        <div>
          <h3 className="text-base font-semibold text-foreground">{title}</h3>
          <p className="mt-1 text-xs leading-relaxed text-muted-foreground">{description}</p>
        </div>
      </div>
      {form}
      <div className="flex flex-wrap items-center justify-end gap-2 border-t border-border pt-3">
        {actions}
      </div>
    </div>
  );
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
  const { title, description, pending, form, actions } = useTelegramForm({
    settings,
    onClose,
    onNeedsPairing,
  });

  return (
    <AdaptiveOverlay
      title={title}
      description={description}
      pending={pending}
      onClose={onClose}
      footer={actions}
    >
      {form}
    </AdaptiveOverlay>
  );
}
