import { ChannelPicker } from "./channel-destination";
import { useState } from "react";
import { Link, useNavigate } from "@tanstack/react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { Folder, Plus } from "lucide-react";
import {
  createProjectMutation,
  listProjectsOptions,
  listBotsQueryKey,
} from "../api/generated/@tanstack/react-query.gen";
import { boardAttentionOptions } from "../lib/board-attention";
import { queryClient } from "../lib/queries";
import { newId } from "../lib/utils";
import { sidebarRowLead } from "../lib/sidebar-styles";
import { usePhoneListScroll } from "./work-state";
import { MainPane } from "./page";
import { AdaptiveOverlay } from "./dialog";
import { Input, Select } from "./form";
import { Button } from "./ui/button";
import { Failure } from "./feedback";

export function projectRequestId() {
  const stamp = Date.now().toString(16).padStart(12, "0");

  return stamp.slice(0, 8) + "-" + stamp.slice(8) + "-7" + newId().slice(15);
}

declare module "@tanstack/history" {
  interface HistoryState {
    phoneProjectSession?: number;
  }
}

export function projectRoute(id: number, phone = false) {
  return {
    state: phone ? { phoneProjectSession: id } : undefined,
    to: "/b/$botId/s/$sessionId" as const,
    params: { botId: "coordinator", sessionId: String(id) },
  };
}

export function ProjectNav({
  onNavigate,
  phone = false,
  active = true,
}: {
  onNavigate?: () => void;
  phone?: boolean;
  active?: boolean;
}) {
  const projects = useQuery(listProjectsOptions());
  const attention = useQuery(boardAttentionOptions());

  const unread = new Set(
    attention.data?.sessions
      .filter((s) => s.botId === "coordinator" && (s.state === "done" || s.state === "failed"))
      .map((s) => s.id),
  );

  const [creating, setCreating] = useState(false);

  const [search, setSearch] = useState("");
  const term = search.trim().toLowerCase();
  const rows = projects.data?.projects.filter((p) => p.name.toLowerCase().includes(term));

  const content = usePhoneListScroll(phone && active ? "projects" : undefined);

  const list = (
    <nav aria-label="Projects" className="flex flex-col gap-0.5">
      {phone ? (
        <Input
          type="search"
          aria-label="Search projects"
          placeholder="Search projects"
          value={search}
          onChange={(event) => setSearch(event.target.value)}
        />
      ) : (
        <div className="mt-2 flex items-center justify-between px-2 pt-1 pb-2">
          <h2 className="text-xs font-medium text-muted-foreground">Projects</h2>
          <button
            type="button"
            aria-label="New project"
            title="New project"
            onClick={() => setCreating(true)}
            className="flex size-6 items-center justify-center rounded-dex-field text-muted-foreground hover:bg-accent hover:text-foreground pointer-coarse:size-11"
          >
            <Plus className="size-3.5" aria-hidden />
          </button>
        </div>
      )}
      {phone && projects.isPending ? <p role="status">Loading projects…</p> : null}
      {phone && rows?.length === 0 ? (
        <p className="py-8 text-center text-sm text-muted-foreground">
          {term ? "No matching projects" : "No projects yet. Use + to create a project."}
        </p>
      ) : null}
      {rows?.map((p) => (
        <Link
          key={p.id}
          {...projectRoute(p.mainSessionId, phone)}
          onClick={onNavigate}
          activeProps={{ className: "bg-accent text-accent-foreground" }}
          className={
            phone
              ? "flex min-h-14 items-center gap-3 rounded-dex-row px-2 hover:bg-accent"
              : "dex-touch-row flex h-9 min-w-0 w-full items-center gap-2.5 rounded-dex-group px-2 text-dex-detail dex-touch:text-dex-body font-medium transition-colors outline-none hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring"
          }
        >
          {phone ? (
            <>
              <Folder className="size-4 shrink-0" aria-hidden />
              <span className="truncate">{p.name}</span>
              {unread.has(p.mainSessionId) ? (
                <span role="img" aria-label="Unread" className="ml-auto size-2 rounded-full bg-primary" />
              ) : null}
            </>
          ) : (
            <>
              <span className={sidebarRowLead}>
                <Folder className="size-4" aria-hidden />
              </span>
              <span className="min-w-0 flex-1 truncate" title={p.name}>
                {p.name}
              </span>
              <span className="flex size-4 shrink-0 items-center justify-center">
                {unread.has(p.mainSessionId) ? (
                  <span role="img" aria-label="Unread" className="size-2 rounded-full bg-primary" />
                ) : null}
              </span>
            </>
          )}
        </Link>
      ))}
      {projects.error ? <Failure error={projects.error} /> : null}
      {creating ? (
        <CreateProject phone={phone} close={() => setCreating(false)} onNavigate={onNavigate} />
      ) : null}
    </nav>
  );

  if (!phone) return list;

  return (
    <MainPane
      headerTitle="Projects"
      headerActions={
        <Button
          size="icon"
          variant="ghost"
          className="size-11"
          aria-label="New project"
          onClick={() => setCreating(true)}
        >
          <Plus />
        </Button>
      }
    >
      <div ref={content} className="p-3">
        {list}
      </div>
    </MainPane>
  );
}

function CreateProject({
  close,
  onNavigate,
  phone,
}: {
  close: () => void;
  onNavigate?: () => void;
  phone: boolean;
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
      close();
      onNavigate?.();
      await navigate(projectRoute(project.mainSessionId, phone));
    },
  });

  return (
    <AdaptiveOverlay
      title="Create project"
      pending={create.isPending}
      onClose={close}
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
  value,
  onChange,
  filter = false,
  disabled = false,
}: {
  value?: string;
  onChange: (value?: string) => void;
  filter?: boolean;
  disabled?: boolean;
}) {
  const projects = useQuery(listProjectsOptions());

  return (
    <Select
      aria-label={filter ? "Filter by project" : "Project"}
      className="min-w-0 max-w-48"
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

export function ProjectTabs({ project, bot }: { project?: string; bot?: string }) {
  const projects = useQuery({ ...listProjectsOptions(), enabled: !!project && project !== "none" });
  const current = projects.data?.projects.find((p) => p.id === project);

  if (!current) return null;
  const search = { project, bot };

  return (
    <nav
      aria-label="Project views"
      className="flex items-center gap-3 overflow-x-auto px-3 py-2 text-sm text-muted-foreground"
    >
      <span className="truncate font-medium text-foreground">{current.name}</span>
      <Link {...projectRoute(current.mainSessionId)} activeProps={{ className: "text-primary" }}>
        Chat
      </Link>
      <Link to="/board" search={search} activeProps={{ className: "text-primary" }}>
        Tasks
      </Link>
      <Link to="/automations" search={search} activeProps={{ className: "text-primary" }}>
        Automations
      </Link>
      <Link to="/artifacts" search={search} activeProps={{ className: "text-primary" }}>
        Artifacts
      </Link>
      <ChannelPicker owner={{ type: "project", id: current.id }} name={current.name} />
    </nav>
  );
}
