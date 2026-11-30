import { useState } from "react";
import { Link } from "@tanstack/react-router";
import { useMutation } from "@tanstack/react-query";
import type { RunnerBlocker, RunnerBlockers as Blockers, RunnerBusy } from "../api/generated/types.gen";
import { getBotRunnerBlockers } from "../api/generated/sdk.gen";
import { withdrawMessageMutation } from "../api/generated/@tanstack/react-query.gen";
import { useApp } from "../lib/app-state";
import { errorText, refreshSessions } from "../lib/queries";
import { Confirm } from "./confirm";
import { Failure, Spinner } from "./feedback";
import { Button } from "./ui/button";

const kinds = {
  pending_input: "Input waiting for admission",
  native_input: "Input admitted or not verified",
  stopping: "Stop that has not ended",
  process: "Starting or running Process",
} satisfies Record<RunnerBlocker["kind"], string>;

const sources = { web: "Web", channel: "Channel", automation: "Automation", other: "" } satisfies Record<
  NonNullable<RunnerBlocker["source"]>,
  string
>;

/**
 * Shows the work that blocks a Runner change by session and message ID, never the text. A
 * withdrawal takes only a message that the session did not accept. Only Try again saves.
 */
export function RunnerBlockers({
  botId,
  busy,
  retrying,
  onRetry,
}: {
  botId: string;
  busy: RunnerBusy;
  retrying: boolean;
  onRetry: () => void;
}) {
  const { notify } = useApp();
  const [target, setTarget] = useState<RunnerBlocker>();
  const [withdrawn, setWithdrawn] = useState<ReadonlySet<string>>(new Set());

  // Keep a manual refresh local to this refusal. A cached empty list must not mask
  // work that arrived before a later save attempt.
  const refreshed = useMutation({
    mutationFn: async () => (await getBotRunnerBlockers({ path: { botId }, throwOnError: true })).data,
  });

  const list: Blockers = refreshed.data ?? busy;

  const withdraw = useMutation({
    ...withdrawMessageMutation(),
    onSuccess: (_, variables) => {
      const id = variables.path.messageId;
      setWithdrawn((prior) => new Set(prior).add(id));
      setTarget(undefined);
      notify(`Message ${id} is withdrawn. It will not run.`);
      void refreshSessions(botId);
      refreshed.mutate();
    },
  });

  const inputId = target?.inputId;

  return (
    <Failure title="Could not change the Runner" error={refreshed.data ? undefined : busy}>
      {refreshed.data ? (
        <p>
          {refreshed.data.count === 1
            ? "Refreshed. 1 item blocks the change."
            : refreshed.data.count > 1
              ? `Refreshed. ${refreshed.data.count} items block the change.`
              : "Refreshed. No blockers found. Select Try again to save."}
        </p>
      ) : null}
      {refreshed.isError ? (
        <p role="status">Could not refresh the list. {errorText(refreshed.error)}</p>
      ) : null}
      {list.truncated ? (
        <p>
          Showing {list.blockers.length} of {list.count} items.
        </p>
      ) : null}
      <ul className="mt-1.5 space-y-1.5">
        {list.blockers.map((blocker, index) => (
          <li
            key={`${blocker.kind}:${blocker.sessionId}:${blocker.inputId ?? blocker.processId ?? index}`}
            className="flex flex-wrap items-center gap-2"
          >
            <Link
              className="font-medium text-primary underline"
              to="/b/$botId/s/$sessionId"
              params={{ botId, sessionId: String(blocker.sessionId) }}
            >
              Session {blocker.sessionId}
            </Link>
            <span>
              {kinds[blocker.kind] ?? "Other work"}
              {blocker.source && sources[blocker.source] ? ` (${sources[blocker.source]})` : ""}
              {blocker.processId ? ` ${blocker.processId}` : ""}
            </span>
            {blocker.inputId && withdrawn.has(blocker.inputId) ? (
              <span className="text-foreground">Withdrawn</span>
            ) : blocker.kind === "pending_input" && blocker.withdrawable && blocker.inputId ? (
              <Button
                size="sm"
                variant="outline"
                aria-label={`Withdraw message ${blocker.inputId}`}
                onClick={() => setTarget(blocker)}
              >
                Withdraw
              </Button>
            ) : null}
          </li>
        ))}
      </ul>
      <div className="mt-2.5 flex flex-wrap items-center gap-2">
        <Button size="sm" variant="outline" disabled={refreshed.isPending} onClick={() => refreshed.mutate()}>
          {refreshed.isPending ? <Spinner /> : null}
          Refresh list
        </Button>
        <Button size="sm" disabled={retrying} onClick={onRetry}>
          {retrying ? <Spinner /> : null}
          Try again
        </Button>
        <span>Refresh list only reads. Try again saves the Runner.</span>
      </div>
      {target && inputId ? (
        <Confirm
          title="Withdraw this message?"
          description={`Message ${inputId} in session ${target.sessionId} does not run. Its text is not shown here. A channel sender gets no notice.`}
          confirmLabel="Withdraw"
          pending={withdraw.isPending}
          error={withdraw.error}
          onCancel={() => {
            setTarget(undefined);
            withdraw.reset();
          }}
          onConfirm={() =>
            withdraw.mutate({
              path: { botId, sessionId: target.sessionId, messageId: inputId },
              query: { beforeAdmission: true },
            })
          }
        />
      ) : null}
    </Failure>
  );
}
