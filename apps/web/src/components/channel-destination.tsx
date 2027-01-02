import { editableBotsOptions } from "../lib/bot-scope";
import { Link, useNavigate } from "@tanstack/react-router";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  createChannelMutation,
  listChannelsOptions,
  listProjectsOptions,
  setChannelTargetMutation,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, ChannelBinding, ChannelTarget, Project } from "../api/generated/types.gen";
import { AdaptiveOverlay } from "./dialog";
import { Button } from "./ui/button";
import { Failure, Loading } from "./feedback";
import { Field, Select } from "./form";
import { channelInfo } from "./channel-kit";

export function useChannelSwitch() {
  const client = useQueryClient();

  const target = useMutation({
    ...setChannelTargetMutation(),
    onSettled: async () => {
      await Promise.all(
        ["getChannelSettings", "listChannels", "listBots", "getNotificationTargets", "listAutomations"].map(
          (_id) => client.invalidateQueries({ queryKey: [{ _id }] }),
        ),
      );
    },
  });

  return target;
}

export function ChannelDestination({
  binding,
  target,
  editor,
}: {
  binding: ChannelBinding;
  target: ReturnType<typeof useChannelSwitch>;
  editor?: boolean;
}) {
  const projects = useQuery(listProjectsOptions());
  const bots = useQuery(editableBotsOptions());
  const byName = Map.groupBy(projects.data?.projects ?? [], (p) => p.name);

  const selected = keyOf(binding.target);
  const label = editor ? "Send messages to" : accountLabel(binding);

  return (
    <Field label={label}>
      {({ id }) => (
        <Select
          id={id}
          disabled={target.isPending || !bots.data || !projects.data}
          value={selected}
          onChange={(event) => {
            const [type, ...parts] = event.target.value.split(":");
            target.mutate({
              path: { channelId: binding.id },
              body: {
                expectedVersion: binding.version,
                target: { type: type === "bot" ? "bot" : "project", id: parts.join(":") },
              },
            });
          }}
        >
          {bots.data?.bots.map((b) => (
            <option key={b.id} value={"bot:" + b.id}>
              {b.name} · Bot Main
            </option>
          ))}
          {projects.data?.projects.map((p) => (
            <option key={p.id} value={"project:" + p.id}>
              {p.name} · Project Main{byName.get(p.name)?.length === 1 ? "" : ` #${p.mainSessionId}`}
            </option>
          ))}
        </Select>
      )}
    </Field>
  );
}

function keyOf(target: ChannelTarget) {
  return target.type + ":" + target.id;
}

export function accountLabel(c: ChannelBinding) {
  return channelInfo[c.platform].name + " · " + (c.accountId || c.id);
}

function targetLabel(target: ChannelTarget, bots: Bot[] | undefined, projects: Project[] | undefined) {
  if (target.type === "bot") {
    const bot = bots?.find((item) => item.id === target.id);

    return bot ? `${bot.name} · Bot Main` : "Another Bot";
  }

  const project = projects?.find((item) => item.id === target.id);

  if (!project) return "Another Project";
  const duplicates = (projects ?? []).filter((item) => item.name === project.name).length > 1;

  return `${project.name} · Project Main${duplicates ? ` #${project.mainSessionId}` : ""}`;
}

export function ChannelPicker({
  owner,
  name,
  disabled,
  onOpenChannel,
}: {
  owner: ChannelTarget;
  name: string;
  disabled?: boolean;
  onOpenChannel?: (channelId: string, label: string) => void;
}) {
  const [open, setOpen] = useState(false);

  return (
    <>
      <Button variant="ghost" size="sm" disabled={disabled} onClick={() => setOpen(true)}>
        Channels
      </Button>
      {open && (
        <AdaptiveOverlay
          title={name + " · Channels"}
          pending={false}
          onClose={() => setOpen(false)}
          footer={null}
          showClose
        >
          <ChannelList
            owner={owner}
            onOpenChannel={
              onOpenChannel
                ? (channelId, label) => {
                    setOpen(false);
                    onOpenChannel(channelId, label);
                  }
                : undefined
            }
          />
        </AdaptiveOverlay>
      )}
    </>
  );
}

