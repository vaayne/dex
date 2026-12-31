import { useEffect, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { useMutation, useMutationState, useQuery } from "@tanstack/react-query";

import {
  cancelConversionMutation,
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

  const cancel = useMutation(cancelConversionMutation());
  const status = useQuery({ ...getConversionOptions({ path: { requestId } }), enabled: convert.isSuccess });
  const receipt = cancel.data ?? status.data ?? convert.data;
  const stopped = receipt?.phase === "expired" || receipt?.phase === "cancelled";
  const pending = convert.isPending || (convert.isSuccess && !stopped);
  const p = preview.data;

  return (
    <AdaptiveOverlay
      title="Convert Bot to project"
      pending={pending}
      onClose={close}
      footer={
        <>
          <Button
            variant="ghost"
            disabled={cancel.isPending || (pending && receipt?.phase !== "draining")}
            onClick={() => {
              if (receipt?.phase === "draining") cancel.mutate({ path: { requestId } });
              else close();
            }}
          >
            {stopped ? "Close" : "Cancel"}
          </Button>
          <Button
            disabled={!p || pending || stopped}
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
            transfer.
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
          {pending ? <p role="status">Waiting for active work to finish…</p> : null}
          {stopped ? (
            <p role="status">
              {receipt.phase === "expired"
                ? "The transfer changed. Close and preview it again."
                : "Conversion cancelled."}
            </p>
          ) : null}
          {cancel.isError ? <Failure error={cancel.error} /> : null}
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
      ["expired", "cancelled", "complete"].includes(query.state.data?.phase ?? "") ||
      (!query.state.data && query.state.error)
        ? false
        : 750,
  });

  useEffect(() => {
    if (!receipt || receipt.phase === "draining" || receipt.phase === "releasing") return;
    sessionStorage.removeItem(receiptKey(botId));

    if (receipt.phase !== "complete") return;

    const p = receipt.preview;

    void navigate(projectRoute(p.mainSessionId));
    void queryClient.invalidateQueries({ queryKey: listProjectsOptions().queryKey });
    void queryClient.invalidateQueries({ queryKey: listBotsQueryKey() });
  }, [botId, navigate, receipt]);
}
