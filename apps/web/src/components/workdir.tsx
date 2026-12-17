import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import type { Workdir } from "../api/generated/types.gen";
import { listBotRunnersOptions } from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { saveBot } from "../lib/bot";
import { refreshRunners } from "../lib/queries";
import { workdirStartPath, workdirSummary } from "../lib/workdir";
import { AdaptiveOverlay } from "./dialog";
import { Failure } from "./feedback";
import { Select } from "./form";
import { DirectoryBrowser } from "./session-project";
import { Button } from "./ui/button";

type RunnerChoice = { id: string; name: string; status?: string };

function runnerName(id: string, list: RunnerChoice[]): string {
  if (!id || id === "local") return "Local";

  return list.find((env) => env.id === id)?.name ?? id;
}

// WorkdirRow shows the Runner and directory of a Bot and opens the editor. The default Bot and each
// Bot use the same editor.
export function WorkdirRow({ botId, workdir }: { botId: string; workdir: Workdir }) {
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
          onSaved={(saved) => {
            setOpen(false);
            notify(
              `Workdir is now ${workdirSummary(saved, runnerName(saved.runnerId, list))}. It applies from the next message.`,
            );
          }}
        />
      ) : null}
    </div>
  );
}

export function WorkdirDialog({
  botId,
  workdir,
  onClose,
  onSaved,
}: {
  botId: string;
  workdir: Workdir;
  onClose: () => void;
  onSaved: (saved: Workdir) => void;
}) {
  const runners = useQuery(listBotRunnersOptions({ path: { botId } }));
  const list = runners.data?.runners ?? [];
  const [runnerId, setRunnerId] = useState(workdir.runnerId);

  const missing =
    Boolean(runnerId) && !runners.isPending && !runners.isError && !list.some((env) => env.id === runnerId);

  const save = useMutation({
    mutationFn: async (next: Workdir) => {
      await saveBot(botId, (bot) => ({ ...bot, workdir: next }));
      await refreshRunners();

      return next;
    },
    onSuccess: (saved) => onSaved(saved),
  });

  const others = list.filter((env) => env.id !== "local");
  const startCwd = workdirStartPath(workdir, runnerId);

  return (
    <AdaptiveOverlay
      title="Workdir"
      description="Choose the Runner and the working directory that this Bot uses."
      pending={save.isPending}
      onClose={onClose}
      footer={
        <Button type="button" variant="ghost" size="sm" disabled={save.isPending} onClick={onClose}>
          Close
        </Button>
      }
    >
      <div className="space-y-1.5">
        <label htmlFor="workdir-runner" className="text-xs font-medium">
          Runner
        </label>
        <Select
          id="workdir-runner"
          aria-label="Runner"
          aria-invalid={save.isError || missing}
          className="w-full"
          value={runnerId}
          disabled={save.isPending || runners.isPending}
          onChange={(event) => setRunnerId(event.target.value)}
        >
          <option value="">Local</option>
          {missing ? <option value={runnerId}>Missing ({runnerId})</option> : null}
          {others.map((env) => (
            <option key={env.id} value={env.id} disabled={env.status !== "available"}>
              {env.name}
              {env.status === "available" ? "" : ` (${env.status})`}
            </option>
          ))}
        </Select>
      </div>
      {runners.isError ? <Failure title="Could not load Runners" error={runners.error} /> : null}
      <div className="space-y-1.5 border-t border-border pt-3">
        <span className="text-xs font-medium">Directory</span>
        <DirectoryBrowser
          key={runnerId}
          botId={botId}
          label="Workdir directory"
          runnerId={runnerId || "local"}
          cwd={startCwd}
          disabled={save.isPending}
          saving={save.isPending}
          error={save.isError ? save.error : undefined}
          hint="A Session that follows this Bot uses this directory."
          clearLabel="Use bot workspace"
          onSave={(path) => save.mutate({ runnerId, path })}
        />
      </div>
    </AdaptiveOverlay>
  );
}
