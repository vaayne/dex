import { useEffect, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  ArrowLeft,
  ArrowUpRight,
  Box,
  ChevronRight,
  CircleCheck,
  Copy,
  Download,
  Laptop,
  Plus,
  RefreshCw,
  Search,
  Server,
  ShieldAlert,
} from "lucide-react";
import { listOarRuntimes, setupOar, type OarEvent, type OarRuntime } from "../api/oar";
import { listRunnersOptions } from "../api/generated/@tanstack/react-query.gen";
import { listProviderModels } from "../api/generated/sdk.gen";
import type { Settings } from "../api/generated/types.gen";
import { useApp } from "../lib/app-state";
import { errorText } from "../lib/queries";
import { cn } from "../lib/utils";
import { Failure, Loading, Spinner } from "./feedback";
import { Input, RadioSegments, Select } from "./form";
import { IconButton } from "./icon-button";
import { Facts } from "./page";
import { ProviderLogo, providerKind } from "./provider-logo";
import { Button } from "./ui/button";

const popular = ["codex", "claude", "antigravity", "opencode", "cursor", "pi"];

const names = new Map([
  ["codex", "Codex"],
  ["claude", "Claude Code"],
  ["antigravity", "Antigravity"],
  ["opencode", "OpenCode"],
  ["cursor", "Cursor"],
  ["pi", "Pi"],
  ["kimi", "Kimi Code"],
  ["dsh", "DeepSeek Harness"],
  ["grok", "Grok CLI"],
  ["qwen", "Qwen Code"],
  ["factory", "Factory Droid"],
  ["devin", "Devin"],
  ["vibe", "Mistral Vibe"],
  ["codebuddy", "CodeBuddy"],
  ["qoder", "Qoder"],
  ["muse", "Muse"],
  ["bottega", "Bottega"],
  ["morph", "Mister Morph"],
  ["dim", "Dim"],
  ["bub", "Bub"],
  ["minimax-code", "MiniMax Code"],
  ["fx", "fx"],
  ["oi", "oi"],
]);

const manualInstall = new Set(["cursor", "morph"]);

const popularSet = new Set(popular);

const access =
  "Native tools can run commands and change files on this Runner without asking. Dex MCP approvals still apply.";

export function runtimeName(id: string) {
  return names.get(id) ?? id;
}

export function oarRuntimeOptions(runnerId: string) {
  return {
    queryKey: ["oar-runtimes", runnerId],
    queryFn: ({ signal }: { signal: AbortSignal }) => listOarRuntimes(runnerId, signal),
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    retry: false,
    staleTime: 30_000,
  };
}

function statusOf(runtime: OarRuntime) {
  if (runtime.installation !== "available") {
    if (runtime.installation === "unknown") return "Check installation";

    return runtime.installation === "not_found" && !manualInstall.has(runtime.id)
      ? "Install"
      : "Manual setup";
  }

  if (runtime.status === "logged_out") return "Sign in";

  if (runtime.status === "logged_in") return "Ready";

  return "Installed";
}

function Status({ label }: { label: string }) {
  return (
    <span
      className={cn(
        "inline-flex shrink-0 items-center gap-1 text-xs text-muted-foreground",
        (label === "Ready" || label === "Added") && "text-green",
        label === "Sign in" && "text-orange",
      )}
    >
      {label === "Ready" || label === "Added" ? <CircleCheck className="size-3" aria-hidden /> : null}
      {label}
    </span>
  );
}

function RuntimeIcon({ id, large = false }: { id: string; large?: boolean }) {
  return (
    <span
      className={cn(
        "grid shrink-0 place-items-center rounded-lg border border-border bg-card text-foreground",
        large ? "size-12 [&>svg]:size-6" : "size-8 [&>svg]:size-4",
      )}
    >
      <ProviderLogo
        kind={providerKind({ id, name: runtimeName(id) })}
        className={large ? "size-6" : "size-4"}
      />
    </span>
  );
}

