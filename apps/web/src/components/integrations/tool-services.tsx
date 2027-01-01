import { ToolAccess } from "./plugin-scope";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { listPluginsOptions, listBotsOptions } from "../../api/generated/@tanstack/react-query.gen";
import { Failure } from "../feedback";
import { Select } from "../form";
import { buttonVariants } from "../ui/button";
import { StatusBadge } from "../ui/status-badge";
import { CapabilityActions, ManagePlugin } from "./capability-actions";
import { WorkbenchSurface } from "./workbench";

export function ToolServices({
  search,
  hasServers,
  clear,
  adding,
  close,
  target,
  onMcp,
}: {
  search: string;
  hasServers: boolean;
  clear: () => void;
  adding: boolean;
  close: () => void;
  target?: string;
  onMcp: () => void;
}) {
  const query = useQuery({ ...listPluginsOptions(), refetchInterval: 5000 });
  const [selected, setSelected] = useState(target);
  const bots = useQuery(listBotsOptions());
  const botId = selected ?? bots.data?.bots.find((bot) => bot.id === "default")?.id ?? bots.data?.bots[0]?.id;
  const term = search.trim().toLowerCase();

  const services =
    query.data?.installed.filter(
      ({ manifest }) =>
        manifest.tools &&
        [manifest.name, ...manifest.tools.definitions.map((tool) => tool.name)].some((name) =>
          name.toLowerCase().includes(term),
        ),
    ) ?? [];

  const [installed, setInstalled] = useState("");

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <ManagePlugin target={selected} />
        {services.length ? (
          <div className="flex flex-wrap gap-2">
            <Select
              aria-label="Bot for tool grants"
              value={botId ?? ""}
              className="w-36"
              onChange={(event) => setSelected(event.target.value)}
            >
              {bots.data?.bots.map((bot) => (
                <option key={bot.id} value={bot.id} disabled={bot.settingsReadOnly}>
                  {bot.name}
                </option>
              ))}
            </Select>
            {botId && bots.data?.bots.some((bot) => bot.id === botId && !bot.settingsReadOnly) ? (
              <Link
                className={buttonVariants({ size: "sm", variant: "outline" })}
                to="/b/$botId/integrations"
                params={{ botId }}
                search={{ section: "plugins" }}
              >
                Manage grants
              </Link>
            ) : null}
          </div>
        ) : null}
      </div>
      {query.isError ? (
        <Failure title="Could not load tool plugins" error={query.error} retry={() => void query.refetch()} />
      ) : null}
      {installed ? (
        <p role="status" className="break-words text-sm">
          Installed {installed}. Review access below. Use Manage grants for individual tools.
        </p>
      ) : null}
      <CapabilityActions
        kind="Tool"
        search={search}
        target={selected ?? target}
        adding={adding}
        close={close}
        empty={!hasServers && !services.length}
        onMcp={onMcp}
        onInstalled={(plugin) => {
          clear();
          setInstalled(plugin.manifest.name);
        }}
      />
      {services.length ? (
        <WorkbenchSurface>
          <ul className="divide-y divide-border">
            {services.map(({ manifest, enabled, tools }) => {
              const reload = query.data?.reloads.find((item) => item.name === manifest.name);
              const failed = reload?.status === "error" || reload?.status === "missing";

              return (
                <li key={manifest.name} className="flex flex-wrap items-center justify-between gap-2 p-4">
                  <div className="min-w-0 break-words">
                    <h3 className="text-sm font-medium">
                      <Link
                        to="/integrations"
                        search={{ section: "plugins", plugin: manifest.name, target: botId }}
                        className="underline"
                        aria-label={`Manage ${manifest.name}`}
                      >
                        {manifest.name}
                      </Link>
                    </h3>
                    <p className="text-xs text-muted-foreground">
                      Plugin · {manifest.tools?.definitions.length}{" "}
                      {manifest.tools?.definitions.length === 1 ? "tool" : "tools"}
                    </p>
                    {tools ? <ToolAccess tools={tools} /> : null}
                  </div>
                  <StatusBadge
                    status={failed ? "failed" : enabled ? "done" : "idle"}
                    label={failed ? "Reload failed" : enabled ? "Enabled" : "Off"}
                  />
                </li>
              );
            })}
          </ul>
        </WorkbenchSurface>
      ) : !hasServers && !term ? (
        <WorkbenchSurface className="p-4 text-sm text-muted-foreground">
          No tool services yet. Add a tool or choose a preset below.
        </WorkbenchSurface>
      ) : null}
    </>
  );
}
