import { useState, useRef } from "react";
import { type Query, useQueries } from "@tanstack/react-query";
import {
  ArrowDown,
  ArrowUp,
  ChevronRight,
  Info,
  Laptop,
  Monitor,
  MonitorCog,
  MonitorPlay,
  RefreshCw,
  Server,
} from "lucide-react";
import type { Runner, Bot } from "../api/generated/types.gen";
import { getRunnerResourcesQueryKey } from "../api/generated/@tanstack/react-query.gen";
import { getRunnerResources } from "../api/generated/sdk.gen";
import { useNow } from "../lib/clock";
import { maxGap, readResources, resourceIssues, sampleInterval, type Reading } from "../lib/runner-resources";
import { runnerAttention, tailcatPath } from "../lib/runners";
import { cn } from "../lib/utils";
import { BotAvatarStack } from "./bot-avatar";
import { SettingsDrawer } from "./dialog";
import { Select } from "./form";
import { Panel, Facts } from "./page";
import { SegmentedControl } from "./segmented-control";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

function platform(os?: string, arch?: string) {
  return [
    os === "darwin" ? "macOS" : os === "linux" ? "Linux" : os,
    arch === "amd64" ? "x86-64" : arch?.toUpperCase(),
  ]
    .filter(Boolean)
    .join(" · ");
}

function clock(at: number) {
  return new Date(at).toLocaleString(undefined, {
    month: "short",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
  });
}

function size(bytes?: number) {
  if (bytes == null) return "—";

  if (bytes > 0 && bytes < 50_000_000) return "<0.1";

  return (bytes / 1e9).toLocaleString(undefined, { maximumFractionDigits: 1 });
}

function rate(n?: number) {
  if (n == null) return "—";

  return n > 0 && n < 5000 ? "<0.01" : (n / 1e6).toFixed(2);
}

function useMachines(runners: Runner[], observedAt: number, foreground: boolean) {
  const now = Math.max(useNow(), observedAt);
  const [seen, setSeen] = useState({ at: 0, times: new Map<string, number>() });

  if (observedAt !== seen.at) {
    const times = new Map<string, number>();

    for (const r of runners) {
      const time = r.runner?.online ? observedAt : seen.times.get(r.id);

      if (time) times.set(r.id, time);
    }

    setSeen({ at: observedAt, times });
  }

  const hosts: [string, Runner | undefined][] = [["local", undefined]];

  for (const env of runners) if (env.kind === "runner") hosts.push([env.id, env]);

  const queries = useQueries({
    queries: hosts.map(([runnerId, env]) => {
      const path = { runnerId };
      // Drop the old counters and cancel pending reads when the page goes into the background.
      const queryKey = [...getRunnerResourcesQueryKey({ path }), foreground];

      return {
        queryKey,
        enabled: foreground && (!env || Boolean(env.runner?.online && env.runner.reportsResources)),
        gcTime: 0,
        staleTime: 0,
        refetchOnWindowFocus: false,
        retry: false,
        refetchInterval: ({ state }: Query<Reading>) => {
          const sample = state.data?.sample;

          const counters =
            sample?.totalTicks != null || sample?.receivedBytes != null || sample?.sentBytes != null;

          return state.status === "success" && state.dataUpdateCount === 1 && counters
            ? 2_000
            : sampleInterval;
        },
        queryFn: async ({ client, signal }) => {
          const prior = client.getQueryState<Reading>(queryKey);
          const { data } = await getRunnerResources({ path, signal, throwOnError: true });

          return readResources(data, prior?.status === "success" ? prior.data : undefined);
        },
      };
    }),
  });

  return hosts.map(([id, env], index) => {
    const q = queries[index];
    const online = !env || Boolean(env.runner?.online);
    const unsupported = online && env && !env.runner?.reportsResources;

    const reading =
      online && env && q.data?.sample.generation !== env.runner?.generation ? undefined : q.data;

    const stale = !online || q.isError || now - q.dataUpdatedAt > maxGap;

    const current = stale ? undefined : reading;
    const cpu = current?.cpu;
    const issues = current ? resourceIssues(current) : [];

    let message: string | undefined;

    if (!online) message = reading ? "Last sample" : "No sample";
    else if (unsupported) message = "Update Agent";
    else if (q.isError) message = reading ? "Refresh failed · Last sample" : "Sample failed";
    else if (!reading) message = "Sampling…";
    else if (stale) message = "Old sample";
    else if (cpu == null) message = reading.sample.totalTicks == null ? "CPU unavailable" : "Waiting for CPU";

    const name = env?.name ?? "Local";

    const system = platform(
      current?.sample.os ?? env?.runner?.os ?? reading?.sample.os,
      current?.sample.arch ?? env?.runner?.arch ?? reading?.sample.arch,
    );

    return {
      id,
      env,
      online,
      name,
      system,
      reading,
      stale,
      cpu,
      issues,
      message,
      lastOnline: seen.times.get(id),
      refresh: online && !unsupported ? () => void q.refetch({ cancelRefetch: false }) : undefined,
      fetching: q.isFetching,
    };
  });
}