function CommandText({ text }: { text: string }) {
  const { notify } = useApp();

  return (
    <div className="flex items-center gap-2 rounded-md border border-border bg-muted py-1 ps-3 pe-1">
      <code className="min-w-0 flex-1 select-all wrap-anywhere font-mono text-xs">{text}</code>
      <IconButton
        label="Copy command"
        className="max-sm:size-11"
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(text);
            notify("Copied command.");
          } catch {
            notify("Select the command to copy it.");
          }
        }}
      >
        <Copy className="size-4" aria-hidden />
      </IconButton>
    </div>
  );
}

export function CliProviderPicker({
  settings,
  onManual,
}: {
  settings: Settings;
  onManual: (runnerId: string, runtimeId: string, name: string, runnerName: string) => void;
}) {
  const [runnerId, setRunnerId] = useState("local");
  const [selectedId, setSelectedId] = useState("");
  const [search, setSearch] = useState("");
  const [showDetail, setShowDetail] = useState(false);
  const runners = useQuery({ ...listRunnersOptions(), staleTime: 0 });
  const machines = runners.data?.runners.filter((runner) => runner.kind === "runner") ?? [];
  const runner = machines.find((machine) => machine.id === runnerId);
  const runnerName = runnerId === "local" ? "Local" : (runner?.name ?? runnerId);
  const offline = runner?.runner?.online === false;

  const catalog = useQuery({
    ...oarRuntimeOptions(runnerId),
    enabled: !offline,
  });

  const saved = new Set(
    settings.providers.flatMap((provider) =>
      provider.api === "oar" && (provider.runnerId || "local") === runnerId && provider.args
        ? [provider.args]
        : [],
    ),
  );

  const query = search.trim().toLowerCase();
  const catalogById = new Map(catalog.data?.map((runtime) => [runtime.id, runtime]));
  const featured = popular.flatMap((id) => catalogById.get(id) ?? []);
  const more = (catalog.data ?? []).filter((runtime) => !popularSet.has(runtime.id));

  const groups = [
    { title: "Popular", runtimes: featured },
    { title: "More runtimes", runtimes: more },
  ].map(({ title, runtimes }) => ({
    title,
    runtimes: runtimes.filter(({ id }) => `${runtimeName(id)} ${id}`.toLowerCase().includes(query)),
  }));

  const visible = groups.flatMap(({ runtimes }) => runtimes);
  const runtime = visible.find(({ id }) => id === selectedId) ?? visible[0];
  const missingNode = catalog.isError && errorText(catalog.error).includes("Node.js");
  const searchRef = useRef<HTMLInputElement>(null);
  const returnRef = useRef<HTMLButtonElement>(null);

  function checkRunner() {
    void runners.refetch();

    if (!offline) void catalog.refetch();
  }

  function changeSearch(value: string) {
    setSelectedId("");
    setSearch(value);
  }

  return (
    <div className="space-y-3">
      <Button
        variant="outline"
        size="sm"
        className="max-sm:min-h-11"
        onClick={() => onManual(runnerId, "", "", runnerName)}
      >
        Manual setup
      </Button>
      <div className="min-w-0 shrink-0 overflow-hidden rounded-xl border border-border bg-card">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3 sm:px-4">
          <label className="flex min-w-0 items-center gap-2 text-sm text-muted-foreground">
            <span>Runner</span>
            {runnerId === "local" ? (
              <Laptop className="size-4 shrink-0" aria-hidden />
            ) : (
              <Server className="size-4 shrink-0" aria-hidden />
            )}
            <Select
              className="max-w-64 border border-border shadow-none max-sm:h-11"
              value={runnerId}
              onChange={(event) => {
                setRunnerId(event.target.value);
                changeSearch("");
                setShowDetail(false);
              }}
            >
              <option value="local">Local</option>
              {machines.map((machine) => (
                <option key={machine.id} value={machine.id}>
                  {machine.name}
                </option>
              ))}
            </Select>
          </label>
          <div className="flex items-center gap-2">
            {runner?.runner?.os ? (
              <span className="text-xs text-muted-foreground">{runner.runner.os}</span>
            ) : null}
            <span
              role="status"
              className={cn(
                "text-xs text-muted-foreground",
                catalog.isSuccess && !offline && !catalog.isFetching && "text-green",
                (missingNode || offline) && "text-orange",
              )}
            >
              {offline
                ? "Offline"
                : catalog.isFetching
                  ? "Checking Runner…"
                  : missingNode
                    ? "Node.js 24+ required"
                    : catalog.isSuccess
                      ? "OAR ready"
                      : null}
            </span>
            <IconButton
              label="Check Runner"
              className="max-sm:size-11"
              disabled={catalog.isFetching || runners.isFetching}
              onClick={() => void checkRunner()}
            >
              <RefreshCw className="size-4" aria-hidden />
            </IconButton>
          </div>
        </div>
        {runners.isError ? (
          <div className="border-b border-border p-3">
            <Failure title="Could not load Runners" error={runners.error} />
          </div>
        ) : null}
        {offline || missingNode ? (
          <div className="mx-auto flex max-w-lg flex-col gap-3 p-5 sm:p-8">
            <h3 className="font-semibold">
              {offline ? "Runner offline" : `Install Node.js 24+ on ${runnerName}`}
            </h3>
            <p className="text-sm text-muted-foreground">
              {offline
                ? `Reconnect ${runnerName} and check the Runner again.`
                : "Dex bundles the dex-oar runtime daemon and requires Node.js 24 or newer for the user who runs Dex or dex-agent. Install or upgrade Node.js, then check the Runner again."}
            </p>
            {missingNode ? <CommandText text="node --version" /> : null}
          </div>
        ) : catalog.isError ? (
          <div className="p-4">
            <Failure
              title="Could not check OAR on this Runner"
              error={catalog.error}
              retry={() => void checkRunner()}
            />
          </div>
        ) : catalog.isPending ? (
          <Loading label="Checking Runner" bare rows={2} />
        ) : (
          <div className="min-w-0">
            <div className={cn("min-w-0 bg-sidebar", showDetail && runtime && "hidden")}>
              <div className="sticky top-0 z-10 bg-sidebar px-3 pt-3 pb-2">
                <label className="flex items-center gap-1 rounded-md border border-border bg-card px-2">
                  <Search className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                  <Input
                    ref={searchRef}
                    aria-label="Search runtimes"
                    type="search"
                    placeholder={`Search ${catalog.data.length} runtimes`}
                    value={search}
                    className="min-w-0 shadow-none max-sm:h-11"
                    onChange={(event) => changeSearch(event.target.value)}
                  />
                </label>
              </div>
              <div className="space-y-3 px-3 pb-3">
                {groups.map(({ title, runtimes }) =>
                  runtimes.length ? (
                    <section key={title}>
                      <h3 className="px-2 py-2 text-xs font-medium text-muted-foreground">{title}</h3>
                      <ul className="space-y-1">
                        {runtimes.map((item) => (
                          <li key={item.id}>
                            <button
                              type="button"
                              aria-pressed={runtime?.id === item.id}
                              className={cn(
                                "flex min-h-11 w-full items-center gap-2 rounded-md border border-transparent px-2 py-1.5 text-left text-sm hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring",
                                runtime?.id === item.id &&
                                  showDetail &&
                                  "border-border bg-accent text-accent-foreground",
                              )}
                              onClick={() => {
                                setSelectedId(item.id);

                                setShowDetail(true);
                                requestAnimationFrame(() => {
                                  returnRef.current?.focus({ preventScroll: true });
                                  returnRef.current?.scrollIntoView({ block: "nearest" });
                                });
                              }}
                            >
                              <RuntimeIcon id={item.id} />
                              <span className="min-w-0 flex-1 wrap-anywhere font-medium">
                                {runtimeName(item.id)}
                              </span>
                              <Status label={saved.has(item.id) ? "Added" : statusOf(item)} />
                              <ChevronRight className="size-3 shrink-0 text-muted-foreground" aria-hidden />
                            </button>
                          </li>
                        ))}
                      </ul>
                    </section>
                  ) : null,
                )}
                {!visible.length ? (
                  <div className="px-2 py-4 text-sm text-muted-foreground">
                    {query ? "No runtimes found." : "OAR reported no runtimes."}
                    {query ? (
                      <Button variant="ghost" size="sm" onClick={() => changeSearch("")}>
                        Clear search
                      </Button>
                    ) : null}
                  </div>
                ) : null}
              </div>
            </div>
            {showDetail && runtime ? (
              <div className={cn("min-w-0", !showDetail && "hidden")}>
                <Button
                  ref={returnRef}
                  className="m-2 min-h-11 self-start"
                  variant="ghost"
                  onClick={() => {
                    setShowDetail(false);
                    requestAnimationFrame(() => searchRef.current?.focus());
                  }}
                >
                  <ArrowLeft aria-hidden /> All runtimes
                </Button>
                <CliRuntimeDetail
                  key={`${runnerId}/${runtime.id}/${showDetail}`}
                  runtime={runtime}
                  runnerId={runnerId}
                  runnerName={runnerName}
                  checkedAt={catalog.dataUpdatedAt}
                  checking={catalog.isFetching}
                  added={saved.has(runtime.id)}
                  onCheck={() => void checkRunner()}
                  onAdd={() => onManual(runnerId, runtime.id, runtimeName(runtime.id), runnerName)}
                />
              </div>
            ) : null}
          </div>
        )}
      </div>
    </div>
  );
}

