import { Copy } from "lucide-react";
import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { Workdir } from "../api/generated/types.gen";
import {
  getHealthOptions,
  getSettingsOptions,
  listBotRunnersOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { saveBot } from "../lib/bot";
import { errorText, refreshRunners } from "../lib/queries";
import { workdirSummary } from "../lib/workdir";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Select } from "./form";
import { DirectoryBrowser } from "./session-project";
import { Button } from "./ui/button";
import { PopoverTitle } from "./ui/popover";

type RunnerChoice = { id: string; name: string; status?: string };

function runnerName(id: string, list: RunnerChoice[]): string {
  if (!id || id === "local") return "Local";

  return list.find((env) => env.id === id)?.name ?? id;
}

// WorkdirRow shows the Runner and directory of a Bot and opens the editor. The default Bot and each
// Bot use the same editor.
export function WorkdirRow({
  botId,
  workdir,
  providerId,
}: {
  botId: string;
  workdir: Workdir;
  providerId: string;
}) {
  const { notify } = useApp();
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const [open, setOpen] = useState(false);
  const list = runners.data?.runners ?? [];

  const missing =
    Boolean(workdir.runnerId) &&
    !runners.isPending &&
    !runners.isError &&
    !list.some((env) => env.id === workdir.runnerId);

  return (
    <div className="border-t border-border px-4 py-3.5">
      <div className="flex flex-wrap items-center gap-3">
        <div className="min-w-0 flex-1">
          <p className="truncate text-sm font-medium text-foreground">Workdir</p>
          <p className="mt-0.5 truncate text-xs text-muted-foreground">
            {missing
              ? `Configured Runner (${workdir.runnerId}) is missing. Choose another Runner.`
              : workdirSummary(workdir, runnerName(workdir.runnerId, list))}
          </p>
        </div>
        <Button variant="secondary" onClick={() => setOpen(true)}>
          Change workdir
        </Button>
      </div>
      {runners.isError ? (
        <div className="mt-3">
          <Failure title="Could not load Runners" error={runners.error} />
        </div>
      ) : null}
      {open ? (
        <WorkdirDialog
          botId={botId}
          workdir={workdir}
          onClose={() => setOpen(false)}
          mode="bot"
          providerId={providerId}
          onSave={async (saved) => {
            await saveBot(botId, (bot) => ({ ...bot, workdir: saved }));
            await refreshRunners();
            notify(
              `Workdir is now ${workdirSummary(saved, runnerName(saved.runnerId, list))}. It applies from the next message.`,
            );
          }}
        />
      ) : null}
    </div>
  );
}

type WorkdirFormProps = {
  botId: string;
  workdir: Workdir;
  mode: "bot" | "session" | "automation";
  botWorkdir?: Workdir;
  locked?: boolean;
  providerId: string;
  mutationKey?: readonly unknown[];
  onSave: (next: Workdir) => Promise<void>;
  onClose: () => void;
};

function useWorkdirForm({
  botId,
  workdir,
  mode,
  botWorkdir,
  locked,
  providerId,
  mutationKey,
  onSave,
  onClose,
}: WorkdirFormProps) {
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const list = runners.data?.runners ?? [];
  const health = useQuery(getHealthOptions());
  const accounts = health.data?.manageUsers !== undefined;
  const { notify } = useApp();
  const settings = useQuery(getSettingsOptions());
  const cli = settings.data?.providers.find((p) => p.id === providerId && p.api === "oar");
  const cliRunnerId = cli ? cli.runnerId || "local" : undefined;
  const [choice, setChoice] = useState(workdir.runnerId);
  const [paths, setPaths] = useState(() => new Map([[workdir.runnerId, workdir.path]]));
  const runnerId = locked ? workdir.runnerId : choice;
  const path = paths.get(runnerId) ?? (locked ? workdir.path : "");
  const follow = mode !== "bot";
  const own = botWorkdir?.runnerId || "local";
  const effective = runnerId || (follow ? own : "local");
  const inherited = follow && !runnerId ? (botWorkdir?.path ?? "") : "";
  const preview = path.trim() || inherited;
  const target = list.find((env) => env.id === effective);

  const choices = list.filter((env) =>
    mode === "bot"
      ? env.id !== "local"
      : mode === "session" || (!env.default && (env.kind === "local" || env.kind === "ssh")),
  );

  const isolatedWorkspace = accounts && effective === "local";
  const unavailable = !isolatedWorkspace && (!target || target.status !== "available");
  const label = (id: string) => (accounts && id === "local" ? "Isolated workspace" : runnerName(id, list));
  const save = useMutation({ mutationKey, mutationFn: onSave, onSuccess: onClose });
  const busy = save.isPending;
  const title = mode === "session" ? "Session location" : mode === "bot" ? "Workdir" : "Automation location";

  const runnerField = (
    <div className="space-y-1.5">
      <label htmlFor="workdir-runner" className="text-xs font-medium">
        Runner
      </label>
      {locked ? (
        <>
          <p className="truncate text-sm">{label(effective)}</p>
          <p className="text-xs text-muted-foreground">
            The Runner is locked after a session starts or is forked.
          </p>
        </>
      ) : (
        <Select
          id="workdir-runner"
          className="w-full max-sm:h-11 pointer-coarse:h-11"
          value={runnerId}
          disabled={busy || !runners.data}
          onChange={(event) => setChoice(event.target.value)}
        >
          <option
            value=""
            disabled={follow && !accounts && list.find((env) => env.id === own)?.status !== "available"}
          >
            {follow ? `Follow bot (${label(own)})` : label("local")}
          </option>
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
      {runners.isError ? <Failure title="Could not load Runners" error={runners.error} /> : null}
    </div>
  );

  const summaryCard = (
    <div className="space-y-1 rounded-lg bg-muted p-3 text-xs [overflow-wrap:anywhere]">
      <div className="flex items-center gap-2">
        <p className="min-w-0 flex-1 select-text font-medium">
          {label(effective)} · {preview || "Bot workspace"}
        </p>
        {preview ? (
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="shrink-0 max-sm:size-11 pointer-coarse:size-11"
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
      {unavailable && runners.data ? (
        <p role="alert">Runner unavailable. Choose an available Runner.</p>
      ) : null}
      {cliRunnerId ? (
        <p className="text-muted-foreground">
          {cliRunnerId === effective
            ? "The CLI runs in this directory."
            : `The CLI stays on ${runnerName(cliRunnerId, list)} in a separate session directory. Its tools run there. Use Dex MCP runner_* tools to access this project.`}
        </p>
      ) : null}
    </div>
  );

  const directorySection = (
    <section aria-label={mode === "bot" ? "Workdir directory" : "Project directory"} className="min-w-0">
      {!isolatedWorkspace ? (
        <DirectoryBrowser
          key={effective + ":" + runnerId}
          botId={botId}
          runnerId={effective}
          value={path}
          inherited={inherited}
          disabled={busy || unavailable}
          onChange={(next) => setPaths(new Map(paths).set(runnerId, next))}
        />
      ) : null}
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
      <Button
        type="button"
        disabled={busy || unavailable}
        onClick={() => save.mutate({ runnerId, path: path.trim() })}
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
      <div className="flex shrink-0 flex-wrap items-center justify-end gap-2 border-t border-border px-4 py-2.5 max-sm:[&_button]:min-h-11 pointer-coarse:[&_button]:min-h-11">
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