type Machine = ReturnType<typeof useMachines>[number];

function Usage({
  label,
  value,
  total,
  warn,
  stale,
}: {
  label: string;
  value?: number;
  total?: number;
  warn: boolean;
  stale: boolean;
}) {
  return (
    <span className="flex min-w-0 flex-col gap-1">
      <span className="text-xs text-muted-foreground @4xl:hidden">{label}</span>
      <span className="text-xs">
        <strong className={cn("text-sm font-semibold", warn && "text-orange")}>{size(value)}</strong> /{" "}
        {size(total)} GB
      </span>
      {value != null && total ? (
        <span className="mt-1 block h-1.5 overflow-hidden rounded-full bg-muted">
          <span
            className={cn(
              "block h-full rounded-full",
              stale ? "bg-muted-foreground" : warn ? "bg-orange-solid" : "bg-green-solid",
            )}
            style={{ width: (value / total) * 100 + "%" }}
          />
        </span>
      ) : null}
    </span>
  );
}

function Trend({ reading, stale }: { reading: Reading; stale: boolean }) {
  if (reading.trend.length < 2)
    return <span className="text-xs text-muted-foreground">{reading.cpu == null ? "" : "Collecting…"}</span>;
  const start = reading.trend[0].at;

  const points = reading.trend
    .map((p) => ((p.at - start) * 100) / (reading.sample.sampledAt - start) + "," + (31 - p.cpu * 0.3))
    .join(" ");

  return (
    <svg
      className={cn(
        "h-7 w-full",
        stale
          ? "text-muted-foreground"
          : reading.cpu != null && reading.cpu >= 85
            ? "text-red"
            : "text-green-solid",
      )}
      role="img"
      aria-label={`CPU over the last ${Math.round((reading.sample.sampledAt - start) / 1000)} seconds`}
      viewBox="0 0 100 32"
      preserveAspectRatio="none"
    >
      <polygon points={`0,32 ${points} 100,32`} fill="currentColor" opacity=".12" />
      <polyline
        points={points}
        stroke="currentColor"
        fill="none"
        strokeWidth="2"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  );
}

function Metrics({ host, detail = false }: { host: Machine; detail?: boolean }) {
  const { reading, stale, issues } = host;

  if (!reading)
    return (
      <span className="hidden text-xs text-muted-foreground @4xl:col-span-4 @4xl:block">
        {host.online ? "No current resource data" : "No saved resource data"}
      </span>
    );
  const { sample: s, cpu } = reading;

  return (
    <>
      <span className="flex min-w-0 flex-col gap-1">
        <span className="text-xs text-muted-foreground @4xl:hidden">CPU · 5 min</span>
        <span className={cn("font-semibold", issues.includes("High CPU") && "text-red")}>
          {cpu == null ? "—" : cpu.toFixed(1) + "%"}{" "}
          <span className={cn("text-xs font-normal text-muted-foreground", !detail && "hidden @4xl:inline")}>
            {s.cores} cores
          </span>
        </span>
        <Trend reading={reading} stale={stale} />
      </span>
      <Usage
        label="Memory used"
        value={s.memoryUsed}
        total={s.memoryTotal}
        warn={issues.includes("High RAM")}
        stale={stale}
      />
      <Usage
        label={detail ? "Workspace disk free" : "Disk free"}
        value={s.diskFree}
        total={s.diskTotal}
        warn={issues.includes("Low disk")}
        stale={stale}
      />
      <span className="col-span-2 flex flex-wrap items-center gap-2 text-xs @4xl:col-span-1 @4xl:flex-col @4xl:items-start @4xl:gap-1">
        <span className="flex items-center gap-1">
          <ArrowDown className="size-3" aria-label="Received" />
          {rate(reading.received)}
        </span>
        <span className="flex items-center gap-1">
          <ArrowUp className="size-3" aria-label="Sent" />
          {rate(reading.sent)}
        </span>
        <span className="text-muted-foreground @4xl:hidden">MB/s</span>
      </span>
    </>
  );
}

