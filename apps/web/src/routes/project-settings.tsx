import { useState } from "react";
import { Link, useBlocker, useLocation, useParams } from "@tanstack/react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft } from "lucide-react";
import {
  getProjectOptions,
  listProjectsOptions,
  listRunnersOptions,
  updateProjectMutation,
} from "../api/generated/@tanstack/react-query.gen";
import type { Project } from "../api/generated/types.gen";
import { ChannelPicker } from "../components/channel-destination";
import { Input, Select, Textarea } from "../components/form";
import { Failure, Loading } from "../components/feedback";
import { MainPane, InsetCard } from "../components/page";
import { projectRoute } from "../components/project-nav";
import { Button, buttonVariants } from "../components/ui/button";
import { supportsPhoneChats } from "../lib/native-host";
import { projectResources, useProjectNavigation } from "../lib/project-navigation";

export function ProjectSettingsPage() {
  const { projectId } = useParams({ from: "/projects/$projectId/settings" });
  const detail = useQuery({ ...getProjectOptions({ path: { projectId } }), staleTime: 0 });
  const from = useLocation({ select: (location) => location.state.settingsFrom });
  const project = detail.data;

  return (
    <MainPane
      headerTitle="Project settings"
      headerLeading={
        !from && !supportsPhoneChats() && project ? (
          <Link
            {...projectRoute(project.mainSessionId)}
            aria-label="Back to project chat"
            className={buttonVariants({ variant: "ghost", size: "icon" })}
          >
            <ArrowLeft />
          </Link>
        ) : undefined
      }
    >
      {project ? (
        <ProjectForm key={projectId} project={project} />
      ) : detail.error ? (
        <Failure error={detail.error} retry={() => void detail.refetch()} />
      ) : (
        <Loading />
      )}
    </MainPane>
  );
}

function fields({ name, icon, description, instructions, workdir }: Project) {
  return {
    name,
    icon,
    description,
    instructions,
    runnerId: workdir?.runnerId ?? "",
    path: workdir?.path ?? "",
  };
}

function ProjectForm({ project }: { project: Project }) {
  const client = useQueryClient();
  const resource = useProjectNavigation();
  const runners = useQuery(listRunnersOptions());
  const [changes, setChanges] = useState<Partial<ReturnType<typeof fields>>>({});
  const original = fields(project);
  const draft = { ...original, ...changes };
  const dirty = Object.keys(changes).length > 0;
  const requiresRunner = !draft.runnerId && Boolean(draft.path.trim());

  const save = useMutation({
    ...updateProjectMutation(),
    onSuccess: async (updated) => {
      const key = getProjectOptions({ path: { projectId: updated.id } }).queryKey;
      client.setQueryData(key, updated);
      setChanges({});
      await Promise.all([
        client.invalidateQueries({ queryKey: key }),
        client.invalidateQueries({ queryKey: listProjectsOptions().queryKey }),
      ]);
    },
  });

  useBlocker({
    disabled: !dirty && !save.isPending,
    enableBeforeUnload: dirty || save.isPending,
    shouldBlockFn: () => save.isPending || !window.confirm("Discard unsaved project changes?"),
  });

  function bind(key: keyof typeof draft) {
    return {
      value: draft[key],
      onChange: (event: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement>) => {
        const next = { ...changes, [key]: event.target.value };

        if (next[key] === original[key]) delete next[key];
        setChanges(next);
        save.reset();
      },
    };
  }

  const invalid = !draft.name.trim() || requiresRunner;
  const registered = runners.data?.runners.filter((r) => r.kind === "ssh" || r.kind === "runner") ?? [];

  return (
    <div className="mx-auto flex w-full max-w-2xl flex-col gap-4 p-4 sm:p-6">
      <h1
        id="page-title"
        tabIndex={-1}
        className="truncate text-xl font-semibold outline-none"
        title={project.name}
      >
        {project.name}
      </h1>
      <form
        className="grid gap-4"
        onSubmit={(event) => {
          event.preventDefault();

          if (!dirty || invalid || save.isPending) return;
          const { runnerId, path, ...patch } = changes;

          const workdir =
            runnerId !== undefined || path !== undefined
              ? { runnerId: draft.runnerId, path: draft.path.trim() }
              : undefined;

          save.mutate({ path: { projectId: project.id }, body: { ...patch, workdir } });
        }}
      >
        <fieldset disabled={save.isPending} className="grid min-w-0 gap-4 text-sm">
          <InsetCard className="grid gap-3 p-4">
            <div className="grid grid-cols-[minmax(0,1fr)_5rem] gap-3">
              <label className="grid gap-1">
                Project name
                <Input required {...bind("name")} />
              </label>
              <label className="grid gap-1">
                Icon
                <Input {...bind("icon")} />
              </label>
            </div>
            <label className="grid gap-1">
              Description
              <Input {...bind("description")} />
            </label>
            <label className="grid gap-1">
              Project instructions
              <Textarea className="min-h-28" {...bind("instructions")} />
            </label>
          </InsetCard>
          <InsetCard className="grid gap-3 p-4 sm:grid-cols-2">
            <label className="grid min-w-0 gap-1">
              Default Runner
              <Select {...bind("runnerId")}>
                <option value="">No default</option>
                <option value="local">Local</option>
                {draft.runnerId &&
                draft.runnerId !== "local" &&
                !registered.some((r) => r.id === draft.runnerId) ? (
                  <option value={draft.runnerId}>{draft.runnerId}</option>
                ) : null}
                {registered.map((r) => (
                  <option key={r.id} value={r.id}>
                    {r.name}
                  </option>
                ))}
              </Select>
            </label>
            <label className="grid min-w-0 gap-1">
              Working directory
              <Input {...bind("path")} placeholder="Bot workspace" aria-invalid={requiresRunner} />
            </label>
            {requiresRunner ? (
              <p role="alert" className="text-sm text-red sm:col-span-2">
                Select a Runner or clear the working directory.
              </p>
            ) : null}
            {runners.error ? <Failure error={runners.error} retry={() => void runners.refetch()} /> : null}
          </InsetCard>
        </fieldset>
        {save.error ? <Failure title="Could not save project" error={save.error} /> : null}
        <div className="flex items-center justify-end gap-2">
          {save.isSuccess ? (
            <span role="status" className="text-sm text-muted-foreground">
              Saved
            </span>
          ) : null}
          {dirty ? (
            <Button
              type="button"
              variant="ghost"
              disabled={save.isPending}
              onClick={() => {
                setChanges({});
                save.reset();
              }}
            >
              Discard
            </Button>
          ) : null}
          <Button type="submit" disabled={!dirty || invalid || save.isPending}>
            {save.isPending ? "Saving…" : "Save changes"}
          </Button>
        </div>
      </form>
      <InsetCard className="grid grid-cols-2 items-center gap-1 p-2 max-sm:[&>a]:h-11 max-sm:[&>button]:h-11 sm:flex sm:flex-wrap">
        {projectResources.map(({ to, label }) => (
          <Link
            key={to}
            to={to}
            {...resource(to)}
            className={buttonVariants({ variant: "ghost", size: "sm" })}
          >
            {label}
          </Link>
        ))}
        <ChannelPicker
          owner={{ type: "project", id: project.id }}
          name={project.name}
          disabled={dirty || save.isPending}
        />
        {dirty || save.isPending ? (
          <p className="col-span-full w-full px-3 py-1 text-xs text-muted-foreground">
            Save or discard changes before managing channels.
          </p>
        ) : null}
      </InsetCard>
    </div>
  );
}
