import { Copy } from "lucide-react";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { Runner, Workdir } from "../api/generated/types.gen";
import {
  getSettingsOptions,
  listBotRunnersOptions,
  listRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { errorText } from "../lib/queries";
import { sampleInterval } from "../lib/runner-resources";
import { useForeground } from "../lib/use-foreground";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Select } from "./form";
import { DirectoryBrowser } from "./session-workdir";
import { Button } from "./ui/button";
import { PopoverTitle } from "./ui/popover";

export type RunnerChoice = { id: string; name: string; kind?: string; default?: boolean; status?: string };

export function runnerName(id: string, list: RunnerChoice[]): string {
  if (!id || id === "local") return "Local";

  return list.find((env) => env.id === id)?.name ?? id;
}

export function projectRunnerChoices(runners: Runner[] | undefined): RunnerChoice[] {
  const registered = (runners ?? [])
    .filter((env) => env.kind === "ssh" || env.kind === "runner")
    .map((env) => ({
      id: env.id,
      name: env.name,
      kind: env.kind,
      default: false,
      status: env.kind === "runner" ? (env.runner?.online ? "available" : "offline") : "available",
    }));

  return [{ id: "local", name: "Local", kind: "local", default: true, status: "available" }, ...registered];
}

export function useProjectRunners(enabled = true) {
  const foreground = useForeground();

  return useQuery({
    ...listRunnersOptions(),
    enabled: enabled && foreground,
    staleTime: 0,
    refetchOnMount: "always",
    refetchOnWindowFocus: true,
    refetchInterval: ({ state }) =>
      state.data?.runners.some((env) => env.kind === "runner") ? sampleInterval : false,
  });
}

type WorkdirBaseProps = {
  workdir: Workdir;
  mutationKey?: readonly unknown[];
  onSave: (next: Workdir) => Promise<void>;
  onClose: () => void;
};

export type WorkdirFormProps =
  | (WorkdirBaseProps & { mode: "project" })
  | (WorkdirBaseProps & {
      mode: "session" | "automation";
      botId: string;
      providerId: string;
      projectWorkdir?: Workdir;
      locked?: boolean;
    })
  | (WorkdirBaseProps & {
      mode: "task";
      botId: string;
      providerId?: string;
      projectWorkdir?: Workdir;
      locked?: boolean;
      clearable?: boolean;
    });

export function resolveWorkdirSubmit(
  mode: WorkdirFormProps["mode"],
  runnerId: string,
  path: string,
): Workdir {
  return { runnerId, path: mode === "project" && !runnerId ? "" : path.trim() };
}