const columns =
  "grid items-center gap-x-3 @4xl:grid-cols-[minmax(0,1.8fr)_repeat(3,minmax(0,1fr))_6rem_5.5rem_2.75rem_1rem]";

const rules =
  "Only online machines with a current CPU value enter the ranking. Issues include offline machines, missing CPU data, CPU or memory use of at least 85%, and less than 15% free disk space. CPU charts show up to five minutes. Rates need two samples. Arrows show incoming and outgoing traffic across non-loopback interfaces, including virtual interfaces.";

export type MachineFilter = "all" | "issues";

export function MachineList({
  foreground,
  filter,
  onFilterChange,
  runners,
  dockerHostIds,
  observedAt,
  bots,
  version,
  open,
  test,
}: {
  foreground: boolean;
  filter: MachineFilter;
  onFilterChange: (filter: MachineFilter) => void;
  runners: Runner[];
  dockerHostIds?: ReadonlySet<string>;
  observedAt: number;
  bots: Map<string, Bot[]>;
  version?: string;
  open: (id: string, action?: "desktop" | "install") => void;
  test: (id: string) => void;
}) {
  const hosts = useMachines(runners, observedAt, foreground);
  const [sort, setSort] = useState("low");
  const [help, setHelp] = useState(false);
  const [selected, setSelected] = useState<string>();
  const trigger = useRef<HTMLElement | null>(null);
  const sorter = useRef<HTMLDivElement>(null);
  const active = hosts.find((h) => h.id === selected);
  const affected = hosts.filter((h) => h.cpu == null || h.issues.length);
  const shown = filter === "all" ? hosts : affected;

  const ranked = shown
    .filter((h) => h.cpu != null)
    .sort((a, b) => (a.cpu! - b.cpu!) * (sort === "low" ? 1 : -1));

  const unranked = shown.filter((h) => h.cpu == null);

  function row(host: Machine) {
    const { id, name, env, system, online, reading, stale, issues, message } = host;
    const isDockerOnly = Boolean(dockerHostIds?.has(id));
    const Icon = !env ? Monitor : system.startsWith("Linux") ? Server : Laptop;
    const users = bots.get(id) ?? [];
    const action = isDockerOnly ? undefined : online ? "desktop" : "install";
    const title = isDockerOnly ? "Docker settings" : online ? "Desktop" : "Install command";

    return (
      <div
        key={id}
        data-runner={id}
        className={cn(
          columns,
          "relative grid-cols-[minmax(0,1fr)_3rem_2.75rem_1rem] gap-x-1 gap-y-2 px-3 py-3 @4xl:gap-y-0 text-sm tabular-nums hover:bg-muted/50 @4xl:gap-x-3",
        )}
      >
        <Button
          variant="ghost"
          aria-label={`Details for ${name}`}
          title={name}
          className="static h-auto min-h-11 min-w-0 justify-start gap-2 rounded-md p-0 text-left whitespace-normal after:absolute after:inset-0 hover:bg-transparent focus-visible:border-transparent focus-visible:ring-0 focus-visible:[&>span:first-child]:ring-2 focus-visible:[&>span:first-child]:ring-ring"
          onClick={(e) => {
            trigger.current = e.currentTarget;
            setSelected(id);
          }}
        >
          <span className="grid size-7 shrink-0 place-items-center rounded-lg bg-muted">
            <Icon />
          </span>
          <span className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="flex flex-wrap items-center gap-1">
              <span className="truncate font-semibold">{name}</span>
              <StatusBadge
                status={online ? "done" : "offline"}
                tone={online ? "positive" : "notice"}
                size="sm"
                label={online ? "Online" : "Offline"}
              />
              {isDockerOnly ? (
                <StatusBadge status="done" tone="neutral" size="sm" label="Docker only" />
              ) : null}
            </span>
            <span className="text-xs font-normal text-muted-foreground">
              {[system, env?.config.transport === "tailcat" ? "Tailcat" : null].filter(Boolean).join(" · ")}
              {reading ? <span className="@4xl:hidden"> · {reading.sample.cores} cores</span> : null}
            </span>
          </span>
        </Button>
        <div
          className={cn(
            "col-span-full row-start-2 grid grid-cols-[0.9fr_1.1fr_1.1fr] gap-2 @4xl:contents",
            stale && "text-muted-foreground",
          )}
        >
          <Metrics host={host} />
          <span
            className={cn(
              "flex flex-wrap items-center gap-x-2 gap-y-1 text-xs @4xl:col-span-1 @4xl:col-start-1 @4xl:row-start-2 @4xl:pl-8",
              reading ? "justify-end @4xl:justify-start" : "col-span-full",
            )}
          >
            {message || issues.length ? (
              <span className={cn("font-medium", issues.includes("High CPU") ? "text-red" : "text-orange")}>
                {[message, ...issues].filter(Boolean).join(" · ")}
              </span>
            ) : null}
            {reading ? (
              <time title={clock(reading.sample.sampledAt)} className="text-muted-foreground">
                {stale
                  ? clock(reading.sample.sampledAt)
                  : new Date(reading.sample.sampledAt).toLocaleTimeString(undefined, { hour12: false })}
              </time>
            ) : null}
          </span>
        </div>
        <div className="flex justify-center">
          <span className="hidden @4xl:block">
            <BotAvatarStack bots={users} />
          </span>
          <span className="flex items-center text-xs @4xl:hidden">
            <BotAvatarStack bots={users.slice(0, 1)} />
            {users.length > 1 ? `+${users.length - 1}` : null}
          </span>
        </div>
        <Button
          size="icon"
          variant="ghost"
          className="z-10 size-11"
          title={title}
          aria-label={title + " · " + name}
          onClick={() => open(id, action)}
        >
          {online ? <MonitorPlay /> : <MonitorCog />}
        </Button>
        <ChevronRight className="size-4 text-muted-foreground" />
      </div>
    );
  }

  return (
    <div className="@container">
      <div className="mb-3 flex flex-wrap items-center justify-between gap-1">
        <SegmentedControl
          label="Filter machines"
          value={filter}
          onChange={onFilterChange}
          className="[&_button]:h-11 [&_button]:px-2"
          options={[
            { id: "all", label: `All ${hosts.length}` },
            { id: "issues", label: `Issues ${affected.length}` },
          ]}
        />
        <span className="mr-auto ml-3 hidden text-xs text-muted-foreground @xl:inline">
          {hosts.filter((h) => h.online).length} online · {hosts.filter((h) => !h.online).length} offline
        </span>
        <div ref={sorter} className="flex items-center">
          <Button
            variant="ghost"
            size="icon"
            className="size-11"
            aria-label="Sample rules"
            onClick={() => setHelp(true)}
          >
            <Info />
          </Button>
          <Select
            aria-label="Sort by current CPU usage"
            className="h-11 w-auto px-2 text-xs"
            value={sort}
            onChange={(e) => setSort(e.target.value)}
          >
            <option value="low">CPU · low first</option>
            <option value="high">CPU · high first</option>
          </Select>
        </div>
      </div>
      <Panel className="divide-y divide-border">
        <div
          className={cn(
            columns,
            "hidden min-h-10 bg-muted/50 px-3 text-xs font-medium text-muted-foreground @4xl:grid",
          )}
        >
          <span>Machine</span>
          <span>CPU · 5 min</span>
          <span>Memory used</span>
          <span>Disk free</span>
          <span>In / Out · MB/s</span>
          <span className="text-center">Bots</span>
        </div>
        {/* Keep each keyed row mounted when a second sample moves it into the ranking. */}
        {[
          ...ranked.map(row),
          unranked.length ? (
            <div key="unranked" className="bg-muted/50 px-3 py-2 text-xs text-muted-foreground">
              Unranked · Offline or no current CPU value
            </div>
          ) : null,
          ...unranked.map(row),
        ]}
        {!shown.length ? <p className="p-4 text-sm">No issues.</p> : null}
      </Panel>
      {help ? (
        <SettingsDrawer title="Sample rules" onClose={() => setHelp(false)} footer={null}>
          <p className="text-sm">{rules}</p>
        </SettingsDrawer>
      ) : null}
      {active ? (
        <Details
          host={active}
          users={bots.get(active.id) ?? []}
          version={version}
          close={() => setSelected(undefined)}
          finalFocus={() =>
            trigger.current?.isConnected ? trigger.current : (sorter.current?.querySelector("select") ?? null)
          }
          open={(action) => {
            setSelected(undefined);
            open(active.id, action);
          }}
          test={() => {
            setSelected(undefined);
            open(active.id);
            test(active.id);
          }}
        />
      ) : null}
    </div>
  );
}

