import { useContext, useState } from "react";
import { Link, useLocation, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Plus, Settings } from "lucide-react";
import {
  createProjectMutation,
  listProjectsOptions,
  listBotsQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { queryClient } from "../lib/queries";
import { newId } from "../lib/utils";
import { sidebarRowLead, sidebarGear } from "../lib/sidebar-styles";
import { useListScroll, WorkContext } from "./work-state";
import { MainPane, ShellContext } from "./page";
import { AdaptiveOverlay } from "./dialog";
import { Input, Select } from "./form";
import { Button } from "./ui/button";
import { Failure } from "./feedback";
import { ProjectIcon } from "./bot-avatar";

export function projectRequestId() {
  const stamp = Date.now().toString(16).padStart(12, "0");

  return stamp.slice(0, 8) + "-" + stamp.slice(8) + "-7" + newId().slice(15);
}

export function projectRoute(id: number, returnTo?: string) {
  return {
    state: returnTo ? { returnTo } : undefined,
    to: "/b/$botId/s/$sessionId" as const,
    params: { botId: "coordinator", sessionId: String(id) },
  };
}

export function ProjectNav({ onNavigate }: { onNavigate?: () => void }) {
  const { openCreateProject } = useContext(ShellContext);
  const href = useLocation({ select: (location) => location.href });
  const projects = useQuery(listProjectsOptions());
  const attention = useQuery(boardAttentionOptions());

  const unread = new Set(
    attention.data?.sessions
      .filter((s) => s.botId === "coordinator" && (s.state === "done" || s.state === "failed"))
      .map((s) => s.id),
  );

  const rows = projects.data?.projects;

  return (
    <nav aria-label="Projects" className="flex flex-col gap-0.5">
      <div className="dex-sidebar-group mt-2 flex items-center justify-between px-2 pt-1 pb-2">
        <Link
          to="/projects"
          onClick={onNavigate}
          className="text-xs font-medium text-muted-foreground hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded-dex-row"
        >
          Projects
        </Link>
        <button
          type="button"
          aria-label="New project"
          title="New project"
          onClick={() => openCreateProject(false)}
          className="flex size-6 items-center justify-center rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
        >
          <Plus className="size-3.5" aria-hidden />
        </button>
      </div>
      {rows?.map((p) => (
        <div
          key={p.id}
          className="group/nav flex min-w-0 items-center rounded-dex-group hover:bg-accent/60 has-[a[aria-current=page]]:bg-sidebar-accent"
        >
          <Link
            {...projectRoute(p.mainSessionId)}
            onClick={onNavigate}
            className="dex-touch-row flex h-9 min-w-0 flex-1 items-center gap-2.5 rounded-dex-group px-2 text-dex-detail dex-touch:text-dex-body font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <span className={sidebarRowLead}>
              <ProjectIcon project={p} size={20} className="size-5 text-current" />
            </span>
            <span className="min-w-0 flex-1 truncate" title={p.name}>
              {p.name}
            </span>
            {unread.has(p.mainSessionId) ? (
              <span role="img" aria-label="Unread" className="size-2 shrink-0 rounded-full bg-primary" />
            ) : null}
          </Link>
          <Link
            to="/projects/$projectId/settings"
            params={{ projectId: p.id }}
            state={{ returnTo: href }}
            aria-label={`Project settings for ${p.name}`}
            title={`Project settings (${p.name})`}
            className={sidebarGear(false)}
            onClick={onNavigate}
          >
            <Settings className="size-3.5" aria-hidden />
          </Link>
        </div>
      ))}
      {projects.error ? <Failure error={projects.error} /> : null}
    </nav>
  );
}

/** Shared Projects directory with search and scroll restoration persisted in WorkContext. */
export function ProjectsPage() {
  const { openCreateProject } = useContext(ShellContext);
  const work = useContext(WorkContext)!;
  const href = useLocation({ select: (location) => location.href });
  const projects = useQuery(listProjectsOptions());
  const attention = useQuery(boardAttentionOptions());
  const content = useListScroll("projects");

  const unread = new Set(
    attention.data?.sessions
      .filter((s) => s.botId === "coordinator" && (s.state === "done" || s.state === "failed"))
      .map((s) => s.id),
  );

  const term = work.projectsSearch.trim().toLowerCase();
  const rows = projects.data?.projects.filter((p) => p.name.toLowerCase().includes(term));

  return (
    <MainPane
      headerTitle="Projects"
      headerActions={
        <Button
          size="icon"
          variant="ghost"
          className="size-11 lg:size-8"
          aria-label="New project"
          title="New project"
          onClick={() => openCreateProject(true)}
        >
          <Plus aria-hidden />
        </Button>
      }
    >
      <div
        ref={content}
        className="mx-auto flex w-full max-w-[816px] flex-col gap-3 px-3.5 py-3 lg:px-6 lg:py-5"
      >
        <div className="mb-1 hidden items-center justify-between gap-4 lg:flex">
          <h1
            id="page-title"
            tabIndex={-1}
            className="font-display text-3xl leading-dex-display font-dex-display tracking-[-0.03em] text-foreground outline-none"
          >
            Projects
          </h1>
          <Button variant="secondary" onClick={() => openCreateProject(true)}>
            <Plus aria-hidden /> New project
          </Button>
        </div>
        <Input
          type="search"
          aria-label="Search projects"
          placeholder="Search projects"
          value={work.projectsSearch}
          onChange={(event) => work.setProjectsSearch(event.target.value)}
        />
        <nav aria-label="Projects" className="flex flex-col gap-0.5">
          {projects.isPending ? <p role="status">Loading projects…</p> : null}
          {rows?.length === 0 ? (
            <p className="py-8 text-center text-sm text-muted-foreground">
              {term ? "No matching projects" : "No projects yet. Use + to create a project."}
            </p>
          ) : null}
          {rows?.map((p) => (
            <div
              key={p.id}
              className="group/nav flex min-w-0 items-center rounded-dex-group hover:bg-accent/60 has-[a[aria-current=page]]:bg-sidebar-accent"
            >
              <Link
                {...projectRoute(p.mainSessionId, "/projects")}
                className="flex min-h-14 min-w-0 flex-1 items-center gap-3 rounded-dex-row px-2 outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <span className={sidebarRowLead}>
                  <ProjectIcon project={p} size={24} className="size-6" />
                </span>
                <span className="min-w-0 flex-1 truncate font-medium" title={p.name}>
                  {p.name}
                </span>
                {unread.has(p.mainSessionId) ? (
                  <span role="img" aria-label="Unread" className="size-2 shrink-0 rounded-full bg-primary" />
                ) : null}
              </Link>
              <Link
                to="/projects/$projectId/settings"
                params={{ projectId: p.id }}
                state={{ returnTo: href }}
                aria-label={`Project settings for ${p.name}`}
                title={`Project settings (${p.name})`}
                className={sidebarGear(true)}
              >
                <Settings className="size-4" aria-hidden />
              </Link>
            </div>
          ))}
          {projects.error ? <Failure error={projects.error} /> : null}
        </nav>
      </div>
    </MainPane>
  );
}

/** Mounted in Shell so draft input and requestId survive breakpoint crossings. */
export function CreateProjectDialog({
  fromProjectsPage = false,
  onClose,
  onNavigate,
}: {
  fromProjectsPage?: boolean;
  onClose: () => void;
  onNavigate?: () => void;
}) {
  const navigate = useNavigate();
  const [name, setName] = useState("");
  const [instructions, setInstructions] = useState("");
  const [requestId, setRequestId] = useState(projectRequestId);

  const create = useMutation({
    ...createProjectMutation(),
    onSuccess: async (project) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: listProjectsOptions().queryKey }),
        queryClient.invalidateQueries({ queryKey: listBotsQueryKey() }),
      ]);
      onClose();
      onNavigate?.();
      await navigate(projectRoute(project.mainSessionId, fromProjectsPage ? "/projects" : undefined));
    },
  });

  return (
    <AdaptiveOverlay
      title="Create project"
      pending={create.isPending}
      onClose={onClose}
      footer={
        <Button type="submit" form="new-project" disabled={!name.trim() || create.isPending}>
          Create project
        </Button>
      }
    >
      <form
        id="new-project"
        className="flex flex-col gap-4"
        onChange={() => {
          if (create.isError) {
            create.reset();
            setRequestId(projectRequestId());
          }
        }}
        onSubmit={(event) => {
          event.preventDefault();

          if (!create.isPending && name.trim())
            create.mutate({ body: { name: name.trim(), instructions, requestId } });
        }}
      >
        <label>
          Project name
          <Input value={name} disabled={create.isPending} onChange={(e) => setName(e.target.value)} />
        </label>
        <label>
          Instructions (optional)
          <Input
            value={instructions}
            disabled={create.isPending}
            onChange={(e) => setInstructions(e.target.value)}
          />
        </label>
        {create.error ? <Failure error={create.error} /> : null}
      </form>
    </AdaptiveOverlay>
  );
}

export function ProjectSelect({
  className,
  id,
  value,
  onChange,
  filter = false,
  disabled = false,
}: {
  value?: string;
  onChange: (value?: string) => void;
  filter?: boolean;
  className?: string;
  id?: string;
  disabled?: boolean;
}) {
  const projects = useQuery(listProjectsOptions());

  return (
    <Select
      id={id}
      aria-label={filter ? "Filter by project" : "Project"}
      className={className ?? "min-w-0 max-w-48"}
      disabled={disabled}
      value={value ?? ""}
      onChange={(e) => onChange(e.target.value || undefined)}
    >
      {filter ? <option value="">All projects</option> : null}
      <option value={filter ? "none" : ""}>No project</option>
      {projects.data?.projects.map((p) => (
        <option key={p.id} value={p.id}>
          {p.name}
        </option>
      ))}
    </Select>
  );
}