function useWorkdirForm(props: WorkdirFormProps) {
  const { workdir, mode, mutationKey, onSave, onClose } = props;
  const isProject = mode === "project";
  const isTask = mode === "task";
  const botId = isProject ? undefined : props.botId;
  const projectWorkdir = isProject ? undefined : props.projectWorkdir;
  const locked = isProject ? false : Boolean(props.locked);
  const providerId = isProject ? undefined : props.providerId;

  const botRunners = useQuery({
    ...listBotRunnersOptions({ path: { botId: botId ?? "" } }),
    enabled: !isProject && Boolean(botId),
  });

  const projectRunners = useProjectRunners(isProject);
  const runnersLoaded = isProject ? Boolean(projectRunners.data) : Boolean(botRunners.data);
  const runnersError = isProject ? projectRunners.error : botRunners.error;
  const refetchRunners = isProject ? () => void projectRunners.refetch() : () => void botRunners.refetch();

  const list: RunnerChoice[] = isProject
    ? projectRunnerChoices(projectRunners.data?.runners)
    : (botRunners.data?.runners ?? []);

  const { notify } = useApp();
  const settings = useQuery({ ...getSettingsOptions(), enabled: Boolean(providerId) });

  const cli = providerId
    ? settings.data?.providers.find((p) => p.id === providerId && p.api === "oar")
    : undefined;

  const cliRunnerId = cli ? cli.runnerId || "local" : undefined;
  const [choice, setChoice] = useState(workdir.runnerId);
  const [paths, setPaths] = useState(() => new Map([[workdir.runnerId, workdir.path]]));
  const runnerId = locked ? workdir.runnerId : choice;
  const path = runnerId || !isProject ? (paths.get(runnerId) ?? (locked ? workdir.path : "")) : "";
  const own = projectWorkdir?.runnerId || "local";
  const effective = isProject ? runnerId : runnerId || own;
  const hasRunner = Boolean(effective);
  const inherited = !isProject && !runnerId ? (projectWorkdir?.path ?? "") : "";
  const preview = path.trim() || inherited;
  const target = hasRunner ? list.find((env) => env.id === effective) : undefined;

  const choices = isProject
    ? list
    : list.filter(
        (env) =>
          mode === "session" || isTask || (!env.default && (env.kind === "local" || env.kind === "ssh")),
      );

  const unavailable = hasRunner && (!target || target.status !== "available");
  const save = useMutation({ mutationKey, mutationFn: onSave, onSuccess: onClose });
  const busy = save.isPending;

  const title =
    mode === "project"
      ? "Project location"
      : mode === "session"
        ? "Session location"
        : isTask
          ? "Task working environment"
          : "Automation location";

  const runnerField = (
    <div className="space-y-1.5">
      <label htmlFor="workdir-runner" className="text-xs font-medium">
        Runner
      </label>
      {locked ? (
        <>
          <p className="truncate text-sm">{runnerName(effective, list)}</p>
          <p className="text-xs text-muted-foreground">
            {isTask
              ? "Stop delivery before changing the Task Runner."
              : "The Runner is locked after a session starts or is forked."}
          </p>
        </>
      ) : (
        <Select
          id="workdir-runner"
          className="w-full max-lg:h-11 pointer-coarse:h-11"
          value={runnerId}
          disabled={busy || !runnersLoaded}
          onChange={(event) => setChoice(event.target.value)}
        >
          {isProject ? (
            <option value="">No default</option>
          ) : (
            <option value="" disabled={list.find((env) => env.id === own)?.status !== "available"}>
              {isTask ? "Pin default" : "Use default"} ({runnerName(own, list)})
            </option>
          )}
          {runnerId && !choices.some((env) => env.id === runnerId) ? (
            <option value={runnerId} disabled>
              {target?.name ?? `Missing (${runnerId})`}
            </option>
          ) : null}
          {choices.map((env) => (
            <option key={env.id} value={env.id} disabled={env.status !== "available"}>
              {env.name}
              {env.status === "available" ? "" : ` (${env.status})`}
            </option>
          ))}
        </Select>
      )}
      {runnersError ? (
        <Failure title="Could not load Runners" error={runnersError} retry={refetchRunners} />
      ) : null}
    </div>
  );

  const summaryCard = (
    <div className="space-y-1 rounded-lg bg-muted p-3 text-xs [overflow-wrap:anywhere]">
      <div className="flex items-center gap-2">
        <p className="min-w-0 flex-1 select-text font-medium">
          {isProject && !hasRunner
            ? "No default location"
            : `${runnerName(effective, list)} · ${preview || "Bot workspace"}`}
        </p>
        {preview ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="shrink-0 max-lg:size-11 pointer-coarse:size-11"
            aria-label="Copy path"
            onClick={async () => {
              try {
                await navigator.clipboard.writeText(preview);
                notify("Path copied.");
              } catch {
                notify("Select the path and copy it manually.");
              }
            }}
          >
            <Copy />
          </Button>
        ) : null}
      </div>
      {isProject && !hasRunner ? (
        <p className="text-muted-foreground">
          New Tasks and sessions use Local · Bot workspace unless overridden.
        </p>
      ) : null}
      {unavailable && runnersLoaded ? (
        <p role="alert">
          {isProject
            ? target?.status === "offline"
              ? "Runner is offline. Choose an available Runner or clear the default location."
              : "Runner unavailable. Choose an available Runner or clear the default location."
            : "Runner unavailable. Choose an available Runner."}
        </p>
      ) : null}
      {cliRunnerId ? (
        <p className="text-muted-foreground">
          {cliRunnerId === effective
            ? "The CLI runs in this directory."
            : `The CLI stays on ${runnerName(cliRunnerId, list)} in a separate session directory. Its tools run there. Use Dex MCP runner_* tools to access this working directory.`}
        </p>
      ) : null}
    </div>
  );

  const directorySection = (
    <section aria-label="Working directory" className="min-w-0">
      <DirectoryBrowser
        key={effective + ":" + runnerId}
        botId={botId}
        runnerId={effective}
        value={hasRunner ? path : ""}
        inherited={inherited}
        placeholder={isProject && !hasRunner ? "Select a Runner to set a directory" : undefined}
        disabled={busy || !runnersLoaded || unavailable || !hasRunner}
        onChange={(next) => setPaths(new Map(paths).set(runnerId, next))}
      />
      {save.isError ? (
        <p role="alert" className="my-2 text-sm text-destructive [overflow-wrap:anywhere]">
          {errorText(save.error)}
        </p>
      ) : null}
    </section>
  );

  const footer = (
    <>
      <Button type="button" variant="ghost" disabled={busy} onClick={onClose}>
        Cancel
      </Button>
      {isTask && props.clearable && (workdir.runnerId || workdir.path) ? (
        <Button
          type="button"
          variant="secondary"
          disabled={busy}
          onClick={() => save.mutate({ runnerId: "", path: "" })}
        >
          Clear pin
        </Button>
      ) : null}
      <Button
        type="button"
        disabled={busy || !runnersLoaded || unavailable}
        onClick={() =>
          save.mutate(
            isTask
              ? { runnerId: effective, path: preview.trim() }
              : resolveWorkdirSubmit(mode, runnerId, path),
          )
        }
      >
        {busy ? "Saving…" : "Apply"}
      </Button>
    </>
  );

  return { title, busy, runnerField, summaryCard, directorySection, footer };
}

export function WorkdirPanel({
  sheet,
  ...props
}: WorkdirFormProps & {
  sheet: boolean;
}) {
  const { title, runnerField, summaryCard, directorySection, footer } = useWorkdirForm(props);

  return (
    <div className="flex min-h-0 flex-1 flex-col">
      {sheet ? null : (
        <div className="shrink-0 border-b border-border px-4 py-3">
          <PopoverTitle className="text-sm font-semibold text-foreground">{title}</PopoverTitle>
        </div>
      )}
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto overscroll-contain px-4 py-3">
        {sheet ? (
          <>
            {runnerField}
            {summaryCard}
          </>
        ) : (
          <div className="grid gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)] sm:items-start">
            {runnerField}
            {summaryCard}
          </div>
        )}
        {directorySection}
      </div>
      <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border px-4 py-2.5 max-lg:[&_button]:min-h-11 pointer-coarse:[&_button]:min-h-11">
        {footer}
      </div>
    </div>
  );
}

export function WorkdirDialog({
  finalFocus,
  ...props
}: WorkdirFormProps & {
  finalFocus?: () => HTMLElement | null;
}) {
  const { title, busy, runnerField, summaryCard, directorySection, footer } = useWorkdirForm(props);

  return (
    <AdaptiveOverlay
      title={title}
      pending={busy}
      onClose={props.onClose}
      finalFocus={finalFocus}
      footer={footer}
    >
      {runnerField}
      {summaryCard}
      {directorySection}
    </AdaptiveOverlay>
  );
}