function Details({
  host,
  users,
  version,
  close,
  finalFocus,
  open,
  test,
}: {
  host: Machine;
  users: Bot[];
  version?: string;
  close: () => void;
  finalFocus: () => HTMLElement | null;
  open: (action?: "desktop" | "install") => void;
  test: () => void;
}) {
  const { name, env, online, reading, refresh, fetching, lastOnline } = host;
  const s = reading?.sample;
  const attention = env ? runnerAttention(env, version) : undefined;

  const transport =
    env?.config.transport === "tailcat"
      ? ["Tailcat", tailcatPath(env.runner)].filter(Boolean).join(" · ")
      : "Outbound · HTTPS";

  return (
    <SettingsDrawer
      title={name}
      onClose={close}
      finalFocus={finalFocus}
      footer={
        <>
          <Button className="mr-auto min-h-11 px-2" onClick={() => open(online ? "desktop" : "install")}>
            {online ? "Desktop" : "Install cmd"}
          </Button>
          {env ? (
            <>
              <Button variant="ghost" className="min-h-11 px-2" onClick={test}>
                Test connection
              </Button>
              <Button className="min-h-11 px-2" variant="outline" onClick={() => open()}>
                Edit
              </Button>
            </>
          ) : null}
        </>
      }
    >
      <div className="flex flex-wrap items-center gap-2">
        <StatusBadge status={online ? "done" : "offline"} label={online ? "Online" : "Offline"} />
        {online && attention ? <StatusBadge status="needs_attention" label={attention.label} /> : null}
        {host.message || host.issues.length ? (
          <span className="text-sm text-orange">
            {[host.message, ...host.issues].filter(Boolean).join(" · ")}
          </span>
        ) : null}
      </div>
      <section className="shrink-0 space-y-2 text-sm">
        <div className="flex items-center justify-between gap-2">
          <div>
            <h3 className="font-semibold">Resources</h3>
            <p className="text-xs text-muted-foreground">
              {s
                ? (host.stale ? "Last sample · " : "Sampled · ") + clock(s.sampledAt)
                : "No sample available"}
            </p>
          </div>
          {refresh ? (
            <Button size="sm" variant="ghost" className="min-h-11" onClick={refresh} disabled={fetching}>
              <RefreshCw /> Refresh
            </Button>
          ) : null}
        </div>
        {reading ? (
          <Panel className="flex flex-col gap-4 p-4 tabular-nums">
            <Metrics host={host} detail />
          </Panel>
        ) : null}
        <p className="text-xs text-muted-foreground">
          Memory excludes available memory on Linux and free and inactive pages on macOS. Disk space is for
          the default workspace volume. Network rates include virtual interfaces and exclude loopback.
        </p>
      </section>
      <h3 className="text-sm font-semibold">Hardware</h3>
      <Panel className="shrink-0">
        <Facts
          rows={[
            ["System", s?.system || host.system || "Unknown"],
            ["Architecture", platform(undefined, s?.arch ?? env?.runner?.arch) || "Unknown"],
            ["Processor", s?.processor || "Unknown"],
            ["Logical cores", s?.cores ?? "Unknown"],
          ]}
        />
      </Panel>
      <h3 className="text-sm font-semibold">Connection</h3>
      <Panel className="shrink-0">
        <Facts
          rows={[
            ["Connection", env ? transport : "Local service"],
            ["Agent version", env ? env.runner?.version || "Unknown" : "Not applicable"],
            ["Last online", online ? "Now" : lastOnline ? clock(lastOnline) : "Unknown"],
            ["Bots", users.map((u) => u.name).join(", ") || "None"],
          ]}
        />
      </Panel>
    </SettingsDrawer>
  );
}
