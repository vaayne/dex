import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { readPluginSourceOptions } from "../../api/generated/@tanstack/react-query.gen";
import { approvePluginDraft } from "../../api/generated/sdk.gen";
import type { PluginPackageView, PluginReloadStatus } from "../../api/generated/types.gen";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Button } from "../ui/button";
import { StatusBadge, type StatusBadgeStatus } from "../ui/status-badge";
import { PluginEditDialog } from "./plugin-form";
import { PermissionChanges } from "./plugin-permissions";
import { WorkbenchSurface } from "./workbench";

const reloadLabels: Record<PluginReloadStatus["status"], { status: StatusBadgeStatus; label: string }> = {
  active: { status: "done", label: "Source active" },
  error: { status: "failed", label: "Reload failed" },
  pending: { status: "in_review", label: "Approval required" },
  missing: { status: "blocked", label: "Source missing" },
};

function ReloadResult({ draft }: { draft: PluginReloadStatus }) {
  return (
    <div role="status" className="space-y-2">
      <StatusBadge {...reloadLabels[draft.status]} />
      {draft.error ? (
        <p className="whitespace-pre-wrap break-words text-sm text-foreground">{draft.error}</p>
      ) : null}
      {draft.activeDigest && draft.status !== "active" ? (
        <p className="text-sm text-muted-foreground">Last working version is active.</p>
      ) : null}
    </div>
  );
}

type Refresh = () => Promise<void>;

export function PluginDraft({
  draft,
  active,
  refresh,
}: {
  draft: PluginReloadStatus;
  active?: PluginPackageView;
  refresh: Refresh;
}) {
  const [file, setFile] = useState<string>();

  const [review, setReview] = useState<{
    candidate: PluginPackageView;
    draft: PluginReloadStatus;
    active?: PluginPackageView;
  }>();

  const close = () => setReview(undefined);

  const approve = useMutation({
    mutationFn: (view: PluginPackageView) =>
      approvePluginDraft({
        path: { name: draft.name },
        body: { digest: view.digest },
        throwOnError: true,
      }),
    onSettled: async (response) => {
      await refresh();

      if (response?.data?.status === "active") close();
    },
  });

  const result = approve.data?.data;

  const stale =
    !review ||
    review.candidate.digest !== draft.candidate?.digest ||
    review.draft.activeDigest !== draft.activeDigest ||
    draft.status !== "pending";

  return (
    <WorkbenchSurface className="space-y-3 p-4">
      <h3 className="break-words font-semibold">{draft.name}</h3>
      <ReloadResult draft={draft} />
      {draft.files?.length ? (
        <ul className="divide-y divide-border">
          {draft.files.map((path) => (
            <li key={path} className="flex flex-wrap items-center justify-between gap-x-3 py-1">
              <span className="min-w-0 break-all font-mono text-sm">{path}</span>
              <Button
                size="sm"
                variant="ghost"
                className="min-h-11"
                aria-label={`View ${path}`}
                onClick={() => setFile(path)}
              >
                View
              </Button>
            </li>
          ))}
        </ul>
      ) : null}
      {draft.status === "pending" && draft.candidate ? (
        <Button
          size="sm"
          variant="outline"
          onClick={() => {
            approve.reset();

            if (draft.candidate) setReview({ candidate: draft.candidate, draft, active });
          }}
        >
          Review changes
        </Button>
      ) : null}
      {file ? <PluginSourceViewer key={file} path={file} close={() => setFile(undefined)} /> : null}
      {review ? (
        <PluginEditDialog
          title={`Review ${draft.name} update`}
          description={`Version ${review.candidate.manifest.version}`}
          label="Approve update"
          pending={approve.isPending}
          disabled={stale}
          error={approve.error}
          onClose={close}
          onSave={() => approve.mutate(review.candidate)}
        >
          <PermissionChanges
            before={
              review.active ??
              (review.draft.approvedPermissions
                ? { permissions: review.draft.approvedPermissions }
                : undefined)
            }
            after={review.candidate}
          />
          <p className="break-all font-mono text-xs text-muted-foreground">{review.candidate.digest}</p>
          {result && result.status !== "active" ? <ReloadResult draft={result} /> : null}
          {stale ? (
            <p role="status" className="text-sm">
              The draft changed. Close this review and open the current draft.
            </p>
          ) : null}
        </PluginEditDialog>
      ) : null}
    </WorkbenchSurface>
  );
}

export function PluginSourceViewer({ path, close }: { path: string; close: () => void }) {
  const query = useQuery({
    ...readPluginSourceOptions({ query: { path } }),
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  return (
    <AdaptiveOverlay
      title={`Source file: ${path}`}
      onClose={close}
      footer={<Button onClick={close}>Done</Button>}
    >
      {query.isError ? (
        <Failure error={query.error} retry={() => void query.refetch()} />
      ) : !query.data || (query.isFetching && !query.isFetchedAfterMount) ? (
        <Loading />
      ) : (
        <pre className="max-h-96 overflow-auto rounded-lg border border-border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap break-words">
          {query.data.content}
        </pre>
      )}
    </AdaptiveOverlay>
  );
}
