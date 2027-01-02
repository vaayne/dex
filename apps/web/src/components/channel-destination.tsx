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
import type { ChannelBinding, ChannelTarget } from "../api/generated/types.gen";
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

function accountLabel(c: ChannelBinding) {
  return channelInfo[c.platform].name + " · " + (c.accountId || c.id);
}

export function ChannelPicker({
  owner,
  name,
  disabled,
}: {
  owner: ChannelTarget;
  name: string;
  disabled?: boolean;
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
          <ChannelList owner={owner} />
        </AdaptiveOverlay>
      )}
    </>
  );
}

export function ChannelList({ owner }: { owner: ChannelTarget }) {
  const channels = useQuery({ ...listChannelsOptions(), refetchInterval: 3000, staleTime: 0 });
  const target = useChannelSwitch();
  const navigate = useNavigate();
  const client = useQueryClient();

  const create = useMutation({
    ...createChannelMutation(),
    onSuccess: (binding) => {
      void client.invalidateQueries({ queryKey: [{ _id: "listChannels" }] });
      void navigate({ to: "/channels/$channelId", params: { channelId: binding.id } });
    },
  });

  const here = (c: ChannelBinding) => keyOf(c.target) === keyOf(owner);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap gap-2">
        {(["telegram", "feishu", "wechat"] as const).map((platform) => (
          <Button
            key={platform}
            variant="secondary"
            size="sm"
            disabled={create.isPending}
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
        <Failure error={channels.error} />
      ) : (
        channels.data.length > 0 && (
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
        )
      )}
      {target.isError && <Failure title="Could not switch destination" error={target.error} />}
    </div>
  );
}
