import { useContext, useRef, useState } from "react";
import { Link, useBlocker, useLocation, useParams } from "@tanstack/react-router";
import { useIsMutating, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Copy } from "lucide-react";
import {
  getProjectOptions,
  listProjectsOptions,
  updateProjectMutation,
} from "../api/generated/@tanstack/react-query.gen";
import type { Project, ProjectWorkdir } from "../api/generated/types.gen";
import { ProjectIcon, parseBloubAvatar } from "../components/bot-avatar";
import { BloubIdentityPicker } from "../components/bot-avatar-settings";
import { ChannelList } from "../components/channel-destination";
import { SettingsDrawer } from "../components/dialog";
import { Failure, Loading, Spinner } from "../components/feedback";
import { Field, Input } from "../components/form";
import { InstructionsEditorView } from "../components/instructions-editor";
import { FramedPage, Panel, Section, ShellContext } from "../components/page";
import { projectRoute } from "../components/project-nav";
import { Button } from "../components/ui/button";
import { StatusBadge } from "../components/ui/status-badge";
import { WorkdirDialog, projectRunnerChoices, runnerName, useProjectRunners } from "../components/workdir";
import { useApp } from "../lib/app-state";
import { instructionsLimit } from "../lib/instructions";
import { closeTopNativeOverlay, useNativeOverlayCount } from "../lib/native-host";
import { ChannelAccountEditor } from "./channels";

function titleCase(id: string): string {
  return id.charAt(0).toUpperCase() + id.slice(1);
}

function projectIconSummary(project: Pick<Project, "id" | "name" | "icon">): string {
  const parsed = parseBloubAvatar(project.icon);

  if (parsed) return `${titleCase(parsed.style)} · ${titleCase(parsed.form)} · ${titleCase(parsed.color)}`;

  if (project.icon.trim()) return `Custom icon · ${project.icon}`;

  return "Default folder";
}

function projectWorkdirKey(projectId: string) {
  return ["project-workdir", projectId] as const;
}

function useSaveProject(projectId: string) {
  const client = useQueryClient();

  return async (
    patch: {
      name?: string;
      icon?: string;
      description?: string;
      instructions?: string;
      workdir?: ProjectWorkdir;
    },
    mutate: (args: { path: { projectId: string }; body: typeof patch }) => Promise<Project>,
  ) => {
    const updated = await mutate({ path: { projectId }, body: patch });
    const key = getProjectOptions({ path: { projectId: updated.id } }).queryKey;
    client.setQueryData(key, updated);

    const refreshes: Promise<unknown>[] = [
      client.invalidateQueries({ queryKey: key }),
      client.invalidateQueries({ queryKey: listProjectsOptions().queryKey }),
    ];

    if (patch.workdir !== undefined) {
      refreshes.push(
        client.invalidateQueries({ queryKey: [{ _id: "listSessions" }] }),
        client.invalidateQueries({ queryKey: [{ _id: "getSession" }] }),
      );
    }

    await Promise.all(refreshes);

    return updated;
  };
}

export function ProjectSettingsPage() {
  const { projectId } = useParams({ from: "/projects/$projectId/settings" });
  const detail = useQuery({ ...getProjectOptions({ path: { projectId } }), staleTime: 0 });
  const returnTo = useLocation({ select: (location) => location.state.returnTo });
  const project = detail.data;

  const headerLeading =
    !returnTo && project ? (
      <Link
        {...projectRoute(project.mainSessionId)}
        aria-label="Back to project chat"
        onClick={(event) => {
          if (closeTopNativeOverlay()) event.preventDefault();
        }}
        className="flex size-11 shrink-0 items-center justify-center rounded-dex-field text-foreground hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring lg:pointer-fine:size-8"
      >
        <ArrowLeft />
      </Link>
    ) : undefined;

  return (
    <FramedPage
      title={project?.name ?? "Project settings"}
      headerTitle="Project settings"
      headerLeading={headerLeading}
    >
      {project ? (
        <ProjectSettingsContent key={projectId} project={project} />
      ) : detail.error ? (
        <Failure error={detail.error} retry={() => void detail.refetch()} />
      ) : (
        <Loading />
      )}
    </FramedPage>
  );
}

type DetailDraft = Partial<{ name: string; description: string }>;