function CliRuntimeDetail({
  runtime,
  runnerId,
  runnerName,
  checkedAt,
  checking,
  added,
  onCheck,
  onAdd,
}: {
  runtime: OarRuntime;
  runnerId: string;
  runnerName: string;
  checkedAt: number;
  checking: boolean;
  added: boolean;
  onCheck: () => void;
  onAdd: () => void;
}) {
  const { notify } = useApp();
  const name = runtimeName(runtime.id);
  const detectedStatus = statusOf(runtime);
  const [line, setLine] = useState<"v1" | "v2">("v2");
  const [expanded, setExpanded] = useState(false);
  const [action, setAction] = useState<"install" | "login" | null>(null);
  const [setupError, setSetupError] = useState("");
  const [authUrl, setAuthUrl] = useState("");
  const [deviceCode, setDeviceCode] = useState("");
  const [manual, setManual] = useState<{ action: "install" | "login"; command: string } | null>(null);
  const operation = useRef<AbortController | null>(null);
  useEffect(() => () => operation.current?.abort(), []);

  const available = runtime.installation === "available";
  const canList = available && runtime.status !== "logged_out";

  const models = useQuery({
    queryKey: ["oar-models", runnerId, runtime.id, checkedAt],
    queryFn: async ({ signal }) => {
      const { data } = await listProviderModels({
        body: { api: "oar", command: "dex-oar", args: runtime.id, runnerId },
        signal,
        throwOnError: true,
      });

      return data.models;
    },
    enabled: canList && !checking && action === null,
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
    staleTime: Infinity,
    retry: false,
    gcTime: 0,
  });

  const loginCommand = `npx -y @botiverse/oar-cli account login ${runtime.id}`;
  const release = runtime.id === "opencode" ? line : undefined;
  const installCommand = `npx -y @botiverse/oar-cli install ${runtime.id}${release ? ` --line ${release}` : ""}`;
  const busy = checking || action !== null;

  function stopSetup() {
    operation.current?.abort();
    operation.current = null;
    setAction(null);
    setAuthUrl("");
    setDeviceCode("");
  }

  async function runSetup(next: "install" | "login") {
    if (busy || operation.current) return;

    const controller = new AbortController();
    operation.current = controller;
    setAction(next);
    setSetupError("");
    setAuthUrl("");
    setDeviceCode("");
    setManual(null);

    const onEvent = (event: OarEvent) => {
      if (controller.signal.aborted) return;

      if (event.url && /^https:\/\//i.test(event.url)) setAuthUrl(event.url);

      if (event.code) setDeviceCode(event.code);

      if (event.kind === "manual")
        setManual({ action: next, command: next === "login" ? loginCommand : installCommand });
    };

    try {
      await setupOar(
        { runnerId, action: next, runtimeId: runtime.id, line: next === "install" ? release : undefined },
        onEvent,
        controller.signal,
      );

      if (!controller.signal.aborted) onCheck();
    } catch (error) {
      if (!controller.signal.aborted) setSetupError(errorText(error));
    } finally {
      if (!controller.signal.aborted) {
        operation.current = null;
        setAction(null);
        setAuthUrl("");
        setDeviceCode("");
      }
    }
  }

  const modelList = models.data ?? [];
  const ready = canList && !models.isError && modelList.length > 0;
  const fallback = manual && (manual.action === "install" ? !available : !ready) ? manual : null;

  async function copySignInLink() {
    try {
      await navigator.clipboard.writeText(authUrl);
      notify("Copied sign-in link.");
    } catch {
      notify("Could not copy the sign-in link. Open the sign-in page or use the terminal command.");
    }
  }

  let label = detectedStatus;

  if (added) label = "Added";
  else if (ready) label = "Ready";
  else if (canList) label = "Installed";

  return (
    <section className="flex flex-1 flex-col gap-4 p-4 sm:p-5" aria-label={name}>
      <div className="flex min-w-0 items-center gap-3">
        <RuntimeIcon id={runtime.id} large />
        <div className="min-w-0 flex-1">
          <h3 className="wrap-anywhere text-xl font-semibold tracking-tight">{name}</h3>
          <p className="wrap-anywhere text-xs text-muted-foreground">
            {runtime.status === "logged_in"
              ? "Signed in"
              : available
                ? "Installed"
                : runtime.installation === "not_found"
                  ? "Not installed"
                  : "Installation unverified"}
            {runtime.version ? ` · ${runtime.version}` : ""}
          </p>
        </div>
        <Status label={label} />
      </div>

      {action ? (
        <div className="space-y-3 rounded-lg border border-border p-3">
          <p role="status" className="flex items-center gap-2 text-sm font-medium">
            <Spinner />
            {action === "install" ? `Installing ${name}…` : `Waiting for ${name} sign-in…`}
          </p>
          {deviceCode ? (
            <div className="space-y-2">
              <p className="text-sm">Enter this device code in your browser.</p>
              <code className="inline-block max-w-full select-all wrap-anywhere rounded-md bg-muted px-3 py-2 font-mono text-lg">
                {deviceCode}
              </code>
            </div>
          ) : null}
          {authUrl ? (
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
              <a
                href={authUrl}
                target="_blank"
                rel="noopener noreferrer"
                className="inline-flex min-h-11 items-center gap-1 text-sm font-medium text-sidebar-accent-foreground underline"
              >
                Open sign-in page <ArrowUpRight className="size-4" aria-hidden />
              </a>
              <Button variant="outline" className="min-h-11" onClick={() => void copySignInLink()}>
                <Copy aria-hidden /> Copy sign-in link
              </Button>
            </div>
          ) : null}
          {action === "install" ? (
            <p className="text-sm text-muted-foreground">
              Closing this window can leave the installer running on {runnerName}.
            </p>
          ) : (
            <Button size="sm" variant="outline" onClick={stopSetup}>
              Cancel setup
            </Button>
          )}
        </div>
      ) : null}

      {fallback ? (
        <div className="space-y-2 rounded-lg border border-border p-3">
          <p className="text-sm font-medium">Continue in a terminal on {runnerName}.</p>
          <CommandText text={fallback.command} />
          <Button size="sm" variant="outline" disabled={busy} onClick={onCheck}>
            {fallback.action === "login" ? "Check sign-in" : "Check installation"}
          </Button>
        </div>
      ) : null}

      {setupError ? <Failure title="CLI setup failed" error={setupError} /> : null}

      {fallback && !available ? null : detectedStatus === "Install" ? (
        <div className="space-y-3">
          <h4 className="text-sm font-semibold">Install on {runnerName}</h4>
          <p className="text-sm text-muted-foreground">
            OAR runs the vendor installer using the Runner account.
          </p>
          {release ? (
            <RadioSegments
              label="OpenCode release line"
              options={[
                { value: "v2", label: "OpenCode v2" },
                { value: "v1", label: "OpenCode v1" },
              ]}
              value={line}
              onChange={(value) => {
                if (!busy) setLine(value);
              }}
            />
          ) : null}
          <CommandText text={installCommand} />
          <Button
            className="min-h-11 w-full rounded-md"
            disabled={busy}
            onClick={() => void runSetup("install")}
          >
            <Download aria-hidden /> Install {name}
          </Button>
        </div>
      ) : !available ? (
        <div className="space-y-3">
          <h4 className="text-sm font-semibold">
            {detectedStatus === "Check installation" ? "Check installation" : "Manual setup required"}
          </h4>
          <p className="text-sm text-muted-foreground">
            {runtime.id === "cursor"
              ? "Install the Cursor CLI or @cursor/sdk on this Runner, then check the Runner again."
              : "Check the runtime in a terminal on this Runner."}
          </p>
          <CommandText text={`npx -y @botiverse/oar-cli installation ${runtime.id} --json`} />
          <Button variant="outline" disabled={busy} onClick={onCheck}>
            Check installation
          </Button>
        </div>
      ) : (
        <>
          <div className="overflow-hidden rounded-lg border border-border">
            <Facts
              rows={[
                [
                  "Runner",
                  <strong key="name" className="wrap-anywhere">
                    {runnerName}
                  </strong>,
                ],
                [
                  "Runtime",
                  <code key="path" className="wrap-anywhere font-mono text-xs">
                    {runtime.command ?? runtime.id}
                  </code>,
                ],
              ]}
            />
          </div>
          {canList ? (
            <div className="space-y-2">
              <div className="flex flex-wrap items-center justify-between gap-1">
                <h4 className="text-sm font-semibold">
                  Models{" "}
                  {models.data ? (
                    <span className="font-normal text-muted-foreground">({modelList.length})</span>
                  ) : null}
                </h4>
                {modelList.length > 3 ? (
                  <Button size="sm" variant="ghost" onClick={() => setExpanded(!expanded)}>
                    {expanded ? "Show fewer" : `View all ${modelList.length}`}
                  </Button>
                ) : null}
              </div>
              {models.isError ? (
                <Failure
                  title="Could not list models"
                  error={models.error}
                  retry={() => void models.refetch()}
                />
              ) : models.isPending ? (
                <Loading label="Loading models" bare rows={2} />
              ) : modelList.length ? (
                <ul
                  aria-label={`${name} models`}
                  className="divide-y divide-border overflow-hidden rounded-lg border border-border"
                >
                  {modelList.slice(0, expanded ? modelList.length : 3).map((model) => (
                    <li key={model.id} className="flex min-h-10 items-center gap-2 px-3 py-2 text-sm">
                      <Box className="size-4 shrink-0 text-muted-foreground" aria-hidden />
                      <span className="min-w-0 wrap-anywhere">{model.name}</span>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-sm text-muted-foreground">This runtime reported no models.</p>
              )}
            </div>
          ) : null}
          {!fallback && !ready && (!canList || models.isError || models.isSuccess) ? (
            <div className="space-y-3">
              <h4 className="text-sm font-semibold">Sign in to list models</h4>
              <p className="text-sm text-muted-foreground">
                Your sign-in stays with {name} on {runnerName}.
              </p>
              <CommandText text={loginCommand} />
              <Button
                className="min-h-11 w-full rounded-md"
                disabled={busy}
                onClick={() => void runSetup("login")}
              >
                <ArrowUpRight aria-hidden /> Sign in to {name}
              </Button>
            </div>
          ) : null}
          {ready && !added ? (
            <div className="mt-auto space-y-3 pt-2">
              <p className="flex gap-2 text-xs leading-relaxed text-muted-foreground">
                <ShieldAlert className="mt-0.5 size-4 shrink-0 text-orange" aria-hidden />
                <span>
                  <strong className="text-foreground">Full access.</strong> {access}
                </span>
              </p>
              <Button className="min-h-11 w-full rounded-md" disabled={busy} onClick={onAdd}>
                <Plus aria-hidden /> Configure {name}
              </Button>
            </div>
          ) : null}
        </>
      )}
    </section>
  );
}
