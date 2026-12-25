import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { listBotsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { setPluginToolScope } from "../../api/generated/sdk.gen";
import type { Bot, PluginToolAccess, PluginToolsStatus } from "../../api/generated/types.gen";
import { Select } from "../form";
import { Button } from "../ui/button";
import { Failure } from "../feedback";

export function toolScope(botId: string) {
  return botId ? { shared: false, botId } : { shared: true };
}

export function botLabel(bots: Bot[] | undefined, id: string) {
  const bot = bots?.find((item) => item.id === id);

  if (!bot) return id;

  return bots?.some((item) => item.id !== id && item.name === bot.name)
    ? bot.name + " (" + id + ")"
    : bot.name;
}

export function toolAudience({ shared, botIds }: PluginToolAccess, bots: Bot[] | undefined) {
  if (shared && bots?.every((bot) => bot.id && botIds.includes(bot.id))) return "All current and future Bots";

  const current = botIds.map((id) => botLabel(bots, id)).join(", ");

  return (current || "No current Bots") + (shared ? " + future Bots" : "");
}

export function ScopePicker({
  value,
  change,
  pending,
  name,
  email = name === "email",
}: {
  value: string;
  change: (id: string) => void;
  pending: boolean;
  name?: string;
  email?: boolean;
}) {
  const bots = useQuery(listBotsOptions());

  return (
    <div className="space-y-1 text-sm">
      <label className="block space-y-1">
        <span>{name ? "Replace tool access for " + name : "Tool access for new plugins"}</span>
        <Select value={value} onChange={(e) => change(e.target.value)} disabled={pending}>
          <option value="">All current and future Bots</option>
          {bots.data?.bots
            .filter((bot) => bot.id)
            .map((bot) => (
              <option key={bot.id} value={bot.id}>
                Only {bot.id && botLabel(bots.data?.bots, bot.id)}
              </option>
            ))}
          {value && !bots.data?.bots.some((bot) => bot.id === value) ? (
            <option value={value} disabled>
              Unavailable Bot ({value})
            </option>
          ) : null}
        </Select>
      </label>
      <p className="text-muted-foreground">
        {email
          ? "This grants read access only. Each Bot can use only its own email subscriptions."
          : "Bots share tool settings and credentials."}{" "}
        {name
          ? "Applying this choice replaces all individual tool selections. Event subscriptions stay unchanged."
          : "Updates keep existing access."}
      </p>
      {bots.isError ? <Failure title="Could not load Bots" error={bots.error} /> : null}
    </div>
  );
}

export function ToolAccess({ tools }: { tools: PluginToolsStatus }) {
  const bots = useQuery(listBotsOptions());

  return (
    <ul className="break-words text-sm text-muted-foreground">
      {tools.access.map((access) => (
        <li key={access.tool}>
          {access.tool} · {toolAudience(access, bots.data?.bots)}
        </li>
      ))}
    </ul>
  );
}

export function ManageScope({
  name,
  tools,
  refresh,
}: {
  name: string;
  tools: PluginToolsStatus;
  refresh: () => Promise<void[]>;
}) {
  const [choice, setChoice] = useState<{ botId: string; expectedTools: string[] }>();

  const save = useMutation({
    mutationFn: ({ botId, expectedTools }: { botId: string; expectedTools: string[] }) =>
      setPluginToolScope({
        path: { name },
        body: { ...toolScope(botId), expectedTools },
        throwOnError: true,
      }),
    onSuccess: async () => {
      await refresh();
      setChoice(undefined);
    },
  });

  return (
    <div className="space-y-2">
      <ToolAccess tools={tools} />
      {choice === undefined ? (
        <Button
          size="sm"
          variant="outline"
          onClick={() => setChoice({ botId: "", expectedTools: tools.access.map(({ tool }) => tool) })}
        >
          Change tool access
        </Button>
      ) : (
        <>
          <ScopePicker
            name={name}
            value={choice.botId}
            change={(botId) => setChoice({ ...choice, botId })}
            pending={save.isPending}
          />
          <div className="flex flex-wrap gap-2">
            <Button size="sm" disabled={save.isPending} onClick={() => save.mutate(choice)}>
              Replace tool access
            </Button>
            <Button
              size="sm"
              variant="secondary"
              disabled={save.isPending}
              onClick={() => setChoice(undefined)}
            >
              Cancel
            </Button>
          </div>
          {save.isError ? <Failure title="Could not change tool access" error={save.error} /> : null}
        </>
      )}
    </div>
  );
}
