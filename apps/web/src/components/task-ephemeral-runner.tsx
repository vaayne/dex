import { useId, useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import {
  destroyTaskEphemeralRunnerMutation,
  getTaskEphemeralRunnerOptions,
  removeTaskRunnerCollaboratorMutation,
} from "../api/generated/@tanstack/react-query.gen";
import type { Bot, TaskRunnerLease, TaskSummary } from "../api/generated/types.gen";
import { collaboratorHint, taskRunnerWorkdir, useTaskDockerHosts } from "../lib/task-ephemeral-runner";
import { Confirm } from "./confirm";
import { Failure } from "./feedback";
import { Panel } from "./page";
import { Button } from "./ui/button";
import { StatusBadge } from "./ui/status-badge";

export function TaskEphemeralRunner({ task, bots }: { task: TaskSummary; bots: Bot[] }) {
  const heading = useId();
  const [confirmRunner, setConfirmRunner] = useState<string>();
  const path = { taskKey: task.key };

  const runner = useQuery({
    ...getTaskEphemeralRunnerOptions({ path }),
    retry: false,
    staleTime: 0,
    refetchInterval: (query) => (query.state.data?.enabled && !query.state.error ? 10_000 : false),
  });

  const hosts = useTaskDockerHosts(runner.data?.enabled === true);

  const remove = useMutation({
    ...removeTaskRunnerCollaboratorMutation(),
    onSuccess: () => runner.refetch(),
  });

  const destroy = useMutation({
    ...destroyTaskEphemeralRunnerMutation(),
    onSuccess: async () => {
      await runner.refetch();
      setConfirmRunner(undefined);
    },
  });

  if (!runner.data?.enabled || runner.isError || !hosts.isSuccess || !hosts.data) return null;

  const { workdir, lease, collaboratorBotIds } = runner.data;
  const host = hosts.data.find((item) => item.runnerId === lease?.hostId)?.name ?? lease?.hostId;

  const deadline =
    task.status === "in_review" && lease?.reviewDeadline ? new Date(lease.reviewDeadline) : null;

  const pending = remove.isPending || destroy.isPending;

  return (
    <section aria-labelledby={heading}>
      <Panel className="space-y-3 p-3.5">
        <h3 id={heading} className="text-sm font-semibold">
          Ephemeral Docker container
        </h3>
        <dl className="space-y-1 text-sm">
          <div className="flex flex-wrap gap-x-3">
            <dt className="text-muted-foreground">Workdir</dt>
            <dd className="min-w-0 font-mono text-xs leading-5 wrap-anywhere">
              {workdir ?? taskRunnerWorkdir}
            </dd>
          </div>
          {lease ? (
            <>
              <div className="flex flex-wrap gap-x-3">
                <dt className="text-muted-foreground">Runner ID</dt>
                <dd className="min-w-0 font-mono text-xs leading-5 wrap-anywhere">{lease.runnerId}</dd>
              </div>
              <div className="flex flex-wrap gap-x-3">
                <dt className="text-muted-foreground">Host</dt>
                <dd className="min-w-0 wrap-anywhere">{host}</dd>
              </div>
              <div className="flex flex-wrap items-center gap-x-3">
                <dt className="text-muted-foreground">Status</dt>
                <dd>
                  <LeaseStatus lease={lease} />
                </dd>
              </div>
            </>
          ) : null}
        </dl>
        {deadline ? (
          <p className="text-sm text-muted-foreground">
            Container stays active for review until{" "}
            <time dateTime={deadline.toISOString()}>
              {deadline.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" })}
            </time>
            .
          </p>
        ) : null}
        {!lease ? (
          <p className="text-sm text-muted-foreground">
            No active container. Starting delivery or opening a new review Session automatically creates one.
          </p>
        ) : null}
        <div className="space-y-1 border-t border-border pt-3">
          <h4 className="text-sm font-medium">Collaborators</h4>
          <p className="text-xs text-muted-foreground">{collaboratorHint}</p>
          {collaboratorBotIds.length ? (
            <ul className="divide-y divide-border">
              {collaboratorBotIds.map((id) => {
                const name = bots.find((bot) => bot.id === id)?.name ?? id;

                return (
                  <li key={id} className="flex items-center justify-between gap-3 py-1 text-sm">
                    <span className="min-w-0 wrap-anywhere">{name}</span>
                    <Button
                      type="button"
                      variant="ghost"
                      size="sm"
                      className="shrink-0 pointer-coarse:min-h-11"
                      aria-label={`Remove ${name}`}
                      disabled={pending}
                      onClick={() => remove.mutate({ path: { ...path, botId: id } })}
                    >
                      Remove
                    </Button>
                  </li>
                );
              })}
            </ul>
          ) : (
            <p className="pt-1 text-sm text-muted-foreground">No collaborators.</p>
          )}
          {remove.error ? <Failure title="Could not remove collaborator" error={remove.error} /> : null}
        </div>
        {lease ? (
          <Button
            type="button"
            variant="destructive"
            className="min-h-11"
            disabled={pending}
            onClick={() => {
              destroy.reset();
              setConfirmRunner(lease.runnerId);
            }}
          >
            Destroy Container
          </Button>
        ) : null}
      </Panel>
      {lease && confirmRunner === lease.runnerId ? (
        <Confirm
          title="Destroy container?"
          description="This permanently destroys the container and any unpushed local files."
          confirmLabel="Destroy permanently"
          pending={destroy.isPending}
          error={destroy.error}
          onCancel={() => setConfirmRunner(undefined)}
          onConfirm={() => destroy.mutate({ path })}
        />
      ) : null}
    </section>
  );
}

function LeaseStatus({ lease }: { lease: TaskRunnerLease }) {
  const state = lease.state || "unknown";
  const phaseLabel = lease.phase === "ready" ? "Ready" : lease.phase === "creating" ? "Creating" : "Deleting";
  const stateLabel = state.charAt(0).toUpperCase() + state.slice(1);

  const attention = [
    lease.phase !== "ready" && phaseLabel,
    state !== "running" && stateLabel,
    !lease.online && "Offline",
  ];

  const badge = attention.filter(Boolean).join(" · ");

  return (
    <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
      {lease.phase === "ready" && <span>Ready</span>}
      {state === "running" && <span>Running</span>}
      {lease.online && <span>Online</span>}
      {badge ? <StatusBadge size="sm" status="needs_attention" label={badge} /> : null}
    </span>
  );
}