export function ChannelList({
  owner,
  onOpenChannel,
}: {
  owner: ChannelTarget;
  onOpenChannel?: (channelId: string, label: string) => void;
}) {
  const channels = useQuery({ ...listChannelsOptions(), refetchInterval: 3000, staleTime: 0 });
  const projects = useQuery({ ...listProjectsOptions(), enabled: Boolean(onOpenChannel) });
  const bots = useQuery({ ...editableBotsOptions(), enabled: Boolean(onOpenChannel) });
  const target = useChannelSwitch();
  const navigate = useNavigate();
  const client = useQueryClient();

  const create = useMutation({
    ...createChannelMutation(),
    onSuccess: (binding) => {
      void client.invalidateQueries({ queryKey: [{ _id: "listChannels" }] });

      if (onOpenChannel) onOpenChannel(binding.id, accountLabel(binding));
      else void navigate({ to: "/channels/$channelId", params: { channelId: binding.id } });
    },
  });

  const here = (c: ChannelBinding) => keyOf(c.target) === keyOf(owner);
  const connected = (channels.data ?? []).filter(here);
  const others = (channels.data ?? []).filter((c) => !here(c));

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap gap-2">
        {(["telegram", "feishu", "wechat"] as const).map((platform) => (
          <Button
            key={platform}
            variant="secondary"
            size="sm"
            disabled={create.isPending}
            className="max-sm:min-h-11 pointer-coarse:min-h-11"
            onClick={() => create.mutate({ body: { platform, target: owner } })}
          >
            Add {channelInfo[platform].name}
          </Button>
        ))}
      </div>
      {create.error && <Failure error={create.error} />}
      {channels.isPending ? (
        <Loading />
      ) : channels.error ? (
        <Failure error={channels.error} retry={() => void channels.refetch()} />
      ) : channels.data.length === 0 ? (
        <p className="text-sm text-muted-foreground">
          No channels yet. Add Telegram, Feishu / Lark, or WeChat above.
        </p>
      ) : onOpenChannel ? (
        <>
          <p className="text-xs text-muted-foreground">
            Switching keeps the pairing and cancels pending deliveries and unfinished setup.
          </p>
          {connected.length > 0 ? (
            <div className="space-y-3">
              <h3 className="text-xs font-medium text-muted-foreground">Connected here</h3>
              <ul className="divide-y divide-border rounded-lg border border-border">
                {connected.map((c) => (
                  <li key={c.id} className="space-y-3 p-3">
                    <ChannelDestination binding={c} target={target} />
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      className="max-sm:min-h-11 pointer-coarse:min-h-11"
                      onClick={() => onOpenChannel(c.id, accountLabel(c))}
                    >
                      Manage {accountLabel(c)}
                    </Button>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
          {others.length > 0 ? (
            <div className="space-y-3 border-t border-border pt-4">
              <div className="space-y-0.5">
                <h3 className="text-xs font-medium text-muted-foreground">Other channels</h3>
                <p className="text-xs text-muted-foreground">Connect a channel here to manage it.</p>
              </div>
              <ul className="divide-y divide-border rounded-lg border border-border">
                {others.map((c) => (
                  <li key={c.id} className="flex flex-wrap items-center justify-between gap-3 p-3">
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <p className="truncate text-sm font-medium text-foreground">{accountLabel(c)}</p>
                      <p className="truncate text-xs text-muted-foreground">
                        {targetLabel(c.target, bots.data?.bots, projects.data?.projects)}
                      </p>
                    </div>
                    <Button
                      type="button"
                      variant="secondary"
                      size="sm"
                      disabled={target.isPending}
                      className="shrink-0 max-sm:min-h-11 pointer-coarse:min-h-11"
                      onClick={() =>
                        target.mutate({
                          path: { channelId: c.id },
                          body: { expectedVersion: c.version, target: owner },
                        })
                      }
                    >
                      Connect here
                    </Button>
                  </li>
                ))}
              </ul>
            </div>
          ) : null}
        </>
      ) : (
        <>
          <p className="text-sm text-muted-foreground">
            Switching keeps the pairing and cancels pending deliveries and unfinished setup.
          </p>
          {channels.data
            .toSorted((a, b) => Number(here(b)) - Number(here(a)))
            .map((c) => (
              <div key={c.id}>
                {here(c) && <p className="text-xs font-medium">Connected here</p>}
                <ChannelDestination binding={c} target={target} />
                <Link
                  className="text-sm font-medium underline underline-offset-4"
                  to="/channels/$channelId"
                  params={{ channelId: c.id }}
                >
                  Manage {accountLabel(c)}
                </Link>
              </div>
            ))}
        </>
      )}
      {target.isError && <Failure title="Could not switch destination" error={target.error} />}
    </div>
  );
}
