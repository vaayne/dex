import { useEffect, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useMutation, useMutationState, useQuery } from "@tanstack/react-query";

import {
  confirmConversionMutation,
  getConversionOptions,
  listBotsQueryKey,
  listProjectsOptions,
  previewConversionOptions,
} from "../api/generated/@tanstack/react-query.gen";
import { queryClient } from "../lib/queries";
import { AdaptiveOverlay } from "./dialog";
import { Failure, Loading } from "./feedback";
import { Section } from "./page";
import { projectRequestId, projectRoute } from "./project-nav";
import { Button } from "./ui/button";

const receiptKey = (botId: string) => "dex-conversion:" + botId;

declare module "@tanstack/history" {
  interface HistoryState {
    conversionUpdate?: { sessionId: number; text: string };
  }
}

export function ConvertBot({ botId }: { botId: string }) {
  const [open, setOpen] = useState(false);

  return (
    <Section title="Project" caption="Continue this Bot’s work in a new project.">
      <Button variant="outline" onClick={() => setOpen(true)}>
        Preview conversion
      </Button>
      {open ? <ConversionDialog botId={botId} close={() => setOpen(false)} /> : null}
    </Section>
  );
}

function ConversionDialog({ botId, close }: { botId: string; close: () => void }) {
  const [requestId] = useState(projectRequestId);

  const convert = useMutation({
    ...confirmConversionMutation(),
    mutationKey: ["convert", botId, requestId],
    retry: 1,
  });

  const preview = useQuery({
    ...previewConversionOptions({ path: { botId } }),
    enabled: convert.isIdle,
    staleTime: Infinity,
    gcTime: 0,
  });

  const receipt = convert.data;
  const pending = convert.isPending || convert.isSuccess;
  const p = preview.data;

  return (
    <AdaptiveOverlay
      title="Convert Bot to project"
      pending={pending}
      onClose={close}
      footer={
        <>
          <Button variant="ghost" disabled={pending} onClick={close}>
            Cancel
          </Button>
          <Button
            disabled={!p || pending}
            onClick={() => {
              if (!p) return;

              sessionStorage.setItem(receiptKey(botId), requestId);
              convert.mutate({ path: { requestId }, body: { sourceId: botId, digest: p.digest } });
            }}
          >
            {pending ? "Converting…" : convert.isError ? "Retry" : "Convert to project"}
          </Button>
        </>
      }
    >
      {preview.isPending ? (
        <Loading />
      ) : preview.isError ? (
        <Failure error={preview.error} retry={() => void preview.refetch()} />
      ) : (
        <div className="space-y-3 text-sm">
          <p>
            Dex will create <strong>{preview.data.projectName}</strong> and delete this Bot after the
            transfer. If the name is taken, Dex will add a number.
          </p>
          <p>
            {preview.data.mainSessionId
              ? "Continue in the same Main conversation."
              : "Dex will create a project Main."}
          </p>
          <p>
            {preview.data.sessionsToMove} {preview.data.sessionsToMove === 1 ? "session" : "sessions"} ·{" "}
            {preview.data.tasksToMove} {preview.data.tasksToMove === 1 ? "task" : "tasks"} ·{" "}
            {preview.data.automationsToMove}{" "}
            {preview.data.automationsToMove === 1 ? "automation" : "automations"}
          </p>
          <p>
            Dex will wait for active work and keep files, settings and connections. Work in other projects
            stays there.
          </p>
          {pending ? (
            <p role="status">
              {receipt?.changed
                ? `Updated transfer to ${receipt.preview.projectName}.`
                : "Waiting for active work to finish…"}
            </p>
          ) : null}

          {convert.isError ? <Failure title="Could not verify the transfer" error={convert.error} /> : null}
        </div>
      )}
    </AdaptiveOverlay>
  );
}

// Deleting the source unmounts its settings before the next receipt poll.
export function useConversionRedirect(botId: string) {
  const navigate = useNavigate();

  const requests = useMutationState({
    filters: { mutationKey: ["convert", botId] },
    select: (mutation) => mutation.options.mutationKey?.[2],
  });

  const requestId = String(requests.at(-1) ?? sessionStorage.getItem(receiptKey(botId)) ?? "");

  const { data: receipt } = useQuery({
    ...getConversionOptions({ path: { requestId } }),
    enabled: Boolean(requestId),
    refetchInterval: (query) =>
      query.state.data?.phase === "complete" || (!query.state.data && query.state.error) ? false : 750,
  });

  useEffect(() => {
    if (receipt?.phase !== "complete") return;

    const p = receipt.preview;

    const conversionUpdate = receipt.changed
      ? {
          sessionId: p.mainSessionId,
          text: `Updated transfer to ${p.projectName} · Sessions ${p.sessionsToMove} · Tasks ${p.tasksToMove} · Automations ${p.automationsToMove}`,
        }
      : undefined;

    sessionStorage.removeItem(receiptKey(botId));
    void navigate({ ...projectRoute(p.mainSessionId), state: { conversionUpdate } });
    void queryClient.invalidateQueries({ queryKey: listProjectsOptions().queryKey });
    void queryClient.invalidateQueries({ queryKey: listBotsQueryKey() });
  }, [botId, navigate, receipt]);
}