function ProjectSettingsContent({ project }: { project: Project }) {
  const { isMobile } = useContext(ShellContext);
  const overlays = useNativeOverlayCount();
  const { notify } = useApp();
  const locationTriggerRef = useRef<HTMLButtonElement>(null);
  const channelOpenerRef = useRef<HTMLElement | null>(null);

  const [detailsDraft, setDetailsDraft] = useState<DetailDraft>({});
  const [instructionsDraft, setInstructionsDraft] = useState<string | null>(null);
  const instructionsDraftRef = useRef<string | null>(null);
  const writingDetailsRef = useRef(false);
  const writingInstructionsRef = useRef(false);
  const [editingLocation, setEditingLocation] = useState(false);
  const [managedChannel, setManagedChannel] = useState<{ id: string; label: string } | null>(null);
  const [channelPending, setChannelPending] = useState(false);

  const saveProject = useSaveProject(project.id);
  const iconMutation = useMutation(updateProjectMutation());
  const detailsMutation = useMutation(updateProjectMutation());
  const instructionsMutation = useMutation(updateProjectMutation());

  const dialogWorkdirMutation = useMutation({
    ...updateProjectMutation(),
    mutationKey: projectWorkdirKey(project.id),
  });

  const clearWorkdirMutation = useMutation({
    ...updateProjectMutation(),
    mutationKey: projectWorkdirKey(project.id),
  });

  const workdirPending = useIsMutating({ mutationKey: projectWorkdirKey(project.id) }) > 0;
  const runners = useProjectRunners(true);
  const runnerList = projectRunnerChoices(runners.data?.runners);

  const detailsValue = {
    name: detailsDraft.name ?? project.name,
    description: detailsDraft.description ?? project.description,
  };

  const detailsChanges: DetailDraft = {};

  if (detailsDraft.name !== undefined && detailsDraft.name !== project.name)
    detailsChanges.name = detailsDraft.name;

  if (detailsDraft.description !== undefined && detailsDraft.description !== project.description)
    detailsChanges.description = detailsDraft.description;

  const detailsDirty = Object.keys(detailsChanges).length > 0;
  const nameInvalid = !detailsValue.name.trim();

  const instructionsValue = instructionsDraft ?? project.instructions;
  const instructionsDirty = instructionsDraft !== null && instructionsDraft !== project.instructions;
  const limit = Math.max(instructionsLimit, project.instructions.length);

  const anyPending =
    iconMutation.isPending || detailsMutation.isPending || instructionsMutation.isPending || workdirPending;

  useBlocker({
    disabled: !detailsDirty && !instructionsDirty && !anyPending,
    enableBeforeUnload: detailsDirty || instructionsDirty || anyPending,
    shouldBlockFn: ({ action }) => {
      // Let Shell's mobile Back handler dismiss the topmost overlay before prompting on page drafts.
      if (isMobile && action === "BACK" && overlays > 0) return false;

      return anyPending || !window.confirm("Discard unsaved project changes?");
    },
  });

  function editDetail(key: "name" | "description", value: string) {
    const next: DetailDraft = { ...detailsDraft, [key]: value };

    const writing =
      writingDetailsRef.current ||
      (detailsMutation.isPending && detailsMutation.variables?.body?.[key] !== undefined);

    if (!writing && value === project[key]) delete next[key];
    setDetailsDraft(next);

    if (!writing && !detailsMutation.isPending) detailsMutation.reset();
  }

  function editInstructions(value: string) {
    const writing =
      writingInstructionsRef.current ||
      (instructionsMutation.isPending && instructionsMutation.variables?.body?.instructions !== undefined);

    const next = !writing && value === project.instructions ? null : value;
    instructionsDraftRef.current = next;
    setInstructionsDraft(next);

    if (!writing && !instructionsMutation.isPending) instructionsMutation.reset();
  }

  const workdir = project.workdir;
  const savedRunnerId = workdir?.runnerId ?? "";
  const savedTarget = savedRunnerId ? runnerList.find((env) => env.id === savedRunnerId) : undefined;
  const runnerOffline = Boolean(savedRunnerId && runners.data && savedTarget?.status === "offline");

  const runnerUnavailable = Boolean(
    savedRunnerId && runners.data && (!savedTarget || savedTarget.status !== "available"),
  );

  async function saveIcon(icon: string) {
    await saveProject({ icon }, iconMutation.mutateAsync);
  }

  async function submitDetails(event: React.FormEvent) {
    event.preventDefault();

    if (!detailsDirty || nameInvalid || detailsMutation.isPending || writingDetailsRef.current) return;
    const submitted = { ...detailsChanges };
    writingDetailsRef.current = true;

    try {
      await saveProject(submitted, detailsMutation.mutateAsync);
    } finally {
      writingDetailsRef.current = false;
    }

    setDetailsDraft((current) => {
      const remaining: DetailDraft = { ...current };

      if (submitted.name !== undefined && remaining.name === submitted.name) delete remaining.name;

      if (submitted.description !== undefined && remaining.description === submitted.description)
        delete remaining.description;

      return remaining;
    });
  }

  async function submitInstructions() {
    if (!instructionsDirty || instructionsMutation.isPending || writingInstructionsRef.current) return;
    const submitted = instructionsValue;
    writingInstructionsRef.current = true;

    try {
      await saveProject({ instructions: submitted }, instructionsMutation.mutateAsync);
    } finally {
      writingInstructionsRef.current = false;
    }

    const kept = instructionsDraftRef.current !== null && instructionsDraftRef.current !== submitted;

    if (!kept) {
      instructionsDraftRef.current = null;
      setInstructionsDraft(null);
    }

    notify(
      kept
        ? "Project instructions saved. Your later edits are still an unsaved draft."
        : "Project instructions saved.",
    );
  }

  async function clearLocation() {
    await saveProject({ workdir: { runnerId: "", path: "" } }, clearWorkdirMutation.mutateAsync);
  }

  return (
    <>
      <div className="pb-6">
        <Panel>
          <BloubIdentityPicker
            entityId={project.id}
            entityName={project.name}
            value={project.icon}
            label="Icon"
            changeLabel="Change icon"
            editLabel="Edit icon"
            summary={projectIconSummary(project)}
            description="Choose a Plush or Flat icon, or clear to use the default folder."
            clearLabel="Clear"
            showSummary
            busy={iconMutation.isPending}
            error={iconMutation.error}
            errorTitle="Could not save icon"
            onSelect={(icon) => {
              void saveIcon(icon).catch(() => {});
            }}
            renderPreview={({ previewValue, size, className, thinking, follow }) => (
              <ProjectIcon
                project={{ id: project.id, name: project.name, icon: previewValue }}
                size={size}
                thinking={thinking}
                follow={follow}
                className={className}
              />
            )}
          />
          <form
            className="border-t border-border"
            noValidate
            onSubmit={(event) => {
              void submitDetails(event).catch(() => {});
            }}
          >
            <fieldset disabled={detailsMutation.isPending} className="grid gap-3 px-4 py-3.5">
              <Field label="Project name" error={nameInvalid ? "Project name is required." : undefined}>
                {({ id, describedBy, invalid }) => (
                  <Input
                    id={id}
                    required
                    aria-describedby={describedBy}
                    aria-invalid={invalid}
                    value={detailsValue.name}
                    className="max-lg:h-11 max-lg:text-base"
                    onChange={(event) => editDetail("name", event.target.value)}
                  />
                )}
              </Field>
              <Field label="Description">
                {({ id }) => (
                  <Input
                    id={id}
                    placeholder="Short summary for this project"
                    value={detailsValue.description}
                    className="max-lg:h-11 max-lg:text-base"
                    onChange={(event) => editDetail("description", event.target.value)}
                  />
                )}
              </Field>
            </fieldset>
            <div className="flex flex-wrap items-center gap-2 border-t border-border px-4 py-2.5">
              <span aria-live="polite" className="min-w-0 text-xs text-muted-foreground">
                {detailsDirty ? "Unsaved changes." : detailsMutation.isSuccess ? "Saved" : null}
              </span>
              <span className="flex-1" />
              <Button
                type="button"
                size="sm"
                variant="ghost"
                disabled={!detailsDirty || detailsMutation.isPending}
                className="max-lg:min-h-11 pointer-coarse:min-h-11"
                onClick={() => {
                  setDetailsDraft({});
                  detailsMutation.reset();
                }}
              >
                Discard
              </Button>
              <Button
                type="submit"
                size="sm"
                disabled={!detailsDirty || nameInvalid || detailsMutation.isPending}
                className="max-lg:min-h-11 pointer-coarse:min-h-11"
              >
                {detailsMutation.isPending ? (
                  <Spinner className="border-primary-foreground/30 border-t-primary-foreground" />
                ) : null}
                {detailsMutation.isPending ? "Saving…" : "Save changes"}
              </Button>
            </div>
            {detailsMutation.isError ? (
              <div className="border-t border-border p-3">
                <Failure title="Could not save project" error={detailsMutation.error} />
              </div>
            ) : null}
          </form>
        </Panel>
      </div>

      <Section
        title="Default location"
        caption="Default Runner and working directory inherited by new Tasks and sessions in this Project."
      >
        <Panel>
          <div className="flex flex-col gap-3 px-4 py-3.5 sm:flex-row sm:items-center sm:justify-between">
            <div className="min-w-0 flex-1 space-y-1">
              <div className="flex flex-wrap items-center gap-2">
                <p className="min-w-0 text-sm font-medium text-foreground [overflow-wrap:anywhere]">
                  {workdir
                    ? `${runnerName(workdir.runnerId, runnerList)} · ${workdir.path || "Bot workspace"}`
                    : "No default"}
                </p>
                {runnerOffline ? (
                  <StatusBadge status="offline" tone="notice" label="Offline" size="sm" />
                ) : runnerUnavailable ? (
                  <StatusBadge status="failed" tone="negative" label="Unavailable" size="sm" />
                ) : null}
              </div>
              {!workdir ? (
                <p className="text-xs text-muted-foreground">Uses Local · Bot workspace unless overridden.</p>
              ) : runnerOffline ? (
                <p role="alert" className="text-xs text-orange">
                  Runner is offline. Choose an available Runner or clear the default location.
                </p>
              ) : runnerUnavailable ? (
                <p role="alert" className="text-xs text-red">
                  Runner unavailable. Choose an available Runner or clear the default location.
                </p>
              ) : null}
            </div>
            <div className="flex shrink-0 flex-wrap items-center justify-end gap-2">
              {workdir?.path ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="icon-sm"
                  className="max-lg:size-11 pointer-coarse:size-11"
                  aria-label="Copy path"
                  onClick={async () => {
                    try {
                      await navigator.clipboard.writeText(workdir.path);
                      notify("Path copied.");
                    } catch {
                      notify("Select the path and copy it manually.");
                    }
                  }}
                >
                  <Copy />
                </Button>
              ) : null}
              {workdir ? (
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  disabled={workdirPending}
                  className="max-lg:min-h-11 pointer-coarse:min-h-11"
                  onClick={() => {
                    void clearLocation().catch(() => {});
                  }}
                >
                  Clear
                </Button>
              ) : null}
              <Button
                ref={locationTriggerRef}
                type="button"
                variant="outline"
                size="sm"
                disabled={workdirPending}
                className="max-lg:min-h-11 pointer-coarse:min-h-11"
                onClick={() => {
                  clearWorkdirMutation.reset();
                  setEditingLocation(true);
                }}
              >
                {workdir ? "Change" : "Choose"}
              </Button>
            </div>
          </div>
          {runners.isError ? (
            <div className="border-t border-border p-3">
              <Failure
                title="Could not load Runners"
                error={runners.error}
                retry={() => void runners.refetch()}
              />
            </div>
          ) : null}
          {clearWorkdirMutation.isError ? (
            <div className="border-t border-border p-3">
              <Failure title="Could not clear location" error={clearWorkdirMutation.error} />
            </div>
          ) : null}
        </Panel>
      </Section>

      <div id="instructions" className="pb-8">
        <Section title="Instructions" caption="Applies from the next message in this Project.">
          <Panel className="p-1">
            <InstructionsEditorView
              label="Project instructions"
              hint="Shared across Project Main, Task runs, and sessions in this Project. Does not change Bot settings."
              value={instructionsValue}
              limit={limit}
              dirty={instructionsDirty}
              saving={instructionsMutation.isPending}
              error={instructionsMutation.isError ? instructionsMutation.error : undefined}
              onChange={editInstructions}
              onDiscard={() => {
                if (writingInstructionsRef.current || instructionsMutation.isPending) return;
                instructionsMutation.reset();
                instructionsDraftRef.current = null;
                setInstructionsDraft(null);
              }}
              onSave={() => {
                void submitInstructions().catch(() => {});
              }}
            />
          </Panel>
        </Section>
      </div>

      <div id="channels">
        <Section
          title="Channels"
          caption="Connect or move private channels for this Project without leaving this page."
        >
          <Panel>
            <div className="p-4">
              <ChannelList
                owner={{ type: "project", id: project.id }}
                onOpenChannel={(id, label) => {
                  channelOpenerRef.current =
                    document.activeElement instanceof HTMLElement ? document.activeElement : null;
                  setManagedChannel({ id, label });
                }}
              />
            </div>
          </Panel>
        </Section>
      </div>

      {editingLocation ? (
        <WorkdirDialog
          mode="project"
          mutationKey={projectWorkdirKey(project.id)}
          workdir={workdir ?? { runnerId: "", path: "" }}
          finalFocus={() => locationTriggerRef.current}
          onSave={async (next) => {
            await saveProject({ workdir: next }, dialogWorkdirMutation.mutateAsync);
          }}
          onClose={() => setEditingLocation(false)}
        />
      ) : null}

      {managedChannel ? (
        <SettingsDrawer
          title={managedChannel.label}
          pending={channelPending}
          onClose={() => {
            setChannelPending(false);
            setManagedChannel(null);
          }}
          finalFocus={() => (channelOpenerRef.current?.isConnected ? channelOpenerRef.current : null)}
          footer={null}
        >
          <ChannelAccountEditor
            id={managedChannel.id}
            projectId={project.id}
            onPendingChange={setChannelPending}
            onClose={() => {
              setChannelPending(false);
              setManagedChannel(null);
            }}
          />
        </SettingsDrawer>
      ) : null}
    </>
  );
}
