import { useState } from "react";
import { useMutation, useQuery } from "@tanstack/react-query";
import { readPluginSourceOptions } from "../../api/generated/@tanstack/react-query.gen";
import { approvePluginDraft, deletePluginSource, writePluginSource } from "../../api/generated/sdk.gen";
import type { PluginPackageView, PluginReloadStatus, PluginSourceFile } from "../../api/generated/types.gen";
import { Confirm } from "../confirm";
import { AdaptiveOverlay } from "../dialog";
import { Failure, Loading } from "../feedback";
import { Button } from "../ui/button";
import { StatusBadge, type StatusBadgeStatus } from "../ui/status-badge";
import { PluginEditDialog } from "./plugin-form";
import { PermissionChanges } from "./plugin-permissions";
import { SourceCodeField } from "./plugin-source";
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
                aria-label={`Edit ${path}`}
                onClick={() => setFile(path)}
              >
                Edit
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
      {file ? (
        <PluginSourceEditor key={file} path={file} close={() => setFile(undefined)} refresh={refresh} />
      ) : null}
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

export function PluginSourceEditor({
  path,
  close,
  refresh,
}: {
  path: string;
  close: () => void;
  refresh: Refresh;
}) {
  const query = useQuery({
    ...readPluginSourceOptions({ query: { path } }),
    refetchOnMount: "always",
    refetchOnWindowFocus: false,
    refetchOnReconnect: false,
  });

  if (query.isError || !query.data || (query.isFetching && !query.isFetchedAfterMount)) {
    return (
      <AdaptiveOverlay
        title={`Source file: ${path}`}
        onClose={close}
        footer={<Button onClick={close}>Done</Button>}
      >
        {query.isError ? <Failure error={query.error} retry={() => void query.refetch()} /> : <Loading />}
      </AdaptiveOverlay>
    );
  }

  return <SourceFileForm file={query.data} close={close} refresh={refresh} />;
}

function SourceFileForm({
  file,
  close,
  refresh,
}: {
  file: PluginSourceFile;
  close: () => void;
  refresh: Refresh;
}) {
  const [content, setContent] = useState(file.content);
  const [saved, setSaved] = useState(file.content);
  const [deleting, setDeleting] = useState(false);
  const query = { path: file.path };

  const save = useMutation({
    mutationFn: (value: string) => writePluginSource({ query, body: { content: value }, throwOnError: true }),
    onSuccess: async (_result, value) => {
      setSaved(value);
      await refresh();
    },
  });

  const remove = useMutation({
    mutationFn: () => deletePluginSource({ query, throwOnError: true }),
    onSuccess: async () => {
      await refresh();
      close();
    },
  });

  const changed = content !== saved;

  if (deleting) {
    return (
      <Confirm
        title="Delete source file"
        description={file.path}
        confirmLabel="Delete file"
        pending={remove.isPending}
        error={remove.error}
        onCancel={() => setDeleting(false)}
        onConfirm={() => remove.mutate()}
      />
    );
  }

  return (
    <PluginEditDialog
      title={`Source file: ${file.path}`}
      description={file.readOnly ? "Built-in source is read-only." : undefined}
      label={changed ? "Save source" : "Done"}
      pending={save.isPending}
      error={save.error}
      onClose={close}
      onSave={() => (changed ? save.mutate(content) : close())}
    >
      <SourceCodeField
        content={content}
        setContent={setContent}
        disabled={save.isPending}
        readOnly={file.readOnly}
      />
      {save.data?.data && !changed ? <ReloadResult draft={save.data.data} /> : null}
      {!file.readOnly ? (
        <Button
          variant="ghost"
          size="sm"
          disabled={save.isPending}
          onClick={() => {
            remove.reset();
            setDeleting(true);
          }}
        >
          Delete file
        </Button>
      ) : null}
    </PluginEditDialog>
  );
}
