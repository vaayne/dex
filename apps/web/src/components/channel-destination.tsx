import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  listBotsOptions,
  listChannelsOptions,
  listProjectsOptions,
  setChannelTargetMutation,
} from "../api/generated/@tanstack/react-query.gen";
import type { ChannelBinding } from "../api/generated/types.gen";
import { AdaptiveOverlay } from "./dialog";
import { Button } from "./ui/button";
import { Failure, Loading } from "./feedback";
import { Field, Select } from "./form";
import { channelInfo } from "./channel-kit";

export function useChannelDestinations() {
  const client = useQueryClient();
  const channels = useQuery({ ...listChannelsOptions(), refetchInterval: 3000, staleTime: 0 });

  const target = useMutation({
    ...setChannelTargetMutation(),
    onSettled: async () => {
      await Promise.all(
        ["listChannels", "listBots", "getNotificationTargets", "listAutomations"].map((_id) =>
          client.invalidateQueries({ queryKey: [{ _id }] }),
        ),
      );
    },
  });

  return { channels, target };
}

export function ChannelDestination({
  binding,
  target,
  home,
}: {
  binding: ChannelBinding;
  target: ReturnType<typeof useChannelDestinations>["target"];
  home?: number;
}) {
  const projects = useQuery(listProjectsOptions());
  const bots = useQuery(listBotsOptions());
  const byName = Map.groupBy(projects.data?.projects ?? [], (p) => p.name);

  const botOptions =
    bots.data?.bots.filter((b) => b.id && (!home || b.activity?.mainSessionId !== home)) ?? [];

  const selected = binding.targetSessionId;

  const label = home
    ? "Send messages to"
    : channelInfo[binding.platform].name + " · " + (binding.accountId || binding.address);

  return (
    <Field label={label}>
      {({ id }) => (
        <Select
          id={id}
          disabled={target.isPending || !bots.data || !projects.data}
          value={selected}
          onChange={(event) => {
            const value = event.target.value;
            const project = projects.data?.projects.find((p) => String(p.mainSessionId) === value);
            const bot = botOptions.find((b) => String(b.activity?.mainSessionId || b.id) === value);

            const destination = project
              ? { projectId: project.id }
              : bot
                ? { botId: bot.id }
                : { targetSessionId: Number(value) };

            target.mutate({
              body: { channelId: binding.id, expectedVersion: binding.version, ...destination },
            });
          }}
        >
          {home && <option value={home}>Bot Main</option>}
          {botOptions.map((b) => (
            <option key={b.id} value={b.activity?.mainSessionId || b.id}>
              {b.name} · Bot Main
            </option>
          ))}
          {projects.data?.projects.map((p) => (
            <option key={p.id} value={p.mainSessionId}>
              {p.name} · Project Main{byName.get(p.name)?.length === 1 ? "" : ` #${p.mainSessionId}`}
            </option>
          ))}
        </Select>
      )}
    </Field>
  );
}

export function ChannelPicker({ mainId, name }: { mainId: number; name: string }) {
  const [open, setOpen] = useState(false);

  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>
        Channels
      </Button>
      {open && <ChannelDialog mainId={mainId} name={name} close={() => setOpen(false)} />}
    </>
  );
}

function ChannelDialog({ mainId, name, close }: { mainId: number; name: string; close: () => void }) {
  const { channels, target } = useChannelDestinations();
  const rows = channels.data?.filter((c) => c.accountId || c.version > 0);

  return (
    <AdaptiveOverlay
      title={name + " · Channels"}
      pending={target.isPending}
      onClose={close}
      footer={null}
      showClose
    >
      <div className="flex flex-col gap-4">
        {channels.isPending ? (
          <Loading />
        ) : channels.error ? (
          <Failure error={channels.error} />
        ) : !rows?.length ? (
          <p>Connect a channel in Bot settings first.</p>
        ) : (
          <>
            <p className="text-sm text-muted-foreground">
              Choose where each channel sends messages. Switching keeps the pairing and cancels pending
              deliveries and unfinished setup.
            </p>
            {rows.map((c) => (
              <div key={c.id}>
                {c.targetSessionId === mainId && <p className="text-xs font-medium">Connected here</p>}
                <ChannelDestination binding={c} target={target} />
                <Link
                  className="text-sm font-medium underline underline-offset-4"
                  to="/channels/$channelId"
                  params={{ channelId: c.id }}
                  onClick={close}
                >
                  Manage {channelInfo[c.platform].name} · {c.accountId || c.address}
                </Link>
              </div>
            ))}
          </>
        )}
        {target.isError && <Failure title="Could not switch destination" error={target.error} />}
      </div>
    </AdaptiveOverlay>
  );
}
