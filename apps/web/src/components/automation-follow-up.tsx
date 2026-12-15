import { useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { getAutomationOptions, listAutomationRunsOptions } from "../api/generated/@tanstack/react-query.gen";
import {
  automationResultsOptions,
  useContinueResult,
  useDismissResults,
  useReadResultsOnOpen,
} from "../lib/automation-results";
import { Composer } from "./composer";
import { Failure } from "./feedback";
import { Button } from "./ui/button";

export function AutomationFollowUp({
  botId,
  botName,
  sessionId,
  automationId,
  sessionRunning,
}: {
  botId: string;
  botName: string;
  sessionId: number;
  automationId?: string;
  sessionRunning: boolean;
}) {
  const [text, setText] = useState("");
  const continueRun = useContinueResult();
  const dismiss = useDismissResults();

  const results = useQuery(automationResultsOptions());

  const automation = useQuery({
    ...getAutomationOptions({ path: { botId, automationId: automationId ?? "" } }),
    enabled: Boolean(automationId),
  });

  const runs = useQuery({
    ...listAutomationRunsOptions({ path: { botId, automationId: automationId ?? "" } }),
    enabled: Boolean(automationId),
  });

  const matchedResults = useMemo(
    () => (results.data?.results ?? []).filter((item) => item.sessionId === sessionId),
    [results.data?.results, sessionId],
  );

  // Mark every unread result sharing this session as read (covers reuse-mode runs).
  useReadResultsOnOpen(matchedResults);

  const latestResult = matchedResults[0];
  const latestRun = runs.data?.runs.find((run) => run.sessionId === sessionId);
  const automationName = latestResult?.automationName ?? automation.data?.name;

  const continuable =
    latestRun && automationName
      ? {
          botId,
          automationName,
          runId: latestRun.id,
          sessionId,
          summary: latestRun.summary || latestRun.reason || "",
          outcome:
            latestResult?.runId === latestRun.id
              ? latestResult.outcome
              : latestRun.outcome ||
                (latestRun.status === "failed" ? ("failed" as const) : ("unknown" as const)),
          runnerId: latestRun.runnerId,
          cwd: latestRun.cwd,
        }
      : latestResult;

  // TanStack Query v5 keeps isPending true on disabled queries, so guard with automationId.
  const loading = results.isPending || (Boolean(automationId) && (runs.isPending || automation.isPending));

  const disabledReason = sessionRunning
    ? "Wait for this run to finish before following up."
    : loading
      ? "Loading run details…"
      : !continuable
        ? "This run can no longer be continued."
        : undefined;

  const unhandledFailed = matchedResults.find((item) => item.outcome === "failed" && !item.dismissed);

  const hasHandledFailure =
    !unhandledFailed && matchedResults.some((item) => item.outcome === "failed" && item.dismissed);

  return (
    <>
      {continueRun.error ? (
        <div className="mb-3">
          <Failure title="Could not start session" error={continueRun.error} />
        </div>
      ) : null}
      {dismiss.error ? (
        <div className="mb-3">
          <Failure title="Could not mark handled" error={dismiss.error} />
        </div>
      ) : null}
      <Composer
        controls={
          <div className="flex min-w-0 flex-wrap items-center gap-2 px-1">
            <span className="text-xs text-muted-foreground">
              Starts a new session · automation stays unchanged
            </span>
            {unhandledFailed ? (
              <Button
                type="button"
                size="xs"
                variant="outline"
                disabled={dismiss.isPending}
                onClick={() => dismiss.mutate(unhandledFailed.runId)}
              >
                Mark handled
              </Button>
            ) : hasHandledFailure ? (
              <span className="text-xs text-muted-foreground">Handled</span>
            ) : null}
          </div>
        }
        running={false}
        stoppable={false}
        onStop={() => {}}
        autoFocus={false}
        pending={continueRun.isPending}
        disabledReason={disabledReason}
        placeholder={`Follow up in a new session with ${botName}`}
        text={text}
        onTextChange={setText}
        onSend={(message) =>
          continuable ? continueRun.mutateAsync({ result: continuable, message }) : Promise.resolve()
        }
      />
    </>
  );
}
